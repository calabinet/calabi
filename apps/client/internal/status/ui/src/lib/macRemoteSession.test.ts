// The hand-over after a login at the Mac's login window: whatever
// happens to the connections that follow the login, the page ends up somewhere it says so.
import { test, mock } from "node:test";
import assert from "node:assert/strict";
import { T, encodeFrame } from "./macRemote/protocol.ts";
import { MacSession, signInStep, type View } from "./macRemote/session.ts";

class FakeSocket {
  static OPEN = 1;
  readyState = FakeSocket.OPEN;
  static all: FakeSocket[] = [];
  binaryType = "";
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: ArrayBuffer }) => void) | null = null;
  onclose: ((ev: { code: number }) => void) | null = null;
  onerror: (() => void) | null = null;
  sent: unknown[] = [];
  url: string;
  constructor(url: string) { this.url = url; FakeSocket.all.push(this); }
  send(data: unknown) { this.sent.push(data); }
  close() { /* the page closing its side */ }
  frame(type: number, body?: unknown) {
    const payload = body === undefined ? new Uint8Array(0) : new TextEncoder().encode(JSON.stringify(body));
    const bytes = encodeFrame(type, payload);
    this.onmessage?.({ data: bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer });
  }
}
(globalThis as { WebSocket?: unknown }).WebSocket = FakeSocket;

function newSession() {
  FakeSocket.all = [];
  return new MacSession({ onState() {}, canvas: () => null, token: async () => "t", url: "ws://x", peer: "mac", name: "Mac" });
}
const flush = () => new Promise(r => setImmediate(r));

const countFrames = (ws: FakeSocket, type: number) =>
  ws.sent.filter(f => f instanceof Uint8Array && f[0] === type).length;

test("Mac focus failures reveal the lock screen and only fixed diagnostic codes can be copied", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    for (const failure of ["ax_denied", "field_missing", "focus_mismatch", "focus_unavailable", "focus_lost"]) {
      const s = newSession();
      await s.connect({ account: "test-user", password: "test-secret", auto: true });
      const ws = FakeSocket.all[0];
      ws.onopen?.();
      ws.frame(T.ready, { version: 1 });
      ws.frame(T.stats, { locked: true });
      assert.equal(s.cover, true);
      ws.frame(T.unlockResult, {
        ok: false, reason: "focus-unconfirmed",
        unlock_steps: ["locked", failure, "test-secret", "submitted\nsecret", { value: "test-user" }],
      });
      assert.equal(s.cover, false);
      assert.deepEqual(s.unlockNotice, { ok: false, reason: "focus-unconfirmed" });
      const log = s.getDiagnosticLogs().join("\n");
      assert.ok(log.includes("unlock: requested"));
      assert.ok(log.includes(`unlock: locked -> ${failure} result=focus-unconfirmed`));
      assert.doesNotMatch(log, /test-user|secret|submitted/);
      ws.frame(T.stats, { locked: true });
      assert.equal(countFrames(ws, T.unlock), 1);
      s.disconnect();
    }
  } finally { mock.timers.reset(); }
});

test("a Mac with its lid shut is told as such and gets the password once a screen is lit", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    const s = newSession();
    await s.connect({ account: "me", password: "pw", auto: true });
    const ws = FakeSocket.all[0];
    ws.onopen?.();
    ws.frame(T.ready, { version: 1 });
    ws.frame(T.stats, { locked: true, lid_closed: true });
    ws.frame(T.stats, { locked: true, lid_closed: true });
    assert.equal(s.lidClosed, false); // an external screen may still be waking
    assert.equal(s.cover, true);
    ws.frame(T.stats, { locked: true, lid_closed: true });
    assert.equal(s.lidClosed, true);
    assert.equal(s.cover, false);
    assert.equal(countFrames(ws, T.unlock), 0);
    ws.frame(T.stats, { locked: true });
    assert.equal(s.lidClosed, false);
    assert.equal(countFrames(ws, T.unlock), 1);
    ws.frame(T.unlockResult, { ok: false, reason: "lid-closed", unlock_steps: ["locked", "lid_closed"] });
    assert.match(s.getDiagnosticLogs().at(-1)!, /locked -> lid_closed result=lid-closed/);
    s.disconnect();
  } finally { mock.timers.reset(); }
});

