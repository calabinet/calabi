import { test, mock } from "node:test";
import assert from "node:assert/strict";
import { canSelectDisplay, drainWindowsSessions, registerMacControls, type MacControls } from "./macRemote/registry.ts";
import { T, scrollPayload, keyHidPayload, buttonPayload, decodeFrame, encodeFrame, failureKind, movePayload } from "./macRemote/protocol.ts";
import { cursorCss, parseCursor } from "./macRemote/cursor.ts";
import { isBrowserPasteShortcut, resolveBrowserPasteAction } from "./macRemote/browserPaste.ts";
import { physicalRequest } from "./macRemote/displayFit.ts";
import { MacSession, endedReasonKey } from "./macRemote/session.ts";

class FakeSocket {
  static all: FakeSocket[] = [];
  static readonly OPEN = 1;
  readyState = 1;
  binaryType = "";
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: ArrayBuffer }) => void) | null = null;
  onclose: ((ev: { code: number }) => void) | null = null;
  onerror: (() => void) | null = null;
  sent: unknown[] = [];
  url: string;
  constructor(url: string) { this.url = url; FakeSocket.all.push(this); }
  send(data: unknown) { this.sent.push(data); }
  close() { this.readyState = 3; }
  frame(type: number, body?: unknown) {
    const payload = body === undefined ? new Uint8Array(0) : new TextEncoder().encode(JSON.stringify(body));
    const bytes = encodeFrame(type, payload);
    this.onmessage?.({ data: bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer });
  }
}

const flush = () => new Promise(r => setImmediate(r));

test("Windows Hub offers multiple outputs without a Mac mode", () => {
  const controls = { displays: [1, 2], mode: null };
  assert.equal(canSelectDisplay({ ...controls, targetOS: "windows" }), true);
  assert.equal(canSelectDisplay({ ...controls, targetOS: "darwin" }), false);
  assert.equal(canSelectDisplay({ ...controls, targetOS: "windows", displays: [1] }), false);
});

test("workspace waits for the Windows close result and skips unrelated sessions", async () => {
  let finish!: () => void;
  const pending = new Promise<void>(resolve => { finish = resolve; });
  const remove = registerMacControls("win", () => ({
    beforeClose: async () => {
      await pending;
      return { confirmed: false, lockWarning: true, timedOut: true };
    },
  } as MacControls));
  try {
    let resolved = false;
    const result = drainWindowsSessions([{ id: "win", protocol: "win_native" }])
      .then(warning => { resolved = true; return warning; });
    await flush();
    assert.equal(resolved, false);
    finish();
    assert.equal(await result, true);
    assert.equal(await drainWindowsSessions([{ id: "mac", protocol: "mac" }]), false);
    assert.equal(await drainWindowsSessions([{ id: "unmounted-win", protocol: "win_native" }]), false);
  } finally { remove(); }
});

test("unexpected loss warns only for an active privacy session and persists once", async () => {
  const prev = globalThis.WebSocket;
  (globalThis as { WebSocket?: unknown }).WebSocket = FakeSocket;
  try {
    for (const privacy of [true, false]) {
      let warnings = 0;
      const s = new MacSession({ targetOS: "windows", onState() {}, canvas: () => null, token: async () => "t",
        url: "ws://localhost", peer: "test", name: "test", onPrivacyWarning: () => { warnings++; } });
      void s.connect({ account: "", password: "", auto: false, privacy });
      await flush();
      const ws = FakeSocket.all.at(-1)!;
      ws.onopen?.();
      ws.frame(T.ready, { os: "windows", video_protocol: 2, displays: [] });
      ws.close();
      ws.onclose?.({ code: 1006 });
      assert.equal(s.privacyLockWarning, false, "no warning while the connection is being brought back");
      assert.equal(s.view.k, "connecting");
      assert.equal(s.reconnecting, true);
      s.disconnect();
      assert.equal(s.reconnecting, false);
      assert.equal(warnings, privacy ? 1 : 0);
    }
  } finally { globalThis.WebSocket = prev; }
});

test("a drop warns only if the privacy session cannot be brought back", async () => {
  const prevWS = (globalThis as { WebSocket?: unknown }).WebSocket;
  (globalThis as { WebSocket?: unknown }).WebSocket = FakeSocket;
  mock.timers.enable({ apis: ["setTimeout", "setInterval", "Date"] });
  try {
    for (const back of [true, false]) {
      FakeSocket.all = [];
      let warnings = 0;
      const s = new MacSession({ targetOS: "windows", onState() {}, canvas: () => null, token: async () => "t",
        url: "ws://localhost", peer: "test", name: "test", onPrivacyWarning: () => { warnings++; },
        videoProbeCheck: async () => ({ supported: true }) });
      void s.connect({ account: "", password: "", auto: false, privacy: true });
      await flush();
      const ready = { os: "windows", video_protocol: 2, displays: [] };
      let ws = FakeSocket.all.at(-1)!;
      ws.onopen?.();
      ws.frame(T.ready, ready);
      ws.close();
      ws.onclose?.({ code: 1006 });
      if (!back) mock.timers.tick(181_000);
      else mock.timers.tick(3_000);
      await flush();
      ws = FakeSocket.all.at(-1)!;
      if (back) {
        ws.onopen?.();
        ws.frame(T.ready, ready);
      } else {
        ws.close();
        ws.onclose?.({ code: 1006 });
      }
      assert.equal(warnings, back ? 0 : 1);
      s.disconnect();
    }
  } finally {
    mock.timers.reset();
    (globalThis as { WebSocket?: unknown }).WebSocket = prevWS;
  }
});

