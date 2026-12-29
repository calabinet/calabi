// What the hub offers for an office (RDP) session besides its display: the system shortcuts and a log
// of what the connection did. The session component registers them, as a native session does in
// macRemote/registry.ts.
import type { RdpStats } from "../api/ssh.ts";
import type { WindowsSystemAction } from "./macRemote/protocol.ts";
import { computeRdpRates, formatRdpBitrate, formatRdpDuration } from "./rdpStats.ts";

export interface RdpControls {
  sendSystemAction: (action: WindowsSystemAction) => void;
  macAsCtrl: boolean;
  setMacAsCtrl: (on: boolean) => void;
  getLogs: () => string[];
  clearLogs: () => void;
  logSummary: () => string;
}

const controls = new Map<string, () => RdpControls>();
const listeners = new Set<() => void>();
const notify = () => listeners.forEach(fn => fn());
export function registerRdpControls(id: string, source: () => RdpControls): () => void {
  controls.set(id, source);
  notify();
  return () => { if (controls.get(id) === source) controls.delete(id); notify(); };
}
export const rdpControlsOf = (id: string): RdpControls | null => controls.get(id)?.() ?? null;
export function subscribeRdpControls(fn: () => void): () => void {
  listeners.add(fn);
  return () => { listeners.delete(fn); };
}

/** RDP has no message for these: they are the keys a person would press, as PC set-1 scan codes (0x100: extended). */
export const SYSTEM_KEYS: Record<WindowsSystemAction, readonly number[]> = {
  sas: [0x1d, 0x38, 0x153],          // Ctrl+Alt+Del
  win_key: [0x15b],
  task_manager: [0x1d, 0x2a, 0x01],  // Ctrl+Shift+Esc
  lock: [0x15b, 0x26],               // Win+L
};

/** Pressed in order, let go in reverse. */
export function chord(keys: readonly number[]): { code: number; down: boolean }[] {
  return [...keys.map(code => ({ code, down: true })), ...[...keys].reverse().map(code => ({ code, down: false }))];
}

const LIMIT = 150;
const RATE_EVERY_MS = 10_000;
const graphics = (mode: number) => ["classic", "gfx", "avc420", "avc444", "fallback"][mode] ?? String(mode);

/** What the connection did, in order. It never holds keys, text, or anything on the screen. */
export class RdpLog {
  private lines: string[] = [];
  private last: RdpStats | null = null;
  private rated: RdpStats | null = null;
  private inputFailing = false;

  add(message: string, at = new Date()) {
    const pad = (n: number, width = 2) => String(n).padStart(width, "0");
    this.lines.push(`[${pad(at.getHours())}:${pad(at.getMinutes())}:${pad(at.getSeconds())}.${pad(at.getMilliseconds(), 3)}] ${message}`);
    if (this.lines.length > LIMIT) this.lines.splice(0, this.lines.length - LIMIT);
  }

  /** Notes what changed since the last sample, and the rates every so often while the session is in front. */
  sample(next: RdpStats, active: boolean) {
    const last = this.last;
    const has = next.has_helper_stats;
    // The helper counts from its latest connection, so a smaller count is a new one.
    const reconnected = !!last?.has_helper_stats && has && next.connected_ms < last.connected_ms;
    if (has && !last?.has_helper_stats) this.add(`connected renderer=${next.native_rdp ? "native" : "canvas"}`);
    if (reconnected) this.add(`reconnected after=${formatRdpDuration(last!.connected_ms)}`);
    if (next.width && next.height && (next.width !== last?.width || next.height !== last?.height)) this.add(`desktop size=${next.width}x${next.height}`);
    if (has && (!last?.has_helper_stats || next.graphics_mode !== last.graphics_mode)) this.add(`graphics mode=${graphics(next.graphics_mode)}`);
    this.last = next;
    if (!active || reconnected || !this.rated || this.rated.has_helper_stats !== has) this.rated = next;
    else if (next.sample_ms - this.rated.sample_ms >= RATE_EVERY_MS) {
      const rates = computeRdpRates(this.rated, next);
      if (rates) this.add(`rate fps=${rates.fps.toFixed(1)} recv=${formatRdpBitrate(rates.mbps)} frames=${next.frames}`);
      this.rated = next;
    }
  }

  /** One line when input stops getting through and one when it does again, not one per key. */
  input(error?: unknown) {
    if (!!error === this.inputFailing) return;
    this.inputFailing = !!error;
    this.add(error ? `input failed error=${String(error)}` : "input restored");
  }

  all() { return this.lines.slice(); }
  clear() { this.lines = []; }

  summary() {
    const s = this.last;
    const screen = typeof window === "undefined" ? "" :
      ` win=${window.innerWidth}x${window.innerHeight} dpr=${(window.devicePixelRatio || 1).toFixed(2)} scr=${window.screen.width}x${window.screen.height}`;
    if (!s) return `proto=rdp${screen}`;
    return `proto=rdp graphics=${s.has_helper_stats ? graphics(s.graphics_mode) : "-"} renderer=${s.native_rdp ? "native" : "canvas"} desktop=${s.width}x${s.height}${screen} frames=${s.frames} up=${formatRdpDuration(s.connected_ms)}`;
  }
}