test("Mac unlock logs distinguish confirmed focus from legacy or malformed results", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    const s = newSession();
    await s.connect({ account: "me", password: "pw", auto: true });
    const ws = FakeSocket.all[0];
    ws.onopen?.();
    ws.frame(T.ready, { version: 1 });
    ws.frame(T.unlockResult, { ok: true, unlock_steps: ["field_found", "clicked", "focus_confirmed", "submitted"] });
    assert.match(s.getDiagnosticLogs().at(-1)!, /field_found -> clicked -> focus_confirmed -> submitted result=success/);
    ws.frame(T.unlockResult, { ok: false, reason: "still-locked" });
    assert.match(s.getDiagnosticLogs().at(-1)!, /no_focus_diagnostics result=still-locked/);
    ws.frame(T.unlockResult, { ok: false, reason: "test-secret", unlock_steps: "test-secret" });
    assert.doesNotMatch(s.getDiagnosticLogs().join("\n"), /test-secret/);
    s.clearDiagnosticLogs();
    assert.deepEqual(s.getDiagnosticLogs(), []);
    s.disconnect();
  } finally { mock.timers.reset(); }
});

test("Mac cleanup can outlast six seconds; only the current socket answers idle heartbeats", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    const s = newSession();
    await s.connect({ account: "me", password: "pw", auto: true });
    for (let i = 0; i < 18; i++) {
      const ws = FakeSocket.all[i];
      ws.onopen?.();
      ws.frame(T.busy);
      mock.timers.tick(1200);
      await flush();
    }
    const ws = FakeSocket.all[18];
    ws.onopen?.();
    ws.frame(T.ready, { version: 1 });
    assert.equal(s.view.k, "session");
    // No timer ticks, as in a throttled background WebView.
    for (let i = 0; i < 6; i++) ws.frame(T.ping);
    assert.equal(countFrames(ws, T.pong), 6);
    ws.frame(T.stats, { locked: true });
    ws.frame(T.stats, { locked: true });
    assert.equal(countFrames(ws, T.unlock), 1);
    s.disconnect();
    ws.frame(T.ping);
    assert.equal(countFrames(ws, T.pong), 6);
  } finally { mock.timers.reset(); }
});

test("a later lock cannot reuse a Mac sign-in after unlock or timer suspension", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval", "Date"], now: 1000 });
  try {
    for (const suspended of [false, true]) {
      const s = newSession();
      await s.connect({ account: "me", password: "pw", auto: true });
      const ws = FakeSocket.all[0];
      ws.onopen?.();
      ws.frame(T.ready, { version: 1 });
      if (suspended) mock.timers.setTime(Date.now() + 60_000);
      else ws.frame(T.stats, { locked: false });
      ws.frame(T.stats, { locked: true });
      assert.equal(countFrames(ws, T.unlock), 0);
      s.disconnect();
    }
  } finally { mock.timers.reset(); }
});

test("Mac busy retries are bounded and cancelled by disconnect", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    for (const cancel of [true, false]) {
      const s = newSession();
      await s.connect({ account: "me", password: "pw", auto: true });
      for (let i = 0; i < (cancel ? 1 : 26); i++) {
        FakeSocket.all[i].frame(T.busy);
        if (cancel) s.disconnect();
        mock.timers.tick(1200);
        await flush();
      }
      assert.equal(FakeSocket.all.length, cancel ? 1 : 26);
      if (!cancel) assert.equal(s.view.k, "failed");
    }
  } finally { mock.timers.reset(); }
});

test("a slow Mac login never submits a second password", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    const s = newSession();
    await s.connect({ account: "me", password: "pw", auto: true });
    const ws = FakeSocket.all[0];
    ws.onopen?.();
    ws.frame(T.ready, { mode: "login" });
    const login = s as unknown as { pictureSeen: boolean; tryAutoType(): void };
    login.pictureSeen = true;
    login.tryAutoType();
    for (let i = 0; i < 80; i++) mock.timers.tick(250);
    assert.equal(countFrames(ws, T.unlock), 1);
    assert.deepEqual(s.view, { k: "login", phase: "manual" });
    s.disconnect();
  } finally { mock.timers.reset(); }
});