test("a dropped Windows session reconnects until the computer is back, but not after a deliberate end", async () => {
  const prevWS = (globalThis as { WebSocket?: unknown }).WebSocket;
  (globalThis as { WebSocket?: unknown }).WebSocket = FakeSocket;
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    FakeSocket.all = [];
    const s = new MacSession({ targetOS: "windows", onState() {}, canvas: () => null, token: async () => "t",
      url: "ws://localhost", peer: "test", name: "test" });
    const open = async () => {
      await flush();
      const ws = FakeSocket.all.at(-1)!;
      ws.onopen?.();
      return ws;
    };
    void s.connect({ account: "", password: "", auto: false, privacy: false });
    let ws = await open();
    ws.frame(T.ready, { os: "windows", video_protocol: 2, displays: [] });
    ws.frame(T.end, { reason: "controller disconnected" });
    assert.equal(s.view.k, "connecting");

    // Still installing: the attempt fails and another follows.
    mock.timers.tick(3_000);
    ws = await open();
    ws.close();
    ws.onclose?.({ code: 1006 });
    assert.equal(s.view.k, "connecting");
    mock.timers.tick(3_000);
    ws = await open();
    ws.frame(T.ready, { os: "windows", video_protocol: 2, displays: [] });
    assert.equal(s.view.k, "session");
    assert.equal(s.reconnecting, false);

    // Ended on purpose by the other side: stays ended.
    const count = FakeSocket.all.length;
    ws.frame(T.end, { reason: "another user" });
    mock.timers.tick(10_000);
    await flush();
    assert.equal(s.view.k, "ended");
    assert.equal(FakeSocket.all.length, count);
    s.disconnect();
  } finally {
    mock.timers.reset();
    (globalThis as { WebSocket?: unknown }).WebSocket = prevWS;
  }
});

test("Windows native session direct connect sends privacy, tracks Winlogon/system actions, and flags unconfirmed lock", async () => {
  const prevWS = (globalThis as { WebSocket?: unknown }).WebSocket;
  (globalThis as { WebSocket?: unknown }).WebSocket = FakeSocket;
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    FakeSocket.all = [];
    let stateChanges = 0;
    const s = new MacSession({
      targetOS: "windows",
      onState() { stateChanges++; },
      canvas: () => null,
      token: async () => "local-tok",
      videoProbeCheck: async () => ({ supported: true }),
      url: "ws://127.0.0.1:7400/v1/win-remote/connect",
      peer: "100.64.0.10",
      name: "Calabi",
    });

    // Direct connect (no account/password, privacy enabled).
    void s.connect({ account: "", password: "", auto: false, privacy: true });
    assert.equal(s.view.k, "connecting", "Windows connect never enters Mac RFB login phase");
    await flush();

    const ws = FakeSocket.all[0];
    assert.ok(ws);
    ws.onopen?.();
    const first = JSON.parse(ws.sent[0] as string);
    assert.equal(first.account, undefined);
    assert.equal(first.password, undefined);
    assert.equal(first.privacy, true);
    assert.deepEqual(first.video_protocol, [1, 2]);

    // Windows Ready (v2, HEVC + H.264).
    ws.frame(T.ready, {
      version: 2,
      protocol_version: 2,
      os: "windows",
      privacy: "overlay",
      video_protocol: 2,
      video_codecs: ["hevc", "h264"],
      displays: [{ id: 1, x: 0, y: 0, w: 1920, h: 1080, scale: 1, main: true }],
    });
    assert.equal(s.view.k, "session");
    assert.equal(s.settled, true, "Windows session is immediately visible without waiting for Mac stats/unlock");
    assert.equal(s.hostOS, "windows");
    assert.equal(s.privacyState, "overlay");
    assert.deepEqual(s.hostVideoCodecs, ["hevc", "h264"]);

    // Stats report Winlogon security desktop.
    const before = stateChanges;
    ws.frame(T.stats, { desktop: "winlogon", privacy: "overlay", locked: true });
    assert.equal(s.desktop, "winlogon");
    assert.ok(stateChanges > before);
    assert.match(s.diagnosticSummary(), /desktop=winlogon privacy=overlay/);
    assert.equal(s.privacyExposed, "");

    // The other screen cannot be hidden completely, until the host says it can.
    const told = stateChanges;
    ws.frame(T.stats, { desktop: "winlogon", privacy: "overlay", privacy_exposed: "restart", locked: true });
    assert.equal(s.privacyExposed, "restart");
    assert.equal(stateChanges, told + 1);
    ws.frame(T.stats, { privacy: "overlay" });
    assert.equal(s.privacyExposed, "restart", "a report without the field changes nothing");
    ws.frame(T.stats, { desktop: "winlogon", privacy: "overlay", privacy_exposed: "", locked: true });
    assert.equal(s.privacyExposed, "");

    // Send system action (Ctrl+Alt+Del).
    s.sendSystemAction("sas");
    const lastBin = ws.sent.at(-1) as Uint8Array;
    const frame = decodeFrame(lastBin);
    assert.ok(frame);
    assert.equal(frame.type, T.systemAction);
    assert.deepEqual(JSON.parse(new TextDecoder().decode(frame.payload)), { action: "sas" });

    // Host reports privacy_lock_failed error and ends with lock_confirmed: false.
    ws.frame(T.error, { code: "privacy_lock_failed", detail: "WTS lock failed" });
    assert.equal(s.privacyLockWarning, true);
    ws.frame(T.end, { reason: "local privacy emergency exit", lock_confirmed: false });
    assert.equal(s.view.k, "ended");
    assert.equal(s.privacyLockWarning, true);
    assert.equal(endedReasonKey((s.view as { reason?: string }).reason), "localEmergencyExit");

    s.disconnect();
  } finally {
    mock.timers.reset();
    (globalThis as { WebSocket?: unknown }).WebSocket = prevWS;
  }
});

