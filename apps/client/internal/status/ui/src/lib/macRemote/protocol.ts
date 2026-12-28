// The wire format between this page and the local daemon's /v1/mac-remote/connect WebSocket.
// One WebSocket
// binary message is one frame: [type u8][length u32 BE][payload].

export const T = {
  // page -> host (Mac / Windows)
  config: 1, selectDisplay: 2, displayMode: 10, virtualDisplay: 11, keyframe: 3, input: 5, unlock: 6, ping: 7, bye: 8, clipboard: 12, fileOffer: 14, fileData: 15, fileCancel: 16, macFileRead: 17,
  systemAction: 19,
  videoCapabilities: 20, videoReady: 21, videoFallback: 22, videoFeedback: 23, clipboardImage: 25,
  // Mac -> page
  displays: 102, video: 103, unlockResult: 104, error: 105, stats: 106, pong: 107, cursor: 108, audio: 109, macClipboard: 110, audioState: 111, fileRead: 112, fileState: 113, macFileOffer: 114, macFileData: 115,
  videoConfig: 116, videoV2: 117, macClipboardImage: 118, userState: 119,
  ready: 202, busy: 203, reject: 204, end: 205,
  // added by the daemon
  connecting: 240, connected: 241, failed: 242, picture: 243, loginNet: 244,
} as const;

export interface Frame { type: number; payload: Uint8Array }

export function encodeFrame(type: number, payload: Uint8Array = new Uint8Array(0)): Uint8Array {
  const out = new Uint8Array(5 + payload.length);
  out[0] = type;
  new DataView(out.buffer).setUint32(1, payload.length);
  out.set(payload, 5);
  return out;
}

export function decodeFrame(buf: ArrayBuffer | Uint8Array): Frame | null {
  const b = buf instanceof Uint8Array ? buf : new Uint8Array(buf);
  if (b.length < 5) return null;
  const len = new DataView(b.buffer, b.byteOffset, b.byteLength).getUint32(1);
  if (len !== b.length - 5) return null;
  return { type: b[0], payload: b.subarray(5) };
}

export const jsonOf = (f: Frame): any => {
  try { return JSON.parse(new TextDecoder().decode(f.payload)); } catch { return null; }
};

// ---- Input payloads (tools/mac-remote-agent/Logic/CaptureLogic.swift parseInput) ----

const norm = (v: number) => Math.round(Math.max(0, Math.min(1, v)) * 65535);

export function movePayload(display: number, x: number, y: number): Uint8Array {
  const p = new Uint8Array(9); const dv = new DataView(p.buffer);
  p[0] = 1; dv.setUint32(1, display); dv.setUint16(5, norm(x)); dv.setUint16(7, norm(y));
  return p;
}

/** button: 0 left, 1 right, 2 middle. */
export function buttonPayload(display: number, x: number, y: number, button: number, down: boolean, clicks: number): Uint8Array {
  const p = new Uint8Array(12); const dv = new DataView(p.buffer);
  p[0] = 2; dv.setUint32(1, display); dv.setUint16(5, norm(x)); dv.setUint16(7, norm(y));
  p[9] = button; p[10] = down ? 1 : 0; p[11] = Math.max(1, Math.min(255, clicks));
  return p;
}

/** A positive dy scrolls up (content moves down), like the Mac's own wheel events. */
export function scrollPayload(dx: number, dy: number, pixels: boolean): Uint8Array {
  const p = new Uint8Array(10); const dv = new DataView(p.buffer);
  const clamp = (n: number) => Math.max(-0x7fffffff, Math.min(0x7fffffff, Math.round(n)));
  p[0] = 3; dv.setInt32(1, clamp(dx)); dv.setInt32(5, clamp(dy)); p[9] = pixels ? 1 : 0;
  return p;
}

export function keyPayload(code: number, down: boolean, flags: number): Uint8Array {
  const p = new Uint8Array(12); const dv = new DataView(p.buffer);
  p[0] = 4; dv.setUint16(1, code); p[3] = down ? 1 : 0;
  dv.setUint32(4, Math.floor(flags / 0x100000000)); dv.setUint32(8, flags >>> 0);
  return p;
}

export function textPayload(text: string): Uint8Array {
  const body = new TextEncoder().encode(text);
  const p = new Uint8Array(1 + body.length); p[0] = 5; p.set(body, 1);
  return p;
}

/** Platform-neutral USB HID Usage Page 0x07 key event (Windows v2 host: [6][usage u16 BE][down u8][mods u32 BE]). */
export function keyHidPayload(usage: number, down: boolean, modifiers: number): Uint8Array {
  const p = new Uint8Array(8); const dv = new DataView(p.buffer);
  p[0] = 6;
  dv.setUint16(1, usage & 0xffff);
  p[3] = down ? 1 : 0;
  dv.setUint32(4, modifiers >>> 0);
  return p;
}

export type WindowsSystemAction = "sas" | "lock" | "win_key" | "task_manager";

export function systemActionPayload(action: WindowsSystemAction): Uint8Array {
  return new TextEncoder().encode(JSON.stringify({ action }));
}

// ---- Failure codes the daemon and the Mac report -------------------------------------------------

/** Where in the page's own state machine each failure leads. */
export type FailureKind = "retry" | "fix" | "login" | "handover" | "wrongPassword";

export function failureKind(code: string): FailureKind {
  switch (code) {
    case "account_required": return "login";
    case "login_failed": return "wrongPassword";
    case "login_handover": case "login_in_progress": return "handover";
    case "refused": case "login_window_off": case "screen_sharing_off": case "permissions": case "not_own_device": case "other_user": case "codec_policy":
    case "privacy_unavailable": case "agent_unavailable": case "verify_unavailable": case "rate_limited": case "unsupported_version":
      return "fix";
    default: return "retry";
  }
}