// Connects with a password, reaches the login window, and has the login go in.
async function loggedIn(s: MacSession) {
  void s.connect({ account: "me", password: "pw", auto: true });
  await flush();
  const first = FakeSocket.all[0];
  first.onopen?.();
  first.frame(T.ready, { version: 1, mode: "login" });
  assert.equal(s.view.k, "login");
  first.frame(T.failed, { code: "login_handover" });
  assert.equal(s.view.k, "handover");
}

test("a hand-over the Mac turns away ends in a failure that says the login went in", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    const s = newSession();
    await loggedIn(s);
    mock.timers.tick(1500);
    await flush();
    const second = FakeSocket.all[1];
    assert.ok(second, "the hand-over connects again");
    second.onopen?.();
    second.frame(T.failed, { code: "offline", reason: "the Mac did not answer" });
    assert.deepEqual({ k: s.view.k, after: (s.view as { afterLogin?: boolean }).afterLogin }, { k: "failed", after: true });
  } finally { mock.timers.reset(); }
});

test("a hand-over connection that just closes is a failure, not a wait for ever", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    const s = newSession();
    await loggedIn(s);
    mock.timers.tick(1500);
    await flush();
    FakeSocket.all[1].onclose?.({ code: 1006 });
    assert.equal(s.view.k, "failed");
  } finally { mock.timers.reset(); }
});

test("a hand-over that never hears back gives up after its time limit", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    const s = newSession();
    await loggedIn(s);
    mock.timers.tick(1500);
    await flush();
    FakeSocket.all[1].onopen?.();
    mock.timers.tick(119_000);
    assert.equal(s.view.k, "handover");
    mock.timers.tick(2_000);
    assert.equal(s.view.k, "failed");
    assert.equal((s.view as { code: string }).code, "handover_timeout");
  } finally { mock.timers.reset(); }
});

test("a busy answer during the hand-over keeps handing over instead of logging in again", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    const s = newSession();
    await loggedIn(s);
    mock.timers.tick(1500);
    await flush();
    FakeSocket.all[1].frame(T.busy);
    assert.equal(s.view.k, "handover");
    mock.timers.tick(1200);
    await flush();
    const third = FakeSocket.all[2];
    third.onopen?.();
    const first = JSON.parse(third.sent[0] as string);
    assert.equal(first.password, undefined, "no password is sent again");
    assert.equal(s.view.k, "handover");
  } finally { mock.timers.reset(); }
});

// The page lays the canvas out from the picture size it was last told; a new size from the decoder
// must be told at once, or it keeps the old shape (black bars at the sides) until something else
// happens to change the page (real Mac, 2026-12-16: leaving and re-entering full screen).
test("a new picture size reaches the page at once", async () => {
  let size = { w: 1024, h: 640 };
  class FakeDecoder {
    state = "configured"; decodeQueueSize = 0;
    private out: (f: unknown) => void;
    constructor(init: { output: (f: unknown) => void }) { this.out = init.output; }
    configure() { /* nothing to set up */ }
    decode() { this.out({ displayWidth: size.w, displayHeight: size.h, close() { /* done */ } }); }
    close() { this.state = "closed"; }
  }
  const g = globalThis as Record<string, unknown>;
  const saved = { d: g.VideoDecoder, c: g.EncodedVideoChunk };
  g.VideoDecoder = FakeDecoder;
  g.EncodedVideoChunk = class { init: unknown; constructor(init: unknown) { this.init = init; } };
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    FakeSocket.all = [];
    const canvas = { width: 16, height: 9, getContext: () => ({ drawImage() { /* drawn */ } }) };
    const told: string[] = [];
    const s = new MacSession({ onState() { told.push(`${canvas.width}x${canvas.height}`); }, canvas: () => canvas as never, token: async () => "t", url: "ws://x", peer: "mac", name: "Mac" });
    void s.connect({ account: "me", password: "pw", auto: true });
    await flush();
    const ws = FakeSocket.all[0];
    ws.onopen?.();
    ws.frame(T.ready, { version: 1, displays: [] });
    const sps = [0x67, 0x64, 0x00, 0x28, 0xac], pps = [0x68, 0xee, 0x3c], idr = [0x65, 1, 2, 3, 4];
    const key = new Uint8Array([...new Uint8Array(16), 1, 0, 0, 0, 1, ...sps, 0, 0, 0, 1, ...pps, 0, 0, 1, ...idr]);
    const send = (payload: Uint8Array) => {
      const bytes = encodeFrame(T.video, payload);
      ws.onmessage?.({ data: bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer });
    };
    send(key);
    assert.equal(told.at(-1), "1024x640", "the first picture size was not told");
    size = { w: 1920, h: 1080 }; // the Mac's display grew: the decoder hands out bigger pictures
    send(key);
    assert.equal(`${canvas.width}x${canvas.height}`, "1920x1080");
    assert.equal(told.at(-1), "1920x1080", "the new picture size was not told to the page");
    s.disconnect();
  } finally { mock.timers.reset(); g.VideoDecoder = saved.d; g.EncodedVideoChunk = saved.c; }
});