test("Windows pre-verify sends credentials without Mac login phase and returns to form on login_failed", async () => {
  const prevWS = (globalThis as { WebSocket?: unknown }).WebSocket;
  (globalThis as { WebSocket?: unknown }).WebSocket = FakeSocket;
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    FakeSocket.all = [];
    const s = new MacSession({
      targetOS: "windows",
      onState() {},
      canvas: () => null,
      token: async () => "local-tok",
      url: "ws://127.0.0.1:7400/v1/win-remote/connect",
      peer: "100.64.0.10",
      name: "Calabi",
    });

    void s.connect({ account: "alice", password: "secret", auto: false, privacy: false });
    assert.equal(s.view.k, "connecting");
    await flush();

    const ws = FakeSocket.all[0];
    ws.onopen?.();
    const first = JSON.parse(ws.sent[0] as string);
    assert.equal(first.account, "alice");
    assert.equal(first.password, "secret");
    assert.equal(first.privacy, false);

    ws.frame(T.reject, { code: "login_failed", reason: "invalid account or password" });
    assert.deepEqual(s.view, { k: "form", message: "wrong_password" });
    s.disconnect();
  } finally {
    mock.timers.reset();
    (globalThis as { WebSocket?: unknown }).WebSocket = prevWS;
  }
});

test("Windows failureKind maps host-specific rejection codes to fix", () => {
  assert.equal(failureKind("privacy_unavailable"), "fix");
  assert.equal(failureKind("agent_unavailable"), "fix");
  assert.equal(failureKind("verify_unavailable"), "fix");
  assert.equal(failureKind("rate_limited"), "fix");
  assert.equal(failureKind("unsupported_version"), "fix");
  assert.equal(failureKind("login_failed"), "wrongPassword");
});

