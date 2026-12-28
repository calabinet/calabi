// Files copied on the Mac, pasted here.
import { test, mock } from "node:test";
import assert from "node:assert/strict";
import { T, decodeFrame, encodeFrame } from "./macRemote/protocol.ts";
import { MacSession, type Host, type PasteReply } from "./macRemote/session.ts";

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
  frame(type: number, body?: unknown) { this.raw(type, body === undefined ? new Uint8Array(0) : new TextEncoder().encode(JSON.stringify(body))); }
  frames(type: number) {
    return this.sent.filter((d): d is Uint8Array => d instanceof Uint8Array).map(d => decodeFrame(d)!).filter(f => f.type === type);
  }
  reads() { return this.frames(T.macFileRead).map(f => JSON.parse(new TextDecoder().decode(f.payload))); }
}
(globalThis as { WebSocket?: unknown }).WebSocket = Object.assign(FakeSocket, { OPEN: 1 });

const flush = async () => { for (let i = 0; i < 5; i++) await new Promise(r => setImmediate(r)); };

interface Calls {
  offers: { offer: string; files: { name: string; size: number }[] }[];
  clears: string[];
  data: { offer: string; index: number; offset: number; status: number; bytes: number[] }[];
  wants: PasteReply[]; // answered in order, then nothing
  afterData: PasteReply[];
}

async function started(files: boolean, ready: Record<string, unknown>, paste = true) {
  FakeSocket.all = [];
  const calls: Calls = { offers: [], clears: [], data: [], wants: [], afterData: [] };
  const host: Host = {
    onState() {}, canvas: () => null, token: async () => "t", url: "ws://x", peer: "mac", name: "Mac",
    paste: paste ? {
      offer: async (offer, list) => { calls.offers.push({ offer, files: list }); return true; },
      clear: async offer => { calls.clears.push(offer); },
      wants: async () => calls.wants.shift() ?? { reads: [], live: true },
      data: async (offer, index, offset, status, bytes) => {
        calls.data.push({ offer, index, offset, status, bytes: [...bytes] });
        return calls.afterData.shift() ?? { reads: [], live: true };
      },
    } : undefined,
  };
  const s = new MacSession(host);
  void s.connect({ account: "me", password: "pw", auto: true, files });
  await flush();
  const ws = FakeSocket.all[0];
  ws.onopen?.();
  ws.frame(T.ready, { version: 1, displays: [], ...ready });
  return { s, ws, calls };
}

async function withTimers(fn: () => Promise<void>) {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try { await fn(); } finally { mock.timers.reset(); }
}

const offer = { offer: "m1", files: [{ name: "季度报告.pdf", size: 100000 }, { name: "a.txt", size: 10 }] };

test("the Mac's files are handed on only where everything allows them", () => withTimers(async () => {
  const cases: [string, boolean, Record<string, unknown>, boolean, boolean][] = [
    ["not allowed at sign-in", false, { files: true }, true, false],
    ["an older Mac", true, {}, true, false],
    ["the login window", true, { mode: "login", files: true }, true, false],
    ["nothing here to paste into (a browser, a Mac)", true, { files: true }, false, false],
    ["all of them", true, { files: true }, true, true],
  ];
  for (const [what, files, ready, paste, ok] of cases) {
    const { s, ws, calls } = await started(files, ready, paste);
    assert.equal(s.pasteOk, ok, what);
    ws.frame(T.macFileOffer, offer);
    await flush();
    assert.equal(calls.offers.length, ok ? 1 : 0, what);
    s.disconnect();
  }
}));