test("the first desktop handover is prompt and later attempts keep their backoff", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    const s = newSession();
    await loggedIn(s);
    mock.timers.tick(350);
    await flush();
    assert.equal(FakeSocket.all.length, 2);
    const second = FakeSocket.all[1];
    second.onopen?.();
    second.frame(T.failed, { code: "login_handover" });
    mock.timers.tick(1499);
    await flush();
    assert.equal(FakeSocket.all.length, 2);
    mock.timers.tick(1);
    await flush();
    assert.equal(FakeSocket.all.length, 3);
    s.disconnect();
  } finally { mock.timers.reset(); }
});

test("one final Mac display list settles superseded window sizes", async () => {
  const s = newSession();
  try {
    await s.connect();
    const ws = FakeSocket.all[0];
    ws.onopen?.();
    ws.frame(T.ready, { version: 1 });
    s.setVirtualDisplay(1280, 720, 100);
    s.setVirtualDisplay(1920, 1080, 100);
    assert.equal(s.resizing, true);
    ws.frame(T.displays, { displays: [], status_only: true });
    assert.equal(s.resizing, true);
    ws.frame(T.displays, { displays: [{ id: 1, w: 1920, h: 1080 }] });
    assert.equal(s.resizing, false);
  } finally { s.disconnect(); }
});

test("Mac handover reports only numeric, known timing fields on desktop ready and reject", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    for (const type of [T.ready, T.reject]) {
      const s = newSession();
      await loggedIn(s);
      mock.timers.tick(350);
      await flush();
      const ws = FakeSocket.all[1];
      ws.onopen?.();
      ws.frame(type, { version: 1, code: "permissions", preflight_attempts: 2, capture_attempts: 1,
        preflight_rounds: [
          { ms: { total: 1200, permissions: 1100 }, result: "connect-timeout" },
          { ms: { total: 1250, permissions: 220 }, result: type === T.ready ? "ok" : "missing" },
          { ms: { total: -1 }, result: "test-secret" },
        ],
        handover_ms: { total: 11700, login_reconnect: 1800, admission: 5, preflight: 3450,
          permissions: 1320, screen_lock: "test-secret", os: -1, guard: 1600, release: 25,
          wake_hold: 8, capture: 4700, displays: 112, extra_secret: 42 } });
      const log = s.getDiagnosticLogs().filter(line => line.includes("handover:")).join("\n");
      assert.match(log, /total=11700ms login_reconnect=1800ms/);
      assert.match(log, /preflight permissions=1320ms/);
      assert.match(log, /preflight #1 total=1200ms permissions=1100ms result=agent-connect-timeout/);
      assert.ok(log.includes("preflight #2 total=1250ms permissions=220ms result=" + (type === T.ready ? "ok" : "missing-permission")));
      assert.match(log, /capture_start=4700ms display_list=112ms/);
      assert.match(log, /attempts preflight=2 capture_start=1/);
      assert.doesNotMatch(log, /secret|lock_setting=| os=/);
      s.disconnect();
    }
  } finally { mock.timers.reset(); }
});