// T02, T03, T04: Graceful privacy disconnect sends TypeBye, pauses input, and reports lock confirmation / failure / timeout.
test("gracefulDisconnect awaits host TypeEnd for lock confirmation, failure, and timeout", async () => {
  const prevWS = (globalThis as { WebSocket?: unknown }).WebSocket;
  (globalThis as { WebSocket?: unknown }).WebSocket = FakeSocket;
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    // Case 1: Host confirms lock via clean TypeEnd.
    FakeSocket.all = [];
    const s1 = new MacSession({
      targetOS: "windows", onState() {}, canvas: () => null, token: async () => "t",
      url: "ws://127.0.0.1:7400/v1/win-remote/connect", peer: "100.64.0.10", name: "PC",
    });
    void s1.connect({ account: "", password: "", auto: false, privacy: true });
    await flush();
    const ws1 = FakeSocket.all[0];
    ws1.onopen?.();
    ws1.frame(T.ready, { version: 2, os: "windows", privacy: "overlay", video_protocol: 2, displays: [{ id: 1, x: 0, y: 0, w: 1920, h: 1080, scale: 1, main: true }] });
    const p1 = s1.gracefulDisconnect(2000);
    assert.equal(s1.closing, true);
    const bye1 = decodeFrame(ws1.sent.at(-1) as Uint8Array);
    assert.equal(bye1?.type, T.bye);
    // Input is blocked while closing.
    const sentBefore = ws1.sent.length;
    s1.sendInput(movePayload(1, 0.5, 0.5));
    assert.equal(ws1.sent.length, sentBefore);
    ws1.frame(T.end, { reason: "controller closed session" });
    assert.deepEqual(await p1, { confirmed: true, lockWarning: false, timedOut: false });

    // Case 2: Host reports unconfirmed lock on TypeEnd.
    FakeSocket.all = [];
    const s2 = new MacSession({
      targetOS: "windows", onState() {}, canvas: () => null, token: async () => "t",
      url: "ws://127.0.0.1:7400/v1/win-remote/connect", peer: "100.64.0.10", name: "PC",
    });
    void s2.connect({ account: "", password: "", auto: false, privacy: true });
    await flush();
    const ws2 = FakeSocket.all[0];
    ws2.onopen?.();
    ws2.frame(T.ready, { version: 2, os: "windows", privacy: "overlay", video_protocol: 2, displays: [] });
    const p2 = s2.gracefulDisconnect(2000);
    ws2.frame(T.error, { code: "privacy_lock_failed", detail: "lock failed" });
    ws2.frame(T.end, { reason: "controller closed session", lock_confirmed: false });
    assert.deepEqual(await p2, { confirmed: false, lockWarning: true, timedOut: false });
    assert.equal(s2.privacyLockWarning, true);

    // Case 3: Timeout waiting for TypeEnd triggers unconfirmed lock warning.
    FakeSocket.all = [];
    const s3 = new MacSession({
      targetOS: "windows", onState() {}, canvas: () => null, token: async () => "t",
      url: "ws://127.0.0.1:7400/v1/win-remote/connect", peer: "100.64.0.10", name: "PC",
    });
    void s3.connect({ account: "", password: "", auto: false, privacy: true });
    await flush();
    const ws3 = FakeSocket.all[0];
    ws3.onopen?.();
    ws3.frame(T.ready, { version: 2, os: "windows", privacy: "overlay", video_protocol: 2, displays: [] });
    const p3 = s3.gracefulDisconnect(1000);
    mock.timers.tick(1100);
    assert.deepEqual(await p3, { confirmed: false, lockWarning: true, timedOut: true });
    assert.equal(s3.privacyLockWarning, true);
  } finally {
    mock.timers.reset();
    (globalThis as { WebSocket?: unknown }).WebSocket = prevWS;
  }
});

