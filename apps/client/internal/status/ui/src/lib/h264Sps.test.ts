import test from "node:test";
import assert from "node:assert/strict";
import { lowDelaySps } from "./remote/video/h264Sps.ts";

const bits = (s: string) => {
  const b = s.replace(/\s/g, "");
  return Uint8Array.from({ length: Math.ceil(b.length / 8) }, (_, i) => parseInt(b.slice(i * 8, i * 8 + 8).padEnd(8, "0"), 2));
};
const ue = (v: number) => "0".repeat((v + 1).toString(2).length - 1) + (v + 1).toString(2);
const u8 = (v: number) => v.toString(2).padStart(8, "0");

// Main profile, level 5.2, 3840x2160, one reference frame.
const head = u8(0x67) + u8(77) + u8(0) + u8(52) + ue(0) + ue(0) + ue(2) + ue(1) + "0" + ue(239) + ue(134) + "1" + "1" + "0";
const restriction = (reorder: number, buffering: number) => "1" + "1" + ue(2) + ue(1) + ue(16) + ue(16) + ue(reorder) + ue(buffering);

test("an SPS without a VUI gets one that forbids reordering", () => {
  assert.deepEqual(lowDelaySps(bits(head + "0" + "1")), bits(head + "1" + "00000000" + restriction(0, 1) + "1"));
});

test("a VUI without the restriction gets it, keeping the other parts", () => {
  const vui = "1" + "0" + "0" + "1" + "101" + "0" + "1" + u8(1) + u8(1) + u8(1) + "0" + "0" + "0" + "0" + "0";
  assert.deepEqual(lowDelaySps(bits(head + vui + "0" + "1")), bits(head + vui + restriction(0, 1) + "1"));
});

test("a restriction that lets the decoder hold pictures is tightened", () => {
  const vui = "1" + "00000000";
  assert.deepEqual(lowDelaySps(bits(head + vui + restriction(0, 5) + "1")), bits(head + vui + restriction(0, 1) + "1"));
});

test("declared reordering, an already tight SPS and a cut one are left alone", () => {
  const vui = "1" + "00000000";
  for (const sps of [bits(head + vui + restriction(2, 4) + "1"), bits(head + vui + restriction(0, 1) + "1"), bits(head).slice(0, 5)]) {
    assert.equal(lowDelaySps(sps), sps);
  }
});