async function macDesktop() {
  const s = newSession();
  await s.connect({ account: "me", password: "private-test", auto: true, audio: true, files: true });
  const ws = FakeSocket.all[0];
  ws.onopen?.();
  ws.frame(T.ready, { version: 1, displays: [] });
  return { s, ws };
}

async function nextMacAttempt() {
  const before = FakeSocket.all.length;
  mock.timers.tick(2999);
  await flush();
  assert.equal(FakeSocket.all.length, before);
  mock.timers.tick(1);
  await flush();
  assert.equal(FakeSocket.all.length, before + 1);
  const next = FakeSocket.all[before];
  next.onopen?.();
  return next;
}

test("Mac pkg restart waits through service downtime and busy without replaying credentials", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval", "Date"] });
  try {
    const { s, ws } = await macDesktop();
    ws.frame(T.end, { reason: "the guard failed: terminated_by_signal_15" });
    ws.onclose?.({ code: 1006 });
    assert.equal(s.reconnecting, true);
    assert.equal(s.view.k, "connecting");
    for (const code of ["refused", "offline", "timeout", "busy", "login_in_progress"]) {
      const next = await nextMacAttempt();
      next.frame(code === "busy" ? T.busy : code === "login_in_progress" ? T.reject : T.failed, { code });
      assert.equal(s.reconnecting, true);
    }
    const current = await nextMacAttempt();
    for (const attempt of FakeSocket.all.slice(1)) {
      const hello = JSON.parse(attempt.sent[0] as string);
      assert.equal(hello.account, undefined);
      assert.equal(hello.password, undefined);
      assert.equal(hello.audio, true);
      assert.equal(hello.files, true);
    }
    current.frame(T.ready, { version: 1 });
    current.frame(T.stats, { locked: true });
    assert.equal(countFrames(current, T.unlock), 0);
    assert.equal(s.cover, false);
    assert.equal(s.reconnecting, false);
    ws.onclose?.({ code: 1006 });
    ws.frame(T.end, { reason: "daemon stopping" });
    mock.timers.tick(181000);
    await flush();
    assert.equal(s.view.k, "session");
    assert.equal(FakeSocket.all.length, 7);
    s.disconnect();
  } finally { mock.timers.reset(); }
});

test("Mac service restart or transport loss retries, but user exit and privacy failures stay ended", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    for (const reason of ["daemon stopping", "controller disconnected", "controller silent for too long"]) {
      const { s, ws } = await macDesktop();
      ws.frame(T.end, { reason });
      assert.equal(s.reconnecting, true);
      s.disconnect();
      mock.timers.tick(4000);
      await flush();
      assert.equal(FakeSocket.all.length, 1);
    }
    for (const reason of ["the person at the Mac used the exit gesture", "switched off",
      "another user is using this Mac", "no user is logged in at the Mac", "the guard failed: local_exit_gesture",
      "the guard failed: input_blocking_could_not_be_enabled", "the guard exited", "unknown"]) {
      const { s, ws } = await macDesktop();
      ws.frame(T.end, { reason });
      ws.onclose?.({ code: 1006 });
      mock.timers.tick(4000);
      await flush();
      assert.equal(s.view.k, "ended", reason);
      assert.equal(FakeSocket.all.length, 1);
      s.disconnect();
    }
    const { s, ws } = await macDesktop();
    ws.frame(T.end, { reason: "daemon stopping", lock_confirmed: false });
    assert.equal(s.reconnecting, false);
    s.disconnect();
    ws.onclose?.({ code: 1006 });
    assert.equal(s.reconnecting, false);
  } finally { mock.timers.reset(); }
});