// T05, T06, T07, T11, T13: Display switch pauses pointer input until rendered, handles failures, hidden cursor, and non-fatal host errors.
test("display switch pauses pointer input, handles switch failure, hidden cursor, and SAS/no_display errors", async () => {
  const prevWS = (globalThis as { WebSocket?: unknown }).WebSocket;
  (globalThis as { WebSocket?: unknown }).WebSocket = FakeSocket;
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    FakeSocket.all = [];
    const s = new MacSession({
      targetOS: "windows", onState() {}, canvas: () => null, token: async () => "t",
      url: "ws://127.0.0.1:7400/v1/win-remote/connect", peer: "100.64.0.10", name: "PC",
    });
    void s.connect({ account: "", password: "", auto: false, privacy: false });
    await flush();
    const ws = FakeSocket.all[0];
    ws.onopen?.();
    ws.frame(T.ready, {
      version: 2, os: "windows", video_protocol: 2,
      displays: [
        { id: 1, x: 0, y: 0, w: 1920, h: 1080, scale: 1, main: true },
        { id: 2, x: 1920, y: 0, w: 1920, h: 1080, scale: 1, main: false },
      ],
    });
    const rendered = s["videoDecoder"]["cb"].onDisplayRendered!;
    rendered(1);
    const wheel = scrollPayload(0, 10, false);
    const key = keyHidPayload(4, true, 0);
    const before = ws.sent.length;
    s.sendInput(wheel);
    assert.equal(ws.sent.length, before + 1);

    // Re-selecting the already active rendered display is a no-op (does not pause input or arm switch timeout).
    const beforeSame = ws.sent.length;
    s.selectDisplay(1);
    assert.equal(s.switchingDisplay, null);
    assert.equal(s.inputPaused, false);
    assert.equal(ws.sent.length, beforeSame);

    // Request switch to display 2 -> display remains 1 while switchingDisplay=2, pointer clicks are dropped.
    s.selectDisplay(2);
    assert.equal(s.display, 1);
    assert.equal(s.switchingDisplay, 2);
    const countAfterSwitch = ws.sent.length;
    s.sendInput(buttonPayload(1, 0.5, 0.5, 0, true, 1));
    s.sendInput(wheel);
    s.sendInput(key);
    assert.equal(ws.sent.length, countAfterSwitch, "click, wheel and key are blocked while switching");

    // Host reports display_switch_failed -> switchingDisplay clears, display stays 1, errorNotice surfaces.
    ws.frame(T.error, { code: "display_switch_failed", detail: "display 2 detached" });
    assert.equal(s.switchingDisplay, null);
    assert.equal(s.display, 1);
    assert.equal(s.errorNotice?.code, "display_switch_failed");

    rendered(1);
    s.selectDisplay(2);
    ws.frame(T.error, { code: "display_switch_failed", request_id: 1, display_id: 2 });
    assert.equal(s.switchingDisplay, 2, "stale failure ignored");
    mock.timers.tick(5100);
    assert.equal(s.switchingDisplay, null, "unanswered request times out");
    s.selectDisplay(2);
    ws.frame(T.displays, { displays: [{ id: 1, w: 1920, h: 1080, main: true }] });
    assert.equal(s.switchingDisplay, null, "hot unplug cancels the filter");
    const afterRemoval = ws.sent.length;
    rendered(2);
    s.sendInput(key);
    assert.equal(ws.sent.length, afterRemoval);
    rendered(1);
    s.sendInput(wheel);
    assert.equal(ws.sent.length, afterRemoval + 1, "restored output unlocks input");

    // Non-fatal SAS / no_display errors surface in errorNotice while keeping session alive.
    ws.frame(T.error, { code: "sas_failed", detail: "policy disabled" });
    assert.equal(s.view.k, "session");
    assert.equal(s.errorNotice?.code, "sas_failed");

    ws.frame(T.error, { code: "no_display", detail: "headless" });
    assert.equal(s.view.k, "session");
    assert.equal(s.errorNotice?.code, "no_display");
    const lost = ws.sent.length;
    s.sendInput(key);
    s.sendInput(wheel);
    assert.equal(ws.sent.length, lost);
    rendered(1);
    s.sendInput(wheel);
    assert.equal(ws.sent.length, lost + 1);

    // Hidden cursor 10-byte all-zero payload parses as hidden and renders CSS `none`.
    const hidden = parseCursor(new Uint8Array(10));
    assert.ok(hidden?.hidden);
    assert.equal(cursorCss(hidden!, 1), "none");

    s.disconnect();
  } finally {
    mock.timers.reset();
    (globalThis as { WebSocket?: unknown }).WebSocket = prevWS;
  }
});

