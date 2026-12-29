// Lets the remote workspace's connection info ask a Mac / Windows native session (which lives in its own component)
// for its numbers.
import type { WindowsSystemAction } from "./protocol.ts";

export interface MacStats { width: number; height: number; frames: number; bytes: number; codec?: string; connectedMs: number; at: number; capFps?: number }

const sources = new Map<string, () => MacStats>();

export function registerMacStats(id: string, source: () => MacStats): () => void {
  sources.set(id, source);
  return () => { if (sources.get(id) === source) sources.delete(id); };
}
export const macStatsOf = (id: string): MacStats | null => sources.get(id)?.() ?? null;

/** The connection info's frame rate: what arrives, then the limit the two ends agreed on. */
export function formatFrameRate(actual: number | null, cap?: number): string {
  if (actual === null) return "—";
  return cap ? `${actual.toFixed(1)}@${cap} fps` : `${actual.toFixed(1)} fps`;
}

/** What the hub offers for a Mac session: the controls that used to sit in the session's own top bar. */
export interface MacControls {
  targetOS?: "darwin" | "windows";
  ctrlAsCmd: boolean;
  displays: number[];   // more than one: show the picker
  display: number;
  resolution: [number, number] | null; // null: follows the window, as for a remote Windows desktop
  setResolution: (size: [number, number] | null) => void;
  scale: number | null;                // percent; null: follows the window
  setScale: (scale: number | null) => void;
  hostSizes?: [number, number][];      // set: the other computer's own screen is changed, to one of these
  hostScales?: number[];
  fps: number;                         // 30 | 60 | 120
  setFps: (fps: number) => void;
  stream?: { width: number; height: number; fps: number } | null; // the picture actually arriving
  canDecode?: (width: number, height: number, fps: number) => boolean; // this computer, active codec
  videoProtocol: number;               // 1 | 2
  videoPreference: "auto" | "hevc" | "h264" | "av1";
  activeCodec: string;                 // "hevc" | "h264" | "av1"
  codecFallback?: { failedCodec: string; reason: string } | null;
  setVideoPreference: (pref: "auto" | "hevc" | "h264" | "av1") => { ok: true } | { ok: false; reason: "v1" | "both" | "controller" | "host" };
  getLogs: () => string[];
  clearLogs: () => void;
  logSummary: () => string;
  mode: { w: number; h: number } | null; // the "looks like" size the Mac is at now
  setCtrlAsCmd: (on: boolean) => void;
  selectDisplay: (id: number) => void;
  sendSystemAction?: (action: WindowsSystemAction) => void;
  beforeClose?: () => Promise<{ confirmed: boolean; lockWarning: boolean; timedOut: boolean }>;
}
export function canSelectDisplay(controls: Pick<MacControls, "targetOS" | "mode" | "displays"> | null) {
  return !!controls && controls.displays.length > 1 && (controls.targetOS === "windows" || !!controls.mode);
}

export async function drainWindowsSessions(sessions: { id: string; protocol: string }[]) {
  const results = await Promise.all(sessions.filter(s => s.protocol === "win_native").map(async s => {
    const close = macControlsOf(s.id)?.beforeClose;
    // Unmounted sessions have not connected yet, so they cannot hold an active privacy shield.
    if (!close) return false;
    try { return (await close()).lockWarning; } catch { return true; }
  }));
  return results.some(Boolean);
}

const controls = new Map<string, () => MacControls>();
const listeners = new Set<() => void>();
export function registerMacControls(id: string, source: () => MacControls): () => void {
  controls.set(id, source);
  listeners.forEach(fn => fn());
  return () => { if (controls.get(id) === source) controls.delete(id); listeners.forEach(fn => fn()); };
}
export const macControlsOf = (id: string): MacControls | null => controls.get(id)?.() ?? null;
export const notifyMacControls = () => listeners.forEach(fn => fn());
export function subscribeMacControls(fn: () => void): () => void {
  listeners.add(fn);
  return () => { listeners.delete(fn); };
}

/** Frame rate and receive rate (Mbps) between two samples. */
export function macRates(previous: MacStats | null, current: MacStats): { fps: number; mbps: number } | null {
  if (!previous) return null;
  const ms = current.at - previous.at;
  if (ms <= 0 || current.frames < previous.frames || current.bytes < previous.bytes) return null;
  return { fps: ((current.frames - previous.frames) * 1000) / ms, mbps: ((current.bytes - previous.bytes) * 0.008) / ms };
}