test("Mac reconnect stops for authorization, login, explicit refusal or manual cancellation", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    for (const code of ["permissions", "refused", "other_user", "unauthorized", "login_failed", "account_required", "login"]) {
      const { s, ws } = await macDesktop();
      ws.onclose?.({ code: 1006 });
      const next = await nextMacAttempt();
      if (code === "login") next.frame(T.ready, { mode: "login" });
      else next.frame(T.reject, { code });
      next.onclose?.({ code: 1006 });
      mock.timers.tick(181000);
      await flush();
      assert.equal(s.reconnecting, false);
      assert.equal(s.view.k, ["login_failed", "account_required", "login"].includes(code) ? "form" : "failed");
      assert.equal(FakeSocket.all.length, 2);
      s.disconnect();
    }
    const { s, ws } = await macDesktop();
    ws.onclose?.({ code: 1006 });
    s.showForm();
    mock.timers.tick(181000);
    await flush();
    assert.equal(FakeSocket.all.length, 1);
    assert.equal(s.view.k, "form");
    s.disconnect();
  } finally { mock.timers.reset(); }
});

test("Mac reconnect has one 180s deadline even when the last attempt hangs", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval", "Date"] });
  try {
    const { s, ws } = await macDesktop();
    ws.onclose?.({ code: 1006 });
    const first = await nextMacAttempt();
    first.onclose?.({ code: 1006 });
    const stalled = await nextMacAttempt();
    mock.timers.tick(173999);
    assert.equal(s.reconnecting, true);
    mock.timers.tick(1);
    stalled.frame(T.ready, { version: 1 });
    assert.equal(s.reconnecting, false);
    assert.deepEqual(s.view, { k: "failed", code: "timeout" });
    s.disconnect();
  } finally { mock.timers.reset(); }
});

test("Mac startup logs show dial, guard, display and first encode timings without raw metadata", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  const s = newSession();
  try {
    await loggedIn(s);
    mock.timers.tick(350);
    await flush();
    const ws = FakeSocket.all[1];
    ws.onopen?.();
    ws.frame(T.connecting, { resolve_ms: 17 });
    ws.frame(T.connected, { ip: "private-address", dial_ms: 6250 });
    ws.frame(T.ready, { version: 1, handover_ms: { total: 15837, guard: 5044,
      guard_launch: 23, guard_connect: 4500, guard_verify: 12, guard_known: 1, check_known: 0, capture_connect: 2100, guard_hello: 4, guard_arm: 516,
      guard_overlay: 200, guard_visible: 250, guard_input: "private-data" } });
    ws.frame(T.displays, { displays: [], capture_epoch: 1, display_callbacks: 4,
      virtual_ms: { total: 2853, install: 300, online_awake: 750, mirror: 1200, mode: 600, confirm: 3, ok: 1 } });
    const capture = { epoch: 3, generation: 1, display: 32, stop: 94, content: 101, filter: 2106,
      stream_request: 2150, stream_ready: 2290, pixels: 2297, encoder_start: 2298, encoder_ready: 2317,
      submit: 2318, encoded: 2330, unknown: "private-data" };
    ws.frame(T.stats, { locked: false, capture_ms: capture });
    ws.frame(T.stats, { locked: false, capture_ms: capture });
    ws.frame(T.stats, { locked: false, capture_ms: { epoch: -1, display: "private-data" } });
    const log = s.getDiagnosticLogs().join("\n");
    assert.match(log, /dial: #2 connecting waited=/);
    assert.match(log, /resolve=17ms/);
    assert.match(log, /dial=6250ms/);
    assert.match(log, /launch_to_connect=4500ms verify=12ms/);
    assert.match(log, /capture launch_to_connect=2100ms/);
    assert.match(log, /code-hash guard=hit permission_check=miss$/m);
    assert.doesNotMatch(log, /[^\x00-\x7f]/); // the log is English only
    assert.match(log, /overlay=200ms visible_confirm=250ms/);
    assert.match(log, /mirror=1200ms/);
    assert.match(log, /callbacks=4 epoch=1/);
    assert.match(log, /window_filter=2005ms stream_start=140ms encoder_init=19ms first_key_encode=12ms/);
    assert.equal(log.match(/first_key_out=/g)?.length, 1);
    assert.doesNotMatch(log, /private-|input_block=/);
    assert.equal(s.view.k, "session");
  } finally { s.disconnect(); mock.timers.reset(); }
});