// Windows session supports audio (with local_muted=false notice), clipboard text+PNG, and files.
test("Windows P3 session enables audio, bidirectional clipboard text/PNG, and files", async () => {
  const prevWS = (globalThis as { WebSocket?: unknown }).WebSocket;
  (globalThis as { WebSocket?: unknown }).WebSocket = FakeSocket;
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    FakeSocket.all = [];
    let audioCfg: { config: string; sr: number; ch: number } | null = null;
    let audioPushed = 0;
    let gotClipText = "";
    let gotClipImg: Uint8Array | null = null;
    const s = new MacSession({
      targetOS: "windows",
      onState() {},
      canvas: () => null,
      token: async () => "t",
      url: "ws://127.0.0.1:7400/v1/win-remote/connect",
      peer: "100.64.0.10",
      name: "PC",
      audio: {
        configure: (config, sr, ch) => { audioCfg = { config, sr, ch }; },
        push: () => { audioPushed++; },
        stop: () => {},
      },
      onClipboard: txt => { gotClipText = txt; },
      onClipboardImage: png => { gotClipImg = png; },
      files: { read: async () => new Uint8Array([1, 2, 3]) },
      paste: {
        offer: async () => true,
        clear: async () => {},
        wants: async () => ({ reads: [], live: false }),
        data: async () => ({ reads: [], live: false }),
      },
    });
    void s.connect({ account: "", password: "", auto: false, privacy: false, audio: true, files: true });
    await flush();
    const ws = FakeSocket.all[0];
    ws.onopen?.();
    const hello = JSON.parse(ws.sent[0] as string);
    assert.equal(hello.audio, true);
    assert.equal(hello.files, true);

    ws.frame(T.ready, {
      version: 2,
      os: "windows",
      video_protocol: 2,
      audio: true,
      clipboard: true,
      clipboard_image: true,
      files: true,
      displays: [{ id: 1, x: 0, y: 0, w: 1920, h: 1080, scale: 1, main: true }],
    });
    assert.equal(s.clipboardOk, true);
    assert.equal(s.clipboardImageOk, true);
    assert.equal(s.filesOk, true);
    assert.equal(s.pasteOk, true);
    const listing = { offer: "first", files: [{ name: "a.txt", size: 1 }] };
    assert.equal(s.offerClipboard("first"), false);
    assert.equal(s.offerFiles(listing), false);
    ws.frame(T.userState, { desktop: "default", user_ready: true });
    assert.equal(s.offerClipboard("first"), true);
    ws.frame(T.stats, { desktop: "winlogon" });
    assert.equal(s.locked, true);
    assert.equal(s.offerFiles(listing), false);
    ws.onmessage?.({ data: encodeFrame(T.macClipboard, new TextEncoder().encode("blocked")).buffer });
    assert.equal(gotClipText, "");
    ws.frame(T.stats, { desktop: "default", locked: false });
    assert.equal(s.offerClipboard("first"), false);
    ws.frame(T.userState, { desktop: "default", user_ready: true });
    assert.equal(s.offerClipboard("first"), true);
    assert.equal(s.offerFiles(listing), true);
    const countReplies = () => ws.sent.filter(b => typeof b !== "string" && decodeFrame(b as Uint8Array)?.type === T.fileData).length;
    const before = countReplies();
    ws.frame(T.fileRead, {offer:"first",seq:27,index:0,offset:0,count:3});
    ws.frame(T.userState, { desktop: "default", user_ready: false });
    assert.equal(s.offerFiles(listing), false);
    ws.frame(T.userState, { desktop: "default", user_ready: true });
    assert.equal(s.offerFiles(listing), true);
    await flush();
    assert.equal(countReplies(), before);
    ws.frame(T.fileState, {offer:"first", state:"failed", reason:"bridge_missing"});
    assert.equal(s.offerFiles(listing), true);

    ws.frame(T.audioState, { state: "on", config: "1190", sample_rate: 48000, channels: 2, local_muted: false });
    assert.deepEqual(audioCfg, { config: "1190", sr: 48000, ch: 2 });
    assert.equal(s.audioNotice, "notMuted");
    const audioPayload = new Uint8Array([0, 0, 0, 0, 0, 0, 0, 1, 0xaa, 0xbb]);
    ws.onmessage?.({ data: encodeFrame(T.audio, audioPayload).buffer });
    assert.equal(audioPushed, 1);

    ws.onmessage?.({ data: encodeFrame(T.macClipboard, new TextEncoder().encode("from-win")).buffer });
    assert.equal(gotClipText, "from-win");

    const samplePng = new Uint8Array(24);
    samplePng.set([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a], 0);
    ws.onmessage?.({ data: encodeFrame(T.macClipboardImage, samplePng).buffer });
    assert.equal(gotClipImg?.length, 24);

    s.disconnect();
  } finally {
    mock.timers.reset();
    (globalThis as { WebSocket?: unknown }).WebSocket = prevWS;
  }
});

test("browser paste shortcut matching excludes shift/alt and non-platform modifiers", () => {
  const base = { code: "KeyV", ctrlKey: false, metaKey: false, altKey: false, shiftKey: false };
  // Windows / Linux browser: only plain Ctrl+V
  assert.equal(isBrowserPasteShortcut({ ...base, ctrlKey: true }, false), true);
  assert.equal(isBrowserPasteShortcut({ ...base, ctrlKey: true, shiftKey: true }, false), false);
  assert.equal(isBrowserPasteShortcut({ ...base, ctrlKey: true, altKey: true }, false), false);
  assert.equal(isBrowserPasteShortcut({ ...base, metaKey: true }, false), false);
  assert.equal(isBrowserPasteShortcut({ ...base, ctrlKey: true, metaKey: true }, false), false);
  assert.equal(isBrowserPasteShortcut({ ...base, code: "KeyC", ctrlKey: true }, false), false);
  // macOS browser: only plain Cmd+V (Ctrl+V must pass through directly)
  assert.equal(isBrowserPasteShortcut({ ...base, metaKey: true }, true), true);
  assert.equal(isBrowserPasteShortcut({ ...base, metaKey: true, shiftKey: true }, true), false);
  assert.equal(isBrowserPasteShortcut({ ...base, ctrlKey: true }, true), false);
  assert.equal(isBrowserPasteShortcut({ ...base, metaKey: true, ctrlKey: true }, true), false);
});

test("browser paste resolution falls back to passthrough when clipboard has no text or allowed PNG", () => {
  const pngFile = { type: "image/png", arrayBuffer: async () => new ArrayBuffer(24) };
  const txtFile = { type: "text/plain", arrayBuffer: async () => new ArrayBuffer(4) };
  assert.deepEqual(
    resolveBrowserPasteAction({ getData: () => "hello", files: [pngFile] }, true),
    { kind: "text", text: "hello" },
  );
  assert.deepEqual(
    resolveBrowserPasteAction({ getData: () => "", files: [pngFile] }, true),
    { kind: "png", file: pngFile },
  );
  // Image clipboard disabled or non-text/non-PNG local clipboard (e.g. remote-internal copy)
  // must still pass KeyV through instead of swallowing Ctrl+V.
  assert.deepEqual(
    resolveBrowserPasteAction({ getData: () => "", files: [pngFile] }, false),
    { kind: "passthrough" },
  );
  assert.deepEqual(
    resolveBrowserPasteAction({ getData: () => "", files: [txtFile] }, true),
    { kind: "passthrough" },
  );
  assert.deepEqual(
    resolveBrowserPasteAction({ getData: () => "", files: [] }, true),
    { kind: "passthrough" },
  );
});

