// Files copied on this computer, pasted on the Mac.
import { test, mock } from "node:test";
import assert from "node:assert/strict";
import { T, decodeFrame, encodeFrame } from "./macRemote/protocol.ts";
import { MacSession, type Host } from "./macRemote/session.ts";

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
  frame(type: number, body?: unknown) {
    const bytes = encodeFrame(type, body === undefined ? new Uint8Array(0) : new TextEncoder().encode(JSON.stringify(body)));
    this.onmessage?.({ data: bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer });
  }
  first() { return JSON.parse(this.sent.find(d => typeof d === "string") as string); }
  frames(type: number) {
    return this.sent.filter((d): d is Uint8Array => d instanceof Uint8Array).map(d => decodeFrame(d)!).filter(f => f.type === type);
  }
}
(globalThis as { WebSocket?: unknown }).WebSocket = Object.assign(FakeSocket, { OPEN: 1 });

const flush = () => new Promise(r => setImmediate(r));
const listing = { offer: "o1", files: [{ name: "a.txt", size: 5 }] };
const content = new TextEncoder().encode("hello");

type Reads = { offer: string; index: number; offset: number; count: number }[];
async function started(files: boolean | undefined, ready: Record<string, unknown>, opts: { reader?: boolean; fail?: boolean } = {}) {
  FakeSocket.all = [];
  const reads: Reads = [];
  const host: Host = {
    onState() {}, canvas: () => null, token: async () => "t", url: "ws://x", peer: "mac", name: "Mac",
    files: opts.reader === false ? undefined : {
      read: async (offer, index, offset, count) => {
        reads.push({ offer, index, offset, count });
        if (opts.fail) throw new Error("changed");
        return content.slice(offset, offset + count);
      },
    },
  };
  const s = new MacSession(host);
  void s.connect({ account: "me", password: "pw", auto: true, files });
  await flush();
  const ws = FakeSocket.all[0];
  ws.onopen?.();
  ws.frame(T.ready, { version: 1, displays: [], ...ready });
  return { s, ws, reads };
}

async function withTimers(fn: () => Promise<void>) {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  try { await fn(); } finally { mock.timers.reset(); }
}

test("the sign-in's choice goes to the Mac, and only a ticked one", () => withTimers(async () => {
  for (const files of [true, false, undefined]) {
    const { s, ws } = await started(files, { files: true });
    assert.equal(ws.first().files, files === true ? true : undefined, `files=${files}`);
    s.disconnect();
  }
}));

test("files are offered only where everything allows them", () => withTimers(async () => {
  const cases: [string, boolean | undefined, Record<string, unknown>, boolean, boolean][] = [
    ["not allowed at sign-in", false, { files: true }, true, false],
    ["an older Mac", true, {}, true, false],
    ["the login window", true, { mode: "login", files: true }, true, false],
    ["no reader here (a browser)", true, { files: true }, false, false],
    ["all of them", true, { files: true }, true, true],
  ];
  for (const [what, files, ready, reader, ok] of cases) {
    const { s, ws } = await started(files, ready, { reader });
    assert.equal(s.filesOk, ok, what);
    assert.equal(s.offerFiles(listing), ok, what);
    assert.equal(ws.frames(T.fileOffer).length, ok ? 1 : 0, what);
    s.disconnect();
  }
}));

test("the same files are offered once, and withdrawn when the clipboard has none", () => withTimers(async () => {
  const { s, ws } = await started(true, { files: true, clipboard: true });
  assert.equal(s.offerFiles(listing), true);
  assert.deepEqual(JSON.parse(new TextDecoder().decode(ws.frames(T.fileOffer)[0].payload)), listing);
  assert.equal(s.offerFiles(listing), false, "coming back to the window with the same files");
  assert.equal(s.offerFiles(null), true, "the files are no longer copied");
  assert.deepEqual(JSON.parse(new TextDecoder().decode(ws.frames(T.fileCancel)[0].payload)), { offer: "o1" });
  assert.equal(s.offerFiles(null), false, "nothing to withdraw");
  assert.equal(s.offerFiles(listing), true, "copied again");
  // Text copied after the files: the Mac drops the files, so they go again later.
  assert.equal(s.offerClipboard("some text"), true);
  assert.equal(s.offerFiles(listing), true);
  assert.equal(ws.frames(T.fileOffer).length, 3);
  s.disconnect();
}));

test("the Mac's reads are answered with the file's bytes, in its numbering", () => withTimers(async () => {
  const { s, ws, reads } = await started(true, { files: true });
  s.offerFiles(listing);
  ws.frame(T.fileRead, { offer: "o1", seq: 7, index: 0, offset: 1, count: 3 });
  await flush();
  assert.deepEqual(reads, [{ offer: "o1", index: 0, offset: 1, count: 3 }]);
  const [answer] = ws.frames(T.fileData);
  assert.deepEqual([...answer.payload], [0, 0, 0, 7, 0, ...new TextEncoder().encode("ell")]);
  // The file got shorter after it was copied: an error, not fewer bytes.
  ws.frame(T.fileRead, { offer: "o1", seq: 9, index: 0, offset: 3, count: 5 });
  await flush();
  assert.deepEqual([...ws.frames(T.fileData)[1].payload], [0, 0, 0, 9, 1]);
  // A read for anything but the current offer gets nothing read.
  ws.frame(T.fileRead, { offer: "old", seq: 8, index: 0, offset: 0, count: 1 });
  await flush();
  assert.equal(reads.length, 2);
  s.disconnect();
}));

test("a file that cannot be read is reported, not sent short", () => withTimers(async () => {
  const { s, ws } = await started(true, { files: true }, { fail: true });
  s.offerFiles(listing);
  ws.frame(T.fileRead, { offer: "o1", seq: 2, index: 0, offset: 0, count: 5 });
  await flush();
  assert.deepEqual([...ws.frames(T.fileData)[0].payload], [0, 0, 0, 2, 1]);
  s.disconnect();
}));

test("progress shows, and the person can cancel it", () => withTimers(async () => {
  const { s, ws } = await started(true, { files: true });
  s.offerFiles(listing);
  ws.frame(T.fileState, { offer: "o1", state: "receiving", done: 2, total: 5 });
  assert.deepEqual(s.fileTransfer, { offer: "o1", state: "receiving", done: 2, total: 5, reason: undefined });
  s.cancelFiles();
  assert.deepEqual(JSON.parse(new TextDecoder().decode(ws.frames(T.fileCancel)[0].payload)), { offer: "o1" });
  ws.frame(T.fileState, { offer: "o1", state: "done", done: 5, total: 5 });
  s.cancelFiles();
  assert.equal(ws.frames(T.fileCancel).length, 1, "nothing to cancel once done");
  s.disconnect();
}));