test("a dark login window is nudged every 1.5s, without five Shifts in a row, until it lights", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    const s = newSession();
    await s.connect({ account: "me", password: "pw", auto: true });
    const ws = FakeSocket.all[0];
    ws.onopen?.();
    ws.frame(T.ready, { version: 1, mode: "login" });
    const keys = () => ws.sent.filter((f): f is Uint8Array => f instanceof Uint8Array && f[0] === T.input && f[5] === 4 && f[8] === 1)
      .map(f => (f[6] << 8) | f[7]);
    for (let i = 0; i < 4; i++) mock.timers.tick(1_500);
    assert.deepEqual(keys(), [56, 59, 56, 59]);
    (s as unknown as { pictureSeen: boolean }).pictureSeen = true; // lit
    for (let i = 0; i < 4; i++) mock.timers.tick(1_500);
    assert.equal(keys().length, 4);
    s.disconnect();
  } finally { mock.timers.reset(); }
});

// Reaches a dark login window; net says how its picture is arriving.
async function darkLogin() {
  const s = newSession();
  await s.connect({ account: "me", password: "pw", auto: true });
  FakeSocket.all[0].onopen?.();
  FakeSocket.all[0].frame(T.ready, { version: 1, mode: "login" });
  const net = (receiving: boolean, idle = 0) =>
    FakeSocket.all[0].frame(T.loginNet, { bytes: 3_000_000, updates: 1, receiving, idle_ms: idle, size: 2_900_000, took_ms: 4000 });
  const seconds = async (n: number, each?: () => void) => {
    for (let i = 0; i < n; i++) { each?.(); mock.timers.tick(1000); await flush(); }
  };
  return { s, net, seconds };
}

test("a login window picture that is still arriving is not thrown away", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    const { s, net, seconds } = await darkLogin();
    await seconds(28, () => net(true));
    assert.equal(FakeSocket.all.length, 1);
    assert.deepEqual(s.view, { k: "login", phase: "typing" });
    assert.match(s.getDiagnosticLogs().join("\n"), /login-net: received=2930KB frames=1 receiving=2832KB took=4000ms/);
    // It arrives after all, later than the old limit: the password is still typed, once.
    const login = s as unknown as { pictureSeen: boolean; tryAutoType(): void };
    login.pictureSeen = true;
    login.tryAutoType();
    await seconds(4);
    assert.equal(countFrames(FakeSocket.all[0], T.unlock), 1);
    s.disconnect();
  } finally { mock.timers.reset(); }
});

test("a dark login window reconnects when nothing is arriving, or the line is stuck", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    for (const last of [[false, 0], [true, 6000]] as [boolean, number][]) {
      const { s, net, seconds } = await darkLogin();
      await seconds(14, () => net(true));
      assert.equal(FakeSocket.all.length, 1);
      net(...last);
      await seconds(3);
      assert.equal(FakeSocket.all.length, 2);
      s.disconnect();
    }
  } finally { mock.timers.reset(); }
});

test("a picture that never completes ends in manual, and a quiet dark one still reconnects at ten seconds", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    const slow = await darkLogin();
    await slow.seconds(45, () => slow.net(true));
    assert.equal(FakeSocket.all.length, 1);
    assert.deepEqual(slow.s.view, { k: "login", phase: "manual" });
    slow.s.disconnect();
    const quiet = await darkLogin();
    await quiet.seconds(12);
    assert.equal(FakeSocket.all.length, 2);
    quiet.s.disconnect();
  } finally { mock.timers.reset(); }
});

