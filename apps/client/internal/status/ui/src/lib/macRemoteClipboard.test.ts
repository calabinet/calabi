// Clipboard text between this computer and the Mac.
import { test, mock } from "node:test";
import assert from "node:assert/strict";
import { T, decodeFrame, encodeFrame } from "./macRemote/protocol.ts";
import { MacSession } from "./macRemote/session.ts";
import { CLIPBOARD_LIMIT, toLocalText, toMacText } from "./macRemote/clipboard.ts";

class FakeSocket {
  static all: FakeSocket[] = [];
  binaryType = "";
  readyState = 1;
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: ArrayBuffer }) => void) | null = null;
  onclose: ((ev: { code: number }) => void) | null = null;
  onerror: (() => void) | null = null;
  sent: unknown[] = [];
  url: string;
  constructor(url: string) { this.url = url; FakeSocket.all.push(this); }
  send(data: unknown) { this.sent.push(data); }
  close() { /* the page closing its side */ }
  raw(type: number, payload: Uint8Array) {
    const bytes = encodeFrame(type, payload);
    this.onmessage?.({ data: bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer });
  }
  frame(type: number, body?: unknown) {
    this.raw(type, body === undefined ? new Uint8Array(0) : new TextEncoder().encode(JSON.stringify(body)));
  }
  /** The clipboard texts the page sent to the Mac. */
  clips() {
    return this.sent.filter((d): d is Uint8Array => d instanceof Uint8Array)
      .map(d => decodeFrame(d)).filter(f => f?.type === T.clipboard)
      .map(f => new TextDecoder().decode(f!.payload));
  }
}
(globalThis as { WebSocket?: unknown }).WebSocket = Object.assign(FakeSocket, { OPEN: 1 });

const flush = () => new Promise(r => setImmediate(r));

async function started(ready: Record<string, unknown>, received: string[] = []) {
  FakeSocket.all = [];
  const s = new MacSession({
    onState() {}, canvas: () => null, token: async () => "t", url: "ws://x", peer: "mac", name: "Mac",
    onClipboard: text => received.push(text),
  });
  void s.connect({ account: "me", password: "pw", auto: true });
  await flush();
  const ws = FakeSocket.all[0];
  ws.onopen?.();
  ws.frame(T.ready, { version: 1, displays: [], ...ready });
  return { s, ws };
}

test("an older Mac that does not say it takes clipboard text is sent none", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    const { s, ws } = await started({});
    assert.equal(s.view.k, "session");
    assert.equal(s.offerClipboard("hello"), false);
    assert.deepEqual(ws.clips(), []);
    s.disconnect();
  } finally { mock.timers.reset(); }
});

test("the login window takes no clipboard text", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    const { s, ws } = await started({ mode: "login", clipboard: true });
    assert.equal(s.offerClipboard("hello"), false);
    assert.deepEqual(ws.clips(), []);
    s.disconnect();
  } finally { mock.timers.reset(); }
});

test("text goes both ways and does not bounce back", async () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try {
    const received: string[] = [];
    const { s, ws } = await started({ clipboard: true }, received);
    assert.equal(s.offerClipboard("第一行\r\nsecond"), true);
    assert.deepEqual(ws.clips(), ["第一行\nsecond"], "line breaks go as the Mac keeps them");
    assert.equal(s.offerClipboard("第一行\nsecond"), false, "the same text is not sent twice");

    ws.raw(T.macClipboard, new TextEncoder().encode("copied on the Mac"));
    assert.deepEqual(received, ["copied on the Mac"]);
    assert.equal(s.offerClipboard(toLocalText("copied on the Mac", true)), false, "what the Mac sent does not go back");

    ws.raw(T.macClipboard, new Uint8Array([0xff, 0xfe]));
    assert.deepEqual(received, ["copied on the Mac"], "text that is not UTF-8 is dropped");

    assert.equal(s.offerClipboard("a".repeat(CLIPBOARD_LIMIT + 1)), false, "over the limit stays here");
    assert.equal(s.offerClipboard("a".repeat(CLIPBOARD_LIMIT)), true, "at the limit goes");

    ws.frame(T.stats, { locked: true });
    assert.equal(s.offerClipboard("while locked"), false, "nothing goes to a locked Mac");
    ws.frame(T.stats, { locked: false });
    assert.equal(s.offerClipboard("while locked"), true);
    s.disconnect();
  } finally { mock.timers.reset(); }
});

test("line breaks", () => {
  assert.equal(toMacText("a\r\nb\rc\nd"), "a\nb\nc\nd");
  assert.equal(toLocalText("a\nb", true), "a\r\nb");
  assert.equal(toLocalText("a\r\nb", true), "a\r\nb");
  assert.equal(toLocalText("a\nb", false), "a\nb");
});