test("Explorer's pieces go to the Mac and its bytes come back to the agent", () => withTimers(async () => {
  const { s, ws, calls } = await started(true, { files: true });
  calls.wants.push({ reads: [{ index: 0, offset: 0, count: 65536 }, { index: 0, offset: 65536, count: 34464 }], live: true });
  ws.frame(T.macFileOffer, offer);
  await flush();
  assert.deepEqual(calls.offers, [offer]);
  const reads = ws.reads();
  assert.deepEqual(reads.map(r => [r.offer, r.index, r.offset, r.count]), [["m1", 0, 0, 65536], ["m1", 0, 65536, 34464]]);
  assert.notEqual(reads[0].seq, reads[1].seq);

  // The answer to the second read; the agent then wants the small file.
  calls.afterData.push({ reads: [{ index: 1, offset: 0, count: 10 }], live: true });
  const answer = new Uint8Array(5 + 3);
  new DataView(answer.buffer).setUint32(0, reads[1].seq);
  answer.set([7, 8, 9], 5);
  ws.raw(T.macFileData, answer);
  await flush();
  assert.deepEqual(calls.data, [{ offer: "m1", index: 0, offset: 65536, status: 0, bytes: [7, 8, 9] }]);
  assert.deepEqual(ws.reads().slice(2).map(r => [r.index, r.offset, r.count]), [[1, 0, 10]], "the next read goes at once");

  // A failed read is passed on as such; an answer nobody asked for is dropped.
  const failed = new Uint8Array(5);
  new DataView(failed.buffer).setUint32(0, reads[0].seq);
  failed[4] = 1;
  ws.raw(T.macFileData, failed);
  ws.raw(T.macFileData, failed);
  const stray = new Uint8Array(5);
  new DataView(stray.buffer).setUint32(0, 999);
  ws.raw(T.macFileData, stray);
  await flush();
  assert.deepEqual(calls.data.slice(1).map(d => [d.offset, d.status]), [[0, 1]]);

  // The pump keeps asking while the offer stands.
  calls.wants.push({ reads: [{ index: 0, offset: 0, count: 65536 }], live: true });
  mock.timers.tick(300);
  await flush();
  assert.equal(ws.reads().length, 4);
  s.disconnect();
}));

test("a refusal is said; something else copied, a new offer and the end withdraw the offer", () => withTimers(async () => {
  const { s, ws, calls } = await started(true, { files: true });
  ws.frame(T.macFileOffer, { refused: "folder" });
  assert.deepEqual(s.macRefusal, { reason: "folder", n: 1 });
  assert.equal(calls.offers.length, 0);

  ws.frame(T.macFileOffer, offer);
  await flush();
  ws.frame(T.macFileOffer, { clear: true });
  await flush();
  assert.deepEqual(calls.clears, ["m1"]);

  ws.frame(T.macFileOffer, { ...offer, offer: "m2" });
  await flush();
  ws.frame(T.macFileOffer, { ...offer, offer: "m3" });
  await flush();
  assert.deepEqual(calls.clears, ["m1", "m2"]);
  s.disconnect();
  await flush();
  assert.deepEqual(calls.clears, ["m1", "m2", "m3"]);
}));

test("an offer that breaks the rules is not handed on; the agent dropping it stops the asking", () => withTimers(async () => {
  const { s, ws, calls } = await started(true, { files: true });
  for (const bad of [{ offer: "x", files: [] }, { offer: "x", files: [{ name: "a", size: -1 }] }, { offer: 5, files: [{ name: "a", size: 1 }] }, { offer: "x", files: [{ size: 1 }] }]) {
    ws.frame(T.macFileOffer, bad);
  }
  await flush();
  assert.equal(calls.offers.length, 0);
  calls.wants.push({ reads: [], live: false });
  ws.frame(T.macFileOffer, offer);
  await flush();
  mock.timers.tick(1000);
  await flush();
  assert.equal(calls.wants.length, 0);
  calls.wants.push({ reads: [{ index: 0, offset: 0, count: 1 }], live: true });
  mock.timers.tick(1000);
  await flush();
  assert.equal(ws.reads().length, 0, "no more asking once the agent no longer has the offer");
  s.disconnect();
}));