// Right after a login macOS counts the session as unlocked while it still shows "logging in".
test("after a login the desktop is uncovered only once the login is done and a picture is there", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    const picture = (s: MacSession) => (s as unknown as { videoDecoder: { cb: { onVideoReady(r: object): void } } }).videoDecoder.cb.onVideoReady({ generation: 1 });
    const desktop = async (ready: object) => {
      const s = newSession();
      await loggedIn(s);
      mock.timers.tick(350);
      await flush();
      const ws = FakeSocket.all[1];
      ws.onopen?.();
      ws.frame(T.ready, { version: 1, ...ready });
      return { s, ws };
    };
    const v2 = { video_protocol: 2 };

    // The picture comes late: the delay counts from it, not from the first report.
    let { s, ws } = await desktop(v2);
    ws.frame(T.stats, { locked: false, login_done: true });
    mock.timers.tick(5_000);
    assert.equal(s.cover, true);
    picture(s);
    mock.timers.tick(999);
    assert.equal(s.cover, true);
    mock.timers.tick(1);
    assert.equal(s.cover, false);
    ws.frame(T.stats, { locked: false, login_done: false }); // shown stays shown
    assert.equal(s.cover, false);
    s.disconnect();

    // The login is still going on, with a picture of it.
    ({ s, ws } = await desktop(v2));
    ws.frame(T.stats, { locked: false, login_done: false });
    picture(s);
    mock.timers.tick(5_000);
    assert.equal(s.cover, true);
    // A lock that appears only now still gets the password.
    ws.frame(T.stats, { locked: true, login_done: true });
    assert.equal(countFrames(ws, T.unlock), 1);
    ws.frame(T.stats, { locked: false, login_done: true });
    mock.timers.tick(1_000);
    assert.equal(s.cover, false);
    assert.match(s.getDiagnosticLogs().join("\n"), /login_done=false[^]*login_done=true[^]*desktop: shown/);
    s.disconnect();

    // Never done, never a picture: shown anyway in the end.
    ({ s, ws } = await desktop(v2));
    ws.frame(T.stats, { locked: false, login_done: false });
    mock.timers.tick(14_999);
    assert.equal(s.cover, true);
    mock.timers.tick(1);
    assert.equal(s.cover, false);
    s.disconnect();

    // An older Mac says neither.
    ({ s, ws } = await desktop({}));
    ws.frame(T.stats, { locked: false });
    mock.timers.tick(1_000);
    assert.equal(s.cover, false);
    s.disconnect();
  } finally { mock.timers.reset(); }
});

// The sign-in window goes away, and the remote window comes up, only once the password was accepted.
test("a Mac's sign-in is accepted only after the Mac has checked the password", async () => {
  const before = (globalThis as { WebSocket?: unknown }).WebSocket;
  (globalThis as { WebSocket?: unknown }).WebSocket = FakeSocket;
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  const steps = async (type: number, payload: object) => {
    FakeSocket.all = [];
    const s = new MacSession({ targetOS: "darwin", onState() {}, canvas: () => null, token: async () => "t", url: "ws://x", peer: "100.64.0.38", name: "Mac" });
    void s.connect({ account: "me", password: "pw", auto: true });
    const asked = signInStep(s.view);
    for (let i = 0; i < 8; i++) await Promise.resolve();
    const ws = FakeSocket.all[0];
    ws.onopen?.();
    const sent = signInStep(s.view);
    const bytes = encodeFrame(type, new TextEncoder().encode(JSON.stringify(payload)));
    ws.onmessage?.({ data: bytes.slice().buffer as ArrayBuffer });
    const answered = signInStep(s.view);
    s.disconnect();
    return [asked, sent, answered];
  };
  try {
    assert.deepEqual(await steps(T.reject, { code: "login_failed" }), [null, null, "refused"]);
    assert.deepEqual(await steps(T.ready, { version: 1, os: "darwin", displays: [] }), [null, null, "accepted"]);
    assert.deepEqual(await steps(T.ready, { version: 1, os: "darwin", mode: "login" }), [null, null, "accepted"]);
    assert.deepEqual(await steps(T.reject, { code: "too_many_attempts" }), [null, null, "failed"]);
  } finally {
    mock.timers.reset();
    (globalThis as { WebSocket?: unknown }).WebSocket = before;
  }
  const waiting: View[] = [{ k: "connecting" }, { k: "form" }, { k: "login", phase: "waking" }];
  for (const v of waiting) assert.equal(signInStep(v), null);
  assert.equal(signInStep({ k: "handover" }), "accepted");
});