test("Windows session auto-unlocks once on winlogon and discards kept password on default desktop", async () => {
  const prevWS = (globalThis as { WebSocket?: unknown }).WebSocket;
  (globalThis as { WebSocket?: unknown }).WebSocket = FakeSocket;
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    // Case 1: Connecting with password when host reports winlogon sends TypeUnlock exactly once.
    FakeSocket.all = [];
    const s1 = new MacSession({
      targetOS: "windows", onState() {}, canvas: () => null, token: async () => "t",
      url: "ws://127.0.0.1:7400/v1/win-remote/connect", peer: "100.64.0.10", name: "PC",
    });
    void s1.connect({ account: "admin", password: "secret!", auto: true, privacy: false });
    await flush();
    const ws1 = FakeSocket.all[0];
    ws1.onopen?.();
    ws1.frame(T.ready, { version: 2, os: "windows", video_protocol: 2, displays: [] });
    ws1.frame(T.userState, { desktop: "winlogon", user_ready: false });
    const unlockFrames1 = ws1.sent.map(b => decodeFrame(b)).filter(f => f?.type === T.unlock);
    assert.equal(unlockFrames1.length, 1);
    assert.equal(new TextDecoder().decode(unlockFrames1[0]!.payload), "secret!");
    // Subsequent winlogon updates must not re-send the password.
    ws1.frame(T.userState, { desktop: "winlogon", user_ready: false });
    assert.equal(ws1.sent.map(b => decodeFrame(b)).filter(f => f?.type === T.unlock).length, 1);
    s1.disconnect();

    // Case 2: Host starts on default desktop -> kept password is discarded immediately and never sent even if locked later.
    FakeSocket.all = [];
    const s2 = new MacSession({
      targetOS: "windows", onState() {}, canvas: () => null, token: async () => "t",
      url: "ws://127.0.0.1:7400/v1/win-remote/connect", peer: "100.64.0.10", name: "PC",
    });
    void s2.connect({ account: "admin", password: "secret!", auto: true, privacy: false });
    await flush();
    const ws2 = FakeSocket.all[0];
    ws2.onopen?.();
    ws2.frame(T.ready, { version: 2, os: "windows", video_protocol: 2, displays: [] });
    ws2.frame(T.userState, { desktop: "default", user_ready: true });
    ws2.frame(T.userState, { desktop: "winlogon", user_ready: false });
    assert.equal(ws2.sent.map(b => decodeFrame(b)).filter(f => f?.type === T.unlock).length, 0);
    s2.disconnect();

    // Case 3: Blank password direct connect never sends TypeUnlock.
    FakeSocket.all = [];
    const s3 = new MacSession({
      targetOS: "windows", onState() {}, canvas: () => null, token: async () => "t",
      url: "ws://127.0.0.1:7400/v1/win-remote/connect", peer: "100.64.0.10", name: "PC",
    });
    void s3.connect({ account: "", password: "", auto: false, privacy: false });
    await flush();
    const ws3 = FakeSocket.all[0];
    ws3.onopen?.();
    ws3.frame(T.ready, { version: 2, os: "windows", video_protocol: 2, displays: [] });
    ws3.frame(T.userState, { desktop: "winlogon", user_ready: false });
    assert.equal(ws3.sent.map(b => decodeFrame(b)).filter(f => f?.type === T.unlock).length, 0);
    s3.disconnect();
  } finally {
    mock.timers.reset();
    (globalThis as { WebSocket?: unknown }).WebSocket = prevWS;
  }
});

