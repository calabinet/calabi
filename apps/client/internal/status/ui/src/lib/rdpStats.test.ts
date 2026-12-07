import assert from "node:assert/strict";
import { test } from "node:test";
import { computeRdpRates, formatRdpBitrate, formatRdpDuration, rdpGraphicsModeKey } from "./rdpStats.ts";
import type { RdpStats } from "../api/ssh.ts";

function sample(sample_ms: number, frames: number, received_bytes: number, has_helper_stats = true): RdpStats {
  return {
    width: 1920,
    height: 1080,
    frames,
    received_bytes,
    connected_ms: sample_ms,
    sample_ms,
    graphics_mode: 3,
    codecs_seen: 1 << 15,
    has_helper_stats,
    native_rdp: true,
  };
}

test("computeRdpRates computes fps and mbps between valid samples", () => {
  const prev = sample(1000, 10, 100_000);
  const curr = sample(2000, 40, 600_000);
  const rates = computeRdpRates(prev, curr);
  assert.deepEqual(rates, { fps: 30, mbps: 4 });
  assert.deepEqual(computeRdpRates(curr, sample(3000, 40, 600_000)), { fps: 0, mbps: 0 });
});

test("computeRdpRates handles missing helper stats and invalid intervals", () => {
  const prev = sample(1000, 10, 0, false);
  const curr = sample(2000, 25, 0, false);
  assert.deepEqual(computeRdpRates(prev, curr), { fps: 15, mbps: null });
  assert.equal(computeRdpRates(null, curr), null);
  assert.equal(computeRdpRates(curr, sample(2000, 30, 0, false)), null);
  assert.equal(computeRdpRates(curr, sample(3000, 20, 0, false)), null);
  // Byte counter reset (e.g. reconnect) keeps fps while omitting invalid bitrate.
  assert.deepEqual(computeRdpRates(sample(1000, 10, 500_000), sample(2000, 20, 10_000)), { fps: 10, mbps: null });
});

test("formatRdpBitrate and formatRdpDuration format edge cases cleanly", () => {
  assert.equal(formatRdpBitrate(null), "—");
  assert.equal(formatRdpBitrate(0), "0 Kbps");
  assert.equal(formatRdpBitrate(0.456), "456 Kbps");
  assert.equal(formatRdpBitrate(3.456), "3.46 Mbps");
  assert.equal(formatRdpDuration(0), "00:00");
  assert.equal(formatRdpDuration(65_000), "01:05");
  assert.equal(formatRdpDuration(3_665_000), "1:01:05");
});

test("rdpGraphicsModeKey maps known graphics modes", () => {
  assert.equal(rdpGraphicsModeKey(0), "remoteWorkspace.infoGraphicsClassic");
  assert.equal(rdpGraphicsModeKey(1), "remoteWorkspace.infoGraphicsGfx");
  assert.equal(rdpGraphicsModeKey(2), "remoteWorkspace.infoGraphicsAvc420");
  assert.equal(rdpGraphicsModeKey(3), "remoteWorkspace.infoGraphicsAvc444");
  assert.equal(rdpGraphicsModeKey(4), "remoteWorkspace.infoGraphicsFallback");
  assert.equal(rdpGraphicsModeKey(99), "remoteWorkspace.infoGraphicsClassic");
});
