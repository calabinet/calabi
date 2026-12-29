import assert from "node:assert/strict";
import { test } from "node:test";
import { chord, RdpLog, registerRdpControls, rdpControlsOf, SYSTEM_KEYS, type RdpControls } from "./rdpControls.ts";
import type { RdpStats } from "../api/ssh.ts";

const stats = (over: Partial<RdpStats>): RdpStats => ({ width: 1920, height: 1080, frames: 0, received_bytes: 0,
  connected_ms: 0, sample_ms: 0, graphics_mode: 3, codecs_seen: 0, has_helper_stats: true, native_rdp: true, ...over });
const text = (log: RdpLog) => log.all().map(line => line.replace(/^\[\d\d:\d\d:\d\d\.\d{3}\] /, ""));

test("system shortcuts press in order and let every key go", () => {
  assert.deepEqual(chord(SYSTEM_KEYS.sas).map(s => [s.code, s.down]),
    [[0x1d, true], [0x38, true], [0x153, true], [0x153, false], [0x38, false], [0x1d, false]]);
  for (const keys of Object.values(SYSTEM_KEYS)) {
    const held = new Set<number>();
    for (const { code, down } of chord(keys)) down ? held.add(code) : assert.ok(held.delete(code));
    assert.equal(held.size, 0);
  }
});

test("the log notes changes once, reconnects, and rates only in front", () => {
  const log = new RdpLog();
  log.sample(stats({ width: 0, height: 0, has_helper_stats: false }), true);
  assert.deepEqual(text(log), []);
  log.sample(stats({ connected_ms: 1000, sample_ms: 2000 }), true);
  log.sample(stats({ connected_ms: 3000, sample_ms: 4000 }), true);
  assert.deepEqual(text(log), ["connected renderer=native", "desktop size=1920x1080", "graphics mode=avc444"]);
  log.clear();
  log.sample(stats({ connected_ms: 11_000, sample_ms: 12_000, frames: 100, received_bytes: 1_000_000 }), true);
  assert.deepEqual(text(log), ["rate fps=10.0 recv=800 Kbps frames=100"]);
  log.clear();
  log.sample(stats({ connected_ms: 20_000, sample_ms: 21_000 }), false);
  assert.deepEqual(text(log), []);
  log.sample(stats({ connected_ms: 500, sample_ms: 40_000, width: 2560, height: 1440, graphics_mode: 1 }), true);
  assert.deepEqual(text(log), ["reconnected after=00:20", "desktop size=2560x1440", "graphics mode=gfx"]);
  assert.match(log.summary(), /^proto=rdp graphics=gfx renderer=native desktop=2560x1440/);
});

test("failing input is one line, not one per key, and the log is bounded", () => {
  const log = new RdpLog();
  log.input(); log.input("full"); log.input("full"); log.input(); log.input();
  assert.deepEqual(text(log), ["input failed error=full", "input restored"]);
  for (let i = 0; i < 400; i++) log.add(`n=${i}`);
  assert.equal(log.all().length, 150);
  assert.equal(text(log).at(-1), "n=399");
});

test("an old session's cleanup leaves the newer registration alone", () => {
  const first = {} as RdpControls, second = {} as RdpControls;
  const drop = registerRdpControls("a", () => first);
  const dropSecond = registerRdpControls("a", () => second);
  drop();
  assert.equal(rdpControlsOf("a"), second);
  dropSecond();
  assert.equal(rdpControlsOf("a"), null);
});