test("Windows stays covered while the password is typed, until the desktop is ready or unlock fails", async () => {
  const prevWS = (globalThis as { WebSocket?: unknown }).WebSocket;
  (globalThis as { WebSocket?: unknown }).WebSocket = FakeSocket;
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    const open = async () => {
      FakeSocket.all = [];
      const s = new MacSession({
        targetOS: "windows",
        onState() {},
        canvas: () => null,
        token: async () => "local-tok",
        videoProbeCheck: async () => ({ supported: true }),
        url: "ws://127.0.0.1:7400/v1/win-remote/connect",
        peer: "100.64.0.10",
        name: "Calabi",
      });
      void s.connect({ account: "me", password: "pw", auto: false });
      await flush();
      const ws = FakeSocket.all[0];
      ws.onopen?.();
      ws.frame(T.ready, { version: 2, os: "windows", displays: [{ id: 1, x: 0, y: 0, w: 1920, h: 1080, scale: 1, main: true }] });
      ws.frame(T.stats, { desktop: "winlogon", locked: true });
      assert.equal(s.cover, true, "lock screen is hidden while signing in");
      return { s, ws };
    };

    const ok = await open();
    ok.ws.frame(T.stats, { desktop: "default", locked: false });
    assert.equal(ok.s.cover, true, "unlocked but the desktop is not ready yet");
    ok.ws.frame(T.userState, { desktop: "default", locked: false, user_ready: true });
    assert.equal(ok.s.cover, true, "the lock screen may still be fading");
    ok.s.setVirtualDisplay(2560, 1440, 150);
    mock.timers.tick(7_000);
    assert.equal(ok.s.cover, true, "the display is still changing size");
    ok.ws.frame(T.displays, { displays: [], virtual: true });
    mock.timers.tick(2_000);
    assert.equal(ok.s.cover, false);
    ok.ws.frame(T.userState, { desktop: "winlogon", locked: true, user_ready: true });
    assert.equal(ok.s.cover, false, "a lock after signing in is shown, to be typed into by hand");
    ok.s.disconnect();

    const failed = await open();
    failed.ws.frame(T.unlockResult, { ok: false, reason: "still-locked" });
    assert.equal(failed.s.cover, false, "a failed unlock shows the lock screen for typing by hand");
    failed.s.disconnect();
  } finally {
    mock.timers.reset();
    (globalThis as { WebSocket?: unknown }).WebSocket = prevWS;
  }
});

test("a physical Windows screen is left alone until something is chosen, then put back", () => {
  assert.equal(physicalRequest(null, 1, null, null), null);
  const first = physicalRequest(null, 1, [1920, 1080], null);
  assert.deepEqual(first, { id: 1, w: 1920, h: 1080, scale: 0 });
  assert.equal(physicalRequest(first, 1, [1920, 1080], null), null);
  assert.deepEqual(physicalRequest(first, 1, [1920, 1080], 150), { id: 1, w: 1920, h: 1080, scale: 150 });
  assert.deepEqual(physicalRequest(first, 1, null, null), { id: 1, w: 0, h: 0, scale: 0 });
  // Another screen starts from its own settings.
  assert.equal(physicalRequest(first, 2, null, null), null);
});

test("a Windows service stopping for an update is reconnected to, unless the lock is unconfirmed", async () => {
  const prev = (globalThis as { WebSocket?: unknown }).WebSocket;
  (globalThis as { WebSocket?: unknown }).WebSocket = FakeSocket;
  try {
    for (const [end, view] of [
      [{ reason: "daemon stopping" }, "connecting"],
      [{ reason: "daemon stopping (privacy lock UNCONFIRMED)", lock_confirmed: false }, "ended"],
      [{ reason: "remote control disabled" }, "ended"],
    ] as const) {
      const s = new MacSession({ targetOS: "windows", onState() {}, canvas: () => null, token: async () => "t",
        url: "ws://localhost", peer: "test", name: "test" });
      void s.connect({ account: "", password: "", auto: false, privacy: true });
      await flush();
      const ws = FakeSocket.all.at(-1)!;
      ws.onopen?.();
      ws.frame(T.ready, { os: "windows", video_protocol: 2, displays: [] });
      ws.frame(T.end, end);
      assert.equal(s.view.k, view, end.reason);
      s.disconnect();
    }
  } finally { (globalThis as { WebSocket?: unknown }).WebSocket = prev; }
});

test("a silent computer is said to be unresponsive until something arrives, not during a sign-in", async () => {
  const prev = (globalThis as { WebSocket?: unknown }).WebSocket;
  (globalThis as { WebSocket?: unknown }).WebSocket = FakeSocket;
  mock.timers.enable({ apis: ["setTimeout", "setInterval", "Date"] });
  try {
    for (const password of ["", "secret"]) {
      const s = new MacSession({ targetOS: "windows", onState() {}, canvas: () => null, token: async () => "t",
        url: "ws://localhost", peer: "test", name: "test", videoProbeCheck: async () => ({ supported: true }) });
      void s.connect({ account: password ? "me" : "", password, auto: false, privacy: false });
      await flush();
      const ws = FakeSocket.all.at(-1)!;
      ws.onopen?.();
      ws.frame(T.ready, { os: "windows", video_protocol: 2, displays: [] });
      for (let i = 0; i < 5; i++) { mock.timers.tick(2000); ws.frame(T.ping); }
      assert.equal(s.networkStalled, false);
      mock.timers.tick(4000);
      assert.equal(s.networkStalled, !s.signingIn);
      ws.frame(T.ping);
      assert.equal(s.networkStalled, false);
      s.disconnect();
    }
  } finally {
    mock.timers.reset();
    (globalThis as { WebSocket?: unknown }).WebSocket = prev;
  }
});
