// The Mac's sound on this computer.
import { test, mock } from "node:test";
import assert from "node:assert/strict";
import { T, encodeFrame } from "./macRemote/protocol.ts";
import { MacSession, type Host } from "./macRemote/session.ts";
import { AUDIO_LEAD, AUDIO_MAX_AHEAD, parseAudioFrame, placeChunk } from "./macRemote/audio.ts";

class FakeSocket {
  static all: FakeSocket[] = [];
  binaryType = "";
  readyState = 1;
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: ArrayBuffer }) => void) | null = null;
  onclose: ((ev: { code: number }) => void) | null = null;
  onerror: (() => void) | null = null;
  sent: unknown[] = [];
  constructor(_url: string) { FakeSocket.all.push(this); }
  send(data: unknown) { this.sent.push(data); }
  close() { /* the page closing its side */ }
  raw(type: number, payload: Uint8Array) {
    const bytes = encodeFrame(type, payload);
    this.onmessage?.({ data: bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer });
  }
  frame(type: number, body?: unknown) {
    this.raw(type, body === undefined ? new Uint8Array(0) : new TextEncoder().encode(JSON.stringify(body)));
  }
  first() { return JSON.parse(this.sent.find(d => typeof d === "string") as string); }
}
(globalThis as { WebSocket?: unknown }).WebSocket = Object.assign(FakeSocket, { OPEN: 1 });

const flush = () => new Promise(r => setImmediate(r));

type Calls = { configured: string[]; pushed: number; stopped: number };
async function started(audio: boolean | undefined, ready: Record<string, unknown>, withPlayer = true) {
  FakeSocket.all = [];
  const calls: Calls = { configured: [], pushed: 0, stopped: 0 };
  const host: Host = {
    onState() {}, canvas: () => null, token: async () => "t", url: "ws://x", peer: "mac", name: "Mac",
    audio: withPlayer ? { configure: c => calls.configured.push(c), push: () => { calls.pushed++; }, stop: () => { calls.stopped++; } } : undefined,
  };
  const s = new MacSession(host);
  void s.connect({ account: "me", password: "pw", auto: true, audio });
  await flush();
  const ws = FakeSocket.all[0];
  ws.onopen?.();
  ws.frame(T.ready, { version: 1, displays: [], ...ready });
  return { s, ws, calls };
}

const unit = () => new Uint8Array([0, 0, 0, 0, 0, 0, 0, 0, 0x21, 0x10]);

async function withTimers(fn: () => Promise<void>) {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try { await fn(); } finally { mock.timers.reset(); }
}

test("the sign-in's choice goes to the Mac, and only a ticked one", () => withTimers(async () => {
  for (const audio of [true, false, undefined]) {
    const { s, ws } = await started(audio, { audio: true });
    assert.equal(ws.first().audio, audio === true ? true : undefined, `audio=${audio}`);
    assert.equal(ws.first().password, "pw");
    s.disconnect();
  }
}));

test("sound plays only when it was asked for", () => withTimers(async () => {
  const off = await started(false, { audio: true });
  off.ws.frame(T.audioState, { state: "on", config: "1190", sample_rate: 48000, channels: 2, local_muted: true });
  off.ws.raw(T.audio, unit());
  assert.deepEqual(off.calls.configured, []);
  assert.equal(off.calls.pushed, 0);
  assert.equal(off.s.audioNotice, null);
  off.s.disconnect();

  const on = await started(true, { audio: true });
  on.ws.frame(T.audioState, { state: "on", config: "1190", sample_rate: 48000, channels: 2, local_muted: true });
  on.ws.raw(T.audio, unit());
  assert.deepEqual(on.calls.configured, ["1190"]);
  assert.equal(on.calls.pushed, 1);
  assert.equal(on.s.audioNotice, null, "a muted Mac needs no notice");
  on.s.disconnect();
  assert.ok(on.calls.stopped >= 1, "disconnecting stops the sound");
}));

test("the person is told when the sound is not what they asked for", () => withTimers(async () => {
  const cases: [Record<string, unknown>, Record<string, unknown> | null, boolean, string | null][] = [
    [{ audio: true }, { state: "on", config: "1190", local_muted: false }, true, "notMuted"],
    [{ audio: true }, { state: "unsupported" }, true, "unsupported"],
    [{ audio: true }, { state: "failed", reason: "start" }, true, "failed"],
    [{}, null, true, "oldMac"],
    [{ audio: true }, null, false, "noDecoder"],
  ];
  for (const [ready, state, player, notice] of cases) {
    const { s, ws } = await started(true, ready, player);
    if (state) ws.frame(T.audioState, state);
    assert.equal(s.audioNotice, notice, JSON.stringify({ ready, state, player }));
    s.disconnect();
  }
}));

test("a reconnect without a sign-in keeps the choice, a new sign-in replaces it", () => withTimers(async () => {
  const { s } = await started(true, { audio: true });
  void s.connect();
  await flush();
  FakeSocket.all[1].onopen?.();
  assert.equal(FakeSocket.all[1].first().audio, true);
  void s.connect({ account: "me", password: "pw", auto: true });
  await flush();
  FakeSocket.all[2].onopen?.();
  assert.equal(FakeSocket.all[2].first().audio, undefined);
  s.disconnect();
}));

test("sound is placed a little ahead, back to back, and dropped when too much is queued", () => {
  const first = placeChunk(10, 0, 0.02);
  assert.ok(first);
  assert.equal(first.start, 10 + AUDIO_LEAD);
  const second = placeChunk(10.01, first.next, 0.02);
  assert.equal(second?.start, first.next, "the next chunk starts where the last one ends");
  // After a gap (the queue ran dry) the lead is built up again instead of playing late chunks at once.
  assert.equal(placeChunk(20, first.next, 0.02)?.start, 20 + AUDIO_LEAD);
  // Far ahead: dropped, so the delay cannot grow for ever.
  assert.equal(placeChunk(10, 10 + AUDIO_MAX_AHEAD + 0.01, 0.02), null);
});

test("a sound frame is its time in microseconds, then the AAC unit", () => {
  const p = new Uint8Array([0, 0, 0, 1, 0, 0, 0, 2, 0xaa, 0xbb]);
  const f = parseAudioFrame(p);
  assert.equal(f?.us, 0x100000002);
  assert.deepEqual([...f!.data], [0xaa, 0xbb]);
  assert.equal(parseAudioFrame(new Uint8Array(8)), null);
});
