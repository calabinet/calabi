import type { RdpStats } from "../api/ssh";

export type RdpRates = {
  fps: number;
  mbps: number | null;
};

export function computeRdpRates(previous: RdpStats | null, current: RdpStats): RdpRates | null {
  if (!previous) return null;
  const elapsedMs = current.sample_ms - previous.sample_ms;
  const frameDelta = current.frames - previous.frames;
  if (elapsedMs <= 0 || frameDelta < 0) return null;
  const fps = (frameDelta * 1000) / elapsedMs;
  let mbps: number | null = null;
  if (previous.has_helper_stats && current.has_helper_stats) {
    const byteDelta = current.received_bytes - previous.received_bytes;
    if (byteDelta >= 0) {
      mbps = (byteDelta * 0.008) / elapsedMs;
    }
  }
  return { fps, mbps };
}

export function formatRdpBitrate(mbps: number | null): string {
  if (mbps === null || !Number.isFinite(mbps) || mbps < 0) return "—";
  if (mbps < 1) {
    return `${Math.round(mbps * 1000)} Kbps`;
  }
  return `${mbps.toFixed(2)} Mbps`;
}

export function formatRdpDuration(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) return "—";
  const totalSeconds = Math.floor(ms / 1000);
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const seconds = totalSeconds % 60;
  const pad = (n: number) => String(n).padStart(2, "0");
  return hours > 0 ? `${hours}:${pad(minutes)}:${pad(seconds)}` : `${pad(minutes)}:${pad(seconds)}`;
}

export function rdpGraphicsModeKey(mode: number): string {
  switch (mode) {
    case 1: return "remoteWorkspace.infoGraphicsGfx";
    case 2: return "remoteWorkspace.infoGraphicsAvc420";
    case 3: return "remoteWorkspace.infoGraphicsAvc444";
    case 4: return "remoteWorkspace.infoGraphicsFallback";
    default: return "remoteWorkspace.infoGraphicsClassic";
  }
}
