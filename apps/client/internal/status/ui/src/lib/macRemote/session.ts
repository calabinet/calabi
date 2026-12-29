import { displayWarnings, type PhysicalRequest, type windowsDisplayRequest } from "./displayFit.ts";
// The page side of one Mac remote control session: the WebSocket to the local daemon, the
// decoder, and the state the page shows. The React component only renders `state` and forwards
// user input.
import { T, buttonPayload, decodeFrame, encodeFrame, failureKind, jsonOf, keyPayload, movePayload, systemActionPayload, type Frame, type WindowsSystemAction } from "./protocol.ts";
import { parseCursor, type MacCursor } from "./cursor.ts";
import { CLIPBOARD_LIMIT, toMacText } from "./clipboard.ts";
import { CanvasVideoRenderer } from "../remote/video/renderer.ts";
import { RemoteVideoDecoder } from "../remote/video/decoder.ts";
import { buildVideoCapabilities, supportedVideoProtocols, type IsConfigSupportedFn } from "../remote/video/probe.ts";
import { parseVideoConfigJson, VIDEO_PROTOCOL_V1, VIDEO_PROTOCOL_V2, type DecoderCapability, type VideoCodecName, type VideoFeedback, type VideoPreference } from "../remote/video/protocol.ts";

export const CLIPBOARD_IMAGE_LIMIT = 8 << 20;

function isValidPng(bytes: Uint8Array): boolean {
  return bytes.length >= 24 &&
    bytes[0] === 0x89 && bytes[1] === 0x50 && bytes[2] === 0x4e && bytes[3] === 0x47 &&
    bytes[4] === 0x0d && bytes[5] === 0x0a && bytes[6] === 0x1a && bytes[7] === 0x0a;
}

function pngHashKey(bytes: Uint8Array): string {
  let h = 2166136261 >>> 0;
  for (let i = 0; i < bytes.length; i++) {
    h ^= bytes[i];
    h = Math.imul(h, 16777619) >>> 0;
  }
  return `${bytes.length}:${h.toString(16)}`;
}

export interface MacDisplay { id: number; x: number; y: number; w: number; h: number; scale: number; main: boolean; modes?: { w: number; h: number }[]; mode?: { w: number; h: number }; panel?: { w: number; h: number };
  /** A Windows computer without a virtual screen: what this physical one can be set to. */
  sizes?: [number, number][]; scales?: number[] }
export interface Credentials {
  account: string; password: string; auto: boolean;
  /** Play the remote host's sound here. */ audio?: boolean;
  /** Copying files is allowed. */ files?: boolean;
  /** Request physical screen privacy shield on Windows hosts. */ privacy?: boolean;
}

/** Files copied here and offered to the Mac: names and sizes only. */
export interface FileListing { offer: string; files: { name: string; size: number }[] }
/** How the Mac is receiving an offer. */
export interface FileTransfer { offer: string; state: "receiving" | "done" | "failed" | "cancelled"; done: number; total: number; reason?: string }

/** The pieces of files copied on the Mac that Explorer here waits for. */
export interface PasteReply { reads: { index: number; offset: number; count: number }[]; live: boolean }

/** What the page says about the Mac's sound, when it says anything. */
export type AudioNotice = "notMuted" | "unsupported" | "failed" | "oldMac" | "noDecoder";

export type View =
  | { k: "connecting" }
  | { k: "form"; message?: "wrong_password" | "login_not_done" }
  | { k: "login"; phase: "waking" | "typing" | "manual" }
  | { k: "handover" }
  | { k: "session" }
  | { k: "failed"; code: string; reason?: string; afterLogin?: boolean }
  | { k: "ended"; reason?: string };

/**
 * What a view says about the password that was submitted; null while it is still being checked.
 * A Mac at its login window has checked it once that window can be seen ("waking" is before that).
 */
export function signInStep(view: View): "accepted" | "refused" | "failed" | null {
  switch (view.k) {
    case "session": case "handover": return "accepted";
    case "login": return view.phase === "waking" ? null : "accepted";
    case "form": return view.message ? "refused" : null;
    case "failed": case "ended": return "failed";
    default: return null;
  }
}

export interface Host {
  /** Called whenever the view or the display list changes. */
  onState(): void;
  onPrivacyWarning?(): void;
  /** The canvas the pictures are drawn on. */
  canvas(): HTMLCanvasElement | null;
  token(): Promise<string>;
  /** Text copied on the Mac, for this computer's clipboard (LF line breaks). */
  onClipboard?(text: string): void;
  /** PNG image copied on the Mac (e.g. screenshot), for this computer's clipboard. */
  onClipboardImage?(png: Uint8Array): void;
  /** Reads part of an offered file of this computer; absent where files cannot be offered. */
  files?: { read(offer: string, index: number, offset: number, count: number): Promise<Uint8Array> };
  /**
   * Files copied on the Mac, for Explorer here: the desktop client's file agent keeps the
   * list and says which pieces Explorer waits for; absent where they cannot be pasted.
   */
  paste?: {
    offer(offer: string, files: { name: string; size: number }[]): Promise<boolean>;
    clear(offer: string): Promise<void>;
    wants(offer: string): Promise<PasteReply>;
    data(offer: string, index: number, offset: number, status: number, bytes: Uint8Array): Promise<PasteReply>;
  };
  /** Plays the Mac's sound; absent where it cannot be played. */
  audio?: { configure(config: string, sampleRate: number, channels: number): void; push(frame: Uint8Array): void; stop(): void };
  /** Optional Phase 1 video preference / policy / test hooks. */
  videoPreference?: VideoPreference;
  allowedCodecs?: readonly VideoCodecName[];
  videoProbeCheck?: IsConfigSupportedFn;
  firstFrameTimeoutMs?: number;
  /** Target host OS ("darwin" default, or "windows" for native Windows remote). */
  targetOS?: "darwin" | "windows";
  /** The size this screen calls for, sent ahead with the connection to a Windows computer. */
  displaySize?(): ReturnType<typeof windowsDisplayRequest> | null;
  url: string;
  peer: string;
  name: string;
}

const HANDOVER_GIVE_UP_MS = 120_000;
// Only these fixed codes from the Mac unlock result may appear in copied logs.
const MAC_UNLOCK_STEPS = new Set([
  "locked", "not_locked", "ax_trusted", "ax_denied", "loginwindow_missing", "ax_unreadable",
  "field_found", "field_missing", "search_limit", "focus_set", "focus_set_failed", "clicked",
  "click_unavailable", "focus_confirmed", "focus_timeout", "focus_unavailable", "focus_mismatch",
  "focus_lost", "input_timeout", "submitted", "lid_closed",
]);
const LID_REPORTS = 3;               // a second apart: an external screen may still be waking
const WAKE_GIVE_UP_MS = 25_000;      // the login window never lit: let the person look
// A real Mac can take longer than 4.5 s to light its login window; reconnecting then starts over.
const DARK_RECONNECT_MS = 10_000;    // Screen Sharing cold-start can stick on a black first stream
const DARK_RECONNECT_GAP_MS = 800;   // let the broken VNC session close before reconnecting to the warm screensharingd
const DARK_MAX_RETRIES = 3;
const LOGIN_RECEIVE_CHECKS = 30;     // seconds a picture that is still arriving is waited for beyond that
const LOGIN_NET_STALL_MS = 5_000;    // nothing arrived for this long: the line is stuck, not slow
const LOGIN_NET_LINES = 40;          // at most this many lines about it in the log per connection
const KEPT_PASSWORD_MS = 20_000;     // how long the password waits for a lock screen after the session is up
const AUTO_TYPE_DELAY_MS = 2_500;    // after the login window lit, before the password is typed
// A lost controller can take 10–12s to expire, then display restoration and locking run.
const MAC_BUSY_RETRIES = 25; // 30s at 1.2s intervals; never evict a live session.
const AUTO_LOGIN_GIVE_UP_MS = 10_000; // after the final attempt, let the person work manually
const WAKE_NUDGE_INTERVAL_MS = 1_500; // nudge a sleeping login window until a lit frame arrives
const WAKE_NUDGES = 8;                // enough to reach past DARK_RECONNECT_MS
const RECONNECT_GIVE_UP_MS = 180_000; // a computer being updated or restarted comes back within this
const RECONNECT_GAP_MS = 3_000;
const STALLED_MS = 4_000; // the other computer sends something every 2 s; the daemon gives up at 10 s
const SIGN_IN_GIVE_UP_MS = 30_000;  // a Windows sign-in that never reaches the desktop is shown as it is
const UNLOCK_WAIT_MS = 15_000;      // how long a locked Mac may take to show its desktop before the window is shown anyway
const WIN_UNLOCK_WAIT_MS = 30_000;  // signing Windows in takes longer
const WIN_DESKTOP_WAIT_MS = 6_000;  // unlocked, but the desktop never says it is ready
const WIN_REVEAL_MS = 2_000;        // the lock screen is still fading when the desktop reports ready
const WIN_RESIZE_WAIT_MS = 15_000;  // a display change the computer never answers
const MAC_REVEAL_MS = 1_000;        // long enough for the workspace to ask for its display size
const LOGIN_RETURN_MS = 8_000;      // a login window right after the hand-over is still the Mac settling

function validMS(n: unknown): n is number {
  return typeof n === "number" && Number.isSafeInteger(n) && n >= 0 && n <= 600_000;
}

function timingFields(ms: Record<string, unknown>, fields: Record<string, string>) {
  return Object.entries(fields).filter(([k]) => validMS(ms[k]))
    .map(([k, name]) => `${name}=${ms[k]}ms`).join(" ");
}

const preflightResults = new Map<string, string>([
  ["ok", "ok"], ["unsupported-os", "os-check-failed"], ["no-console-user", "no-console-user"],
  ["lock-timeout", "lock-setting-timeout"], ["screen-lock", "lock-setting-failed"],
  ["missing", "missing-permission"], ["permissions", "permission-check-failed"], ["connect-timeout", "agent-connect-timeout"],
  ["launch-failed", "agent-launch-failed"], ["listen-failed", "listen-failed"],
  ["no-answer", "agent-no-answer"], ["invalid-answer", "agent-invalid-answer"],
]);

export class MacSession {
  view: View = { k: "form" };
  displays: MacDisplay[] = [];
  /** The Mac pointer's shape, drawn by the page; null until the Mac sends one (an older Mac draws it into the picture). */
  cursor: MacCursor | null = null;
  /** The Mac can make up a display of any size (it can still refuse); false means only its real display modes are available. */
  virtualOk = false;
  /** The Mac takes clipboard text (an older Mac ends the session on a frame it does not know). */
  clipboardOk = false;
  /** The Mac takes clipboard PNG images (screenshots). */
  clipboardImageOk = false;
  /** Copying files was allowed at sign-in. */
  private filesWanted = false;
  /** The Mac takes files in this session: allowed, the Mac knows how, and this computer can offer them. */
  filesOk = false;
  /** The offer last sent to the Mac, so the same files are not offered twice. */
  private lastOffer: string | null = null;
  /** How the Mac is receiving the last offer, for the progress notice. */
  fileTransfer: FileTransfer | null = null;
  /** Files copied on the Mac can be pasted here in this session. */
  pasteOk = false;
  /** Why the files last copied on the Mac cannot be pasted here; `n` counts refusals. */
  macRefusal: { reason: string; n: number } | null = null;
  /** The Mac's offer the file agent keeps, and the reads asked of the Mac for it, by request number. */
  private macOffer: string | null = null;
  private pasteSeq = 0;
  private pasteReads = new Map<number, { offer: string; index: number; offset: number }>();
  /** Asked for the Mac's sound in this session (the sign-in dialog's option). */
  private audioWanted = false;
  /** Something to tell the person about the sound, or null. */
  audioNotice: AudioNotice | null = null;
  /** True when consecutive end-to-end ping/pong samples indicate sustained high latency or stalls. */
  networkSlow = false;
  /** Nothing has come from the other computer for a while: the picture stands still. */
  networkStalled = false;
  private lastFrameAt = 0;
  private pingSentAt = 0;
  private slowStreak = 0;
  private goodStreak = 0;
  /** The clipboard text last sent to or received from the Mac (LF line breaks), so it does not bounce back. */
  private lastClip: string | null = null;
  /** Hash key of the PNG image last sent to or received from the Mac, so it does not bounce back. */
  private lastClipImageKey: string | null = null;
  private lastVideoFeedback: VideoFeedback | null = null;
  /** Most recent runtime codec fallback notice for the hub UI; cleared on explicit preference change or matching ready. */
  videoFallbackNotice: { failedCodec: string; reason: string } | null = null;
  display = 0;
  unlockNotice: { ok: boolean; reason?: string } | null = null;
  private lidReports = 0;
  /** The Mac's lid is shut and no other screen is lit: no picture, and macOS takes no password. */
  get lidClosed() { return this.lidReports >= LID_REPORTS; }
  private gen = 0;
  private ws: WebSocket | null = null;
  private videoDecoder: RemoteVideoDecoder;
  videoProtocol = VIDEO_PROTOCOL_V1;
  videoPreference: VideoPreference = "auto";
  hostVideoCodecs: VideoCodecName[] | null = null;
  controllerVideoCodecs: VideoCodecName[] | null = null;
  private controllerDecoders: DecoderCapability[] | null = null;
  /** Size and rate of the picture the host last configured. */
  streamMode: { width: number; height: number; fps: number } | null = null;
  hostOS: "darwin" | "windows" = "darwin";
  /** Active Windows desktop reported via TypeStats ("default" | "winlogon" | "screensaver" | ""). */
  desktop = "";
  /** Active Windows privacy shield state ("overlay" | "none" | "failed" | ""). */
  privacyState = "";
  // Why parts of the desktop show on the other computer's screens despite privacy; "" if none do.
  privacyExposed = "";
  /** True when the Windows host reported that post-privacy lock was not confirmed. */
  private lockWarning = false;
  get privacyLockWarning() { return this.lockWarning; }
  private set privacyLockWarning(value: boolean) {
    const notify = value && !this.lockWarning;
    this.lockWarning = value;
    if (notify) this.host.onPrivacyWarning?.();
  }
  /** True while gracefully shutting down a Windows privacy session waiting for host TypeEnd lock confirmation. */
  closing = false;
  /** Non-null on Windows while waiting for the switched display's first keyframe to render. */
  switchingDisplay: number | null = null;
  /** Latest non-fatal host error to surface in UI (SAS/lock/capture/display switch). */
  errorNotice: { code: string; detail?: string; seq: number } | null = null;
  private errorSeq = 0;
  private displayRequest = 0;
  private waitingForPicture = false;
  private capabilityRequest = 0;
  private closeResolver: ((res: { confirmed: boolean; lockWarning: boolean; timedOut: boolean }) => void) | null = null;
  private closeTimer: ReturnType<typeof setTimeout> | null = null;
  private privacyWanted = true;
  private diagLogs: string[] = [];
  private creds: Credentials | null = null;
  private handedOver = false;
  /** This sign-in went through the Mac's login window, so what is left is loading the desktop. */
  afterLogin = false;
  /**
   * The password from the login form, kept in memory only until the desktop session shows up locked
   * (the login hand-over leaves the new session locked on a Mac that locks at once when the display
   * sleeps) and it has been typed into the lock screen once. Then it is gone.
   */
  private keptPassword = "";
  private unlockUntil = 0;
  private busyRetries = 0;
  private darkRetries = 0;
  locked = false;
  userReady = true;
  clipboardEpoch = 0;

  private invalidateClipboard() {
    this.clipboardEpoch++;
    this.lastClip = null;
    this.lastClipImageKey = null;
    this.lastOffer = null;
    this.fileTransfer = null;
    this.dropMacOffer();
  }
  /** The Mac has reported its state at least once in this connection (before that `locked` is a guess). */
  private statsSeen = false;
  /** Signed in with the account and password given to the dialog: the typing into the Mac's own screens stays out of sight. */
  private autoLogin = false;
  private waited = false;
  private desktopWait = false;
  private revealDelay = 0;
  private revealSeq = 0;
  private virtualAsked = 0; // display changes the computer has not answered yet
  displayNotices: ReturnType<typeof displayWarnings> = [];
  private askedSize: { w: number; h: number } | null = null;
  private encodedSize: { w: number; h: number } | null = null;
  private revealed = false;
  /** false while the Mac says that its login is still going on; Macs that do not say count as done. */
  private loginDone = true;
  /** A picture of the desktop session has been shown to the decoder in this connection. */
  private desktopPicture = false;
  /** What the connection did, in order (frame types, open, close): shown on a failure to help find the cause. Never carries content. */
  trail: string[] = [];
  /** The automatic login's steps with seconds since the login window opened, shown when it falls back to the person. */
  loginSteps: string[] = [];
  private loginAt = 0;
  private loginStep(name: string) {
    const step = `${name}@${((Date.now() - this.loginAt) / 1000).toFixed(1)}`;
    this.logDiag(`login: ${step}`);
    if (this.loginSteps.length < 16) this.loginSteps.push(step);
  }
  // Only render known timings and result codes. The Mac reports durations, so the two
  // machines' clocks do not have to match.
  private logHandover(info: any) {
    if (this.hostOS !== "darwin") return;
    const ms = info?.handover_ms;
    if (!validMS(ms?.total)) return;
    const group = (label: string, fields: Record<string, string>) => {
      const parts = timingFields(ms, fields);
      if (parts) this.logDiag(`handover: ${label} ${parts}`);
    };
    group("Mac", { total: "total", login_reconnect: "login_reconnect", admission: "admission", preflight: "preflight" });
    const stages = { os: "os", screen_lock: "lock_setting", permissions: "permissions" };
    group("preflight", stages);
    if (Array.isArray(info.preflight_rounds)) {
      info.preflight_rounds.forEach((round: any, index: number) => {
        if (!validMS(round?.ms?.total)) return;
        const times = timingFields(round.ms, { total: "total", ...stages });
        const result = preflightResults.get(round.result) ?? "unknown";
        this.logDiag(`handover: preflight #${index + 1} ${times} result=${result}`);
      });
    }
    group("desktop", { guard: "guard_start", release: "display_release", wake_hold: "wake_hold_request",
      capture: "capture_start", displays: "display_list" });
    group("guard", { guard_ahead: "ready_ahead", guard_listen: "listen", guard_launch: "launch_cmd", guard_connect: "launch_to_connect", guard_verify: "verify", guard_signature: "signature",
      guard_hello: "hello", guard_arm: "arm_wait" });
    group("permission_check", { check_launch: "launch_cmd", check_connect: "launch_to_connect", check_verify: "verify", check_signature: "signature", check_answer: "answer" });
    group("capture", { capture_launch: "launch_cmd", capture_connect: "launch_to_connect", capture_verify: "verify", capture_signature: "signature" });
    const known = [["guard_known", "guard"], ["check_known", "permission_check"], ["capture_known", "capture"]]
      .filter(([key]) => validMS(ms[key])).map(([key, name]) => `${name}=${ms[key] > 0 ? "hit" : "miss"}`);
    if (known.length) this.logDiag(`handover: code-hash ${known.join(" ")}`);
    group("protection", { guard_blackout: "blackout", guard_overlay: "overlay", guard_input: "input_block", guard_visible: "visible_confirm" });
    const checks = info.preflight_attempts, starts = info.capture_attempts;
    if (validMS(checks) && validMS(starts)) {
      this.logDiag(`handover: attempts preflight=${checks} capture_start=${starts}`);
    }
  }
  // Browser intervals stay on the browser clock. Never subtract host timestamps.
  private dialAt = 0;
  private dialAttempt = 0;
  private retryScheduledAt: number | null = null;
  private dialPending = false;
  private lastCaptureTiming = "";
  private desktopReadyAt: number | null = null;
  private videoConfigAt: number | null = null;

  private dialStep(label: string, extra = "") {
    if (!this.dialPending) return;
    const now = performance.now();
    this.logDiag(`dial: #${this.dialAttempt} ${label}=${Math.round(now - this.dialAt)}ms${extra}`);
    this.dialAt = now;
  }

  private logCapture(ms: any) {
    if (!validMS(ms?.epoch) || !Number.isSafeInteger(ms.display) || ms.display < 0 || ms.display > 0xffffffff) return;
    const gen = Number.isSafeInteger(ms.generation) && ms.generation >= 0 && ms.generation <= 0xffffffff ? ms.generation : "-";
    const offsets = timingFields(ms, { stream_setup: "setup", content: "content", filter: "guard_filter",
      stream_request: "start_request", stream_ready: "start_return", pixels: "first_frame_queued", encoded: "first_key_out" });
    if (!offsets) return;
    const starts = validMS(ms.starts) ? ` starts=${ms.starts}` : "";
    const id = `epoch=${ms.epoch}${starts} display=${ms.display} gen=${gen}`;
    const spans: Record<string, number> = {};
    if (validMS(ms.stop)) spans.stop = ms.stop;
    for (const [key, from, to] of [["filter", "content", "filter"], ["start", "stream_request", "stream_ready"],
      ["init", "encoder_start", "encoder_ready"], ["encode", "submit", "encoded"]]) {
      if (validMS(ms[from]) && validMS(ms[to])) spans[key] = ms[to] - ms[from];
    }
    const stages = timingFields(spans, { stop: "stop_old", filter: "window_filter", start: "stream_start", init: "encoder_init", encode: "first_key_encode" });
    const signature = id + offsets + stages;
    if (signature === this.lastCaptureTiming) return;
    this.lastCaptureTiming = signature;
    this.logDiag(`capture: ${id} since_start ${offsets}`);
    if (stages) this.logDiag(`capture: ${id} stages ${stages}`);
  }

  private handoverSince = 0;
  private timers = new Set<ReturnType<typeof setTimeout>>();
  /** The Mac ends a session whose controller is silent for 10 s: a ping goes out every 2 s. */
  private heartbeat: ReturnType<typeof setInterval> | null = null;
  private lastKeyRequest = 0;
  // For the connection info in the remote workspace (resolution, frame rate, receive rate, time).
  private frames = 0;
  private videoBytes = 0;
  private connectedAt = 0;

  private host: Host;
  // A plain field rather than a parameter property, so node's test runner can load this file.
  constructor(host: Host) {
    this.host = host;
    this.hostOS = host.targetOS ?? "darwin";
    this.videoPreference = host.videoPreference ?? "auto";
    const renderer = new CanvasVideoRenderer(
      () => this.host.canvas(),
      (w, h) => {
        this.logDiag(`canvas resize -> ${w}x${h}`);
        this.host.onState();
      },
    );
    this.videoDecoder = new RemoteVideoDecoder({
      renderer,
      allowedCodecs: host.allowedCodecs,
      firstFrameTimeoutMs: host.firstFrameTimeoutMs,
      onDisplayId: id => {
        if (this.hostOS !== "windows") {
          this.display = id;
        }
      },
      onDisplayRendered: id => {
        if (this.hostOS === "windows") {
          if (this.switchingDisplay !== null && this.switchingDisplay !== id) return;
          if (!this.displays.some(d => d.id === id)) return;
          let changed = this.waitingForPicture;
          this.waitingForPicture = false;
          if (this.display !== id) {
            this.display = id;
            changed = true;
          }
          if (this.switchingDisplay !== null && this.switchingDisplay === id) {
            this.switchingDisplay = null;
            changed = true;
          }
          if (this.errorNotice && (this.errorNotice.code === "no_display" || this.errorNotice.code === "capture_unavailable")) {
            this.errorNotice = null;
            changed = true;
          }
          if (changed) this.host.onState();
        }
      },
      onRequestKeyframe: () => this.requestKey(),
      onVideoReady: ready => {
        if (!this.desktopPicture) {
          this.desktopPicture = true;
          this.holdReveal();
        }
        if (this.hostOS === "darwin" && this.desktopReadyAt !== null) {
          const now = performance.now();
          const fromConfig = this.videoConfigAt === null ? "" : ` config_to_first_frame=${Math.round(now - this.videoConfigAt)}ms`;
          this.logDiag(`capture: controller ready_to_first_frame=${Math.round(now - this.desktopReadyAt)}ms${fromConfig}`);
          this.desktopReadyAt = null;
        }
        this.logDiag(`send video_ready gen=${ready.generation} codec=${ready.codec} accel=${ready.acceleration} first_ms=${ready.first_frame_ms}`);
        if (this.videoFallbackNotice && this.videoFallbackNotice.failedCodec === ready.codec) {
          this.videoFallbackNotice = null;
          this.host.onState();
        }
        if (this.videoProtocol === VIDEO_PROTOCOL_V2) {
          this.send(T.videoReady, new TextEncoder().encode(JSON.stringify(ready)));
        }
      },
      onVideoFallback: fb => {
        this.logDiag(`send video_fallback gen=${fb.generation} failed=${fb.failed_codec} reason=${fb.reason} retryable=${fb.retryable}`);
        this.videoFallbackNotice = { failedCodec: fb.failed_codec, reason: fb.reason };
        this.host.onState();
        if (this.videoProtocol === VIDEO_PROTOCOL_V2) {
          this.send(T.videoFallback, new TextEncoder().encode(JSON.stringify(fb)));
        }
      },
      onVideoFeedback: fb => {
        this.lastVideoFeedback = fb;
        if (this.videoProtocol === VIDEO_PROTOCOL_V2) {
          this.send(T.videoFeedback, new TextEncoder().encode(JSON.stringify(fb)));
        }
      },
      onFatalDecoderError: () => {
        this.logDiag("fatal decoder error");
        this.set({ k: "failed", code: "decoder" });
      },
    });
  }

  private logDiag(msg: string) {
    const d = new Date();
    const ts = `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}:${String(d.getSeconds()).padStart(2, "0")}.${String(d.getMilliseconds()).padStart(3, "0")}`;
    this.diagLogs.push(`[${ts}] ${msg}`);
    if (this.diagLogs.length > 150) {
      this.diagLogs.splice(0, this.diagLogs.length - 150);
    }
  }

  get videoCodec(): string {
    return this.videoDecoder.codec ?? "h264";
  }

  get videoGeneration(): number {
    return this.videoDecoder.generation;
  }

  getDiagnosticLogs(): string[] {
    return this.diagLogs.slice();
  }

  clearDiagnosticLogs(): void {
    this.diagLogs = [];
  }

  diagnosticSummary(): string {
    const c = this.host.canvas();
    const win = typeof window !== "undefined"
      ? `win=${window.innerWidth}x${window.innerHeight} dpr=${(window.devicePixelRatio || 1).toFixed(2)} scr=${window.screen.width}x${window.screen.height}`
      : "";
    const fb = this.lastVideoFeedback;
    const fbStr = fb
      ? ` recv=${fb.received_frames} dec=${fb.decoded_frames} ren=${fb.rendered_frames} p95=${Math.round(fb.decode_p95_us / 1000)}ms q=${fb.queue_depth} drop=${fb.dropped_frames}`
      : "";
    const winExtra = this.hostOS === "windows" ? ` desktop=${this.desktop || "-"} privacy=${this.privacyState || "-"}${this.privacyExposed && `(${this.privacyExposed})`}` : "";
    return `proto=v${this.videoProtocol} codec=${this.videoCodec} gen=${this.videoGeneration} pref=${this.videoPreference} virtual=${this.virtualOk} canvas=${c?.width ?? 0}x${c?.height ?? 0}${win ? " " + win : ""}${fbStr}${winExtra}`;
  }

  setVideoPreference(pref: VideoPreference): { ok: true } | { ok: false; reason: "v1" | "both" | "controller" | "host" } {
    const check = this.checkVideoCodecSupport(pref);
    if (!check.ok) {
      this.logDiag(`codec switch rejected pref=${pref} reason=${check.reason}`);
      return check;
    }
    this.videoPreference = pref;
    this.videoFallbackNotice = null;
    this.logDiag(`user video preference -> ${pref}`);
    if (this.view.k === "session" && this.videoProtocol === VIDEO_PROTOCOL_V2) {
      void this.sendVideoCapabilities(this.gen);
    }
    this.host.onState();
    return { ok: true };
  }

  checkVideoCodecSupport(pref: VideoPreference): { ok: true } | { ok: false; reason: "v1" | "both" | "controller" | "host" } {
    if (pref === "auto") {
      return this.videoProtocol === VIDEO_PROTOCOL_V2 ? { ok: true } : { ok: false, reason: "v1" };
    }
    if (this.videoProtocol !== VIDEO_PROTOCOL_V2) {
      return pref === "h264" ? { ok: true } : { ok: false, reason: "v1" };
    }
    const ctlOk = this.controllerVideoCodecs === null || this.controllerVideoCodecs.includes(pref);
    const hostOk = this.hostVideoCodecs === null || this.hostVideoCodecs.includes(pref);
    if (!ctlOk && !hostOk) return { ok: false, reason: "both" };
    if (!ctlOk) return { ok: false, reason: "controller" };
    if (!hostOk) return { ok: false, reason: "host" };
    return { ok: true };
  }

  /** Whether this computer's probe found it can decode the active codec at this size and rate. */
  canDecode(width: number, height: number, fps: number): boolean {
    const long = Math.max(width, height), short = Math.min(width, height);
    const decoder = this.controllerDecoders?.find(d => d.codec === this.videoCodec);
    return !decoder || decoder.modes.some(m => m.width >= long && m.height >= short && m.fps >= fps);
  }

  private set(view: View) { this.view = view; this.host.onState(); }
  private later(fn: () => void, ms: number) {
    const t = setTimeout(() => { this.timers.delete(t); fn(); }, ms);
    this.timers.add(t);
  }
  private clearTimers() {
    this.timers.forEach(clearTimeout); this.timers.clear();
    if (this.heartbeat) { clearInterval(this.heartbeat); this.heartbeat = null; }
  }

  /** Non-zero while a dropped desktop session is being brought back: the time to give up. */
  private reconnectUntil = 0;
  // This deadline spans all Mac attempts, including a stuck token lookup or handshake.
  // Ordinary per-connection timers are cleared every time the socket is replaced.
  private macReconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private macRetryExpired() {
    if (this.macReconnectTimer === null || Date.now() < this.reconnectUntil) return false;
    this.expireMacReconnect();
    return true;
  }
  private expireMacReconnect() {
    if (!this.reconnecting || this.hostOS !== "darwin") return;
    this.stopReconnecting();
    this.teardownKeepView();
    this.logDiag("reconnect: timeout");
    this.set({ k: "failed", code: "timeout" });
  }
  // A drop during a privacy session, not yet worth a warning: the connection is being brought back.
  private unconfirmedDrop = false;
  private stopReconnecting() {
    if (this.macReconnectTimer !== null) {
      clearTimeout(this.macReconnectTimer);
      this.macReconnectTimer = null;
    }
    this.reconnectUntil = 0;
    if (this.unconfirmedDrop) { this.unconfirmedDrop = false; this.privacyLockWarning = true; }
  }
  get reconnecting() { return this.reconnectUntil !== 0; }

  /** After a drop nobody asked for. False when there is nothing to do, or time is up. */
  private reconnectLater(): boolean {
    const mac = this.hostOS === "darwin";
    if (mac && (this.closing || this.privacyLockWarning)) return false;
    if (this.reconnectUntil === 0) {
      if (this.view.k !== "session") return false;
      this.reconnectUntil = Date.now() + RECONNECT_GIVE_UP_MS;
      if (mac) {
        // Reopen only the desktop transport. A later lock or login requires the person.
        this.creds = null;
        this.keptPassword = "";
        this.autoLogin = false;
        this.afterLogin = false;
        this.macReconnectTimer = setTimeout(() => this.expireMacReconnect(), RECONNECT_GIVE_UP_MS);
      }
    } else if (Date.now() >= this.reconnectUntil) {
      if (mac) { this.expireMacReconnect(); return true; }
      this.stopReconnecting();
      return false;
    }
    const creds = mac ? undefined : this.creds ?? undefined;
    this.teardownKeepView();
    this.set({ k: "connecting" });
    if (this.hostOS === "darwin") this.retryScheduledAt = performance.now();
    this.logDiag("connection lost: reconnecting");
    this.later(() => {
      if (this.macRetryExpired()) return;
      void this.connect(creds);
    }, RECONNECT_GAP_MS);
    return true;
  }

  /** A Windows sign-in with a password is being typed at the remote lock screen: keep it covered. */
  private signingSince = 0;
  get signingIn() { return this.signingSince !== 0; }
  get signingSeconds() { return this.signingSince ? Math.floor((Date.now() - this.signingSince) / 1000) : 0; }

  /** Back to the sign-in dialog (the dialog is always the first thing, whatever state the Mac is in). */
  showForm(message?: "wrong_password" | "login_not_done") {
    this.teardown();
    this.retryScheduledAt = null;
    this.creds = null;
    this.stopReconnecting();
    this.handedOver = false; this.afterLogin = false; this.keptPassword = ""; this.busyRetries = 0; this.darkRetries = 0; this.autoLogin = false;
    this.set({ k: "form", message });
  }

  /** Starts (or restarts) the connection. With credentials the Mac's login window is opened. */
  async connect(creds?: Credentials, internalDarkRetry = false): Promise<void> {
    this.teardown();
    const gen = ++this.gen;
    this.dialPending = this.hostOS === "darwin";
    if (this.dialPending) {
      this.dialAt = performance.now();
      this.dialAttempt++;
      const wait = this.retryScheduledAt === null ? "" : ` waited=${Math.round(this.dialAt - this.retryScheduledAt)}ms`;
      this.logDiag(`dial: #${this.dialAttempt} connecting${wait}`);
    }
    this.retryScheduledAt = this.desktopReadyAt = this.videoConfigAt = null;
    this.lastCaptureTiming = "";
    if (!internalDarkRetry) this.darkRetries = 0;
    this.creds = creds ?? null;
    // The option belongs to a sign-in; a reconnect without one keeps the last choice.
    if (creds) this.audioWanted = creds.audio === true;
    if (creds) this.filesWanted = creds.files === true;
    if (creds?.privacy !== undefined) this.privacyWanted = creds.privacy;
    this.invalidateClipboard();
    this.userReady = false;
    this.audioNotice = null;
    this.desktop = "";
    this.privacyState = "";
    this.privacyExposed = "";
    this.privacyLockWarning = false;
    this.closing = false;
    this.switchingDisplay = null;
    this.waitingForPicture = this.hostOS === "windows";
    this.display = 0;
    this.errorNotice = null;
    this.unlockNotice = null;
    this.resolvePendingClose({ confirmed: true, lockWarning: false, timedOut: false });
    const isWin = this.host.targetOS === "windows";
    if (creds) {
      this.handedOver = false;
      this.afterLogin = false;
      // A Windows password is typed into its lock screen, and that stays covered like a Mac's.
      this.autoLogin = isWin ? !!creds.password : creds.auto;
      this.keptPassword = isWin ? creds.password : creds.auto ? creds.password : "";
    }
    else if (isWin) this.autoLogin = false; // nothing to type: show the screen as it is
    this.lidReports = 0;
    this.statsSeen = false; this.waited = false; this.desktopWait = false; this.revealDelay = 0; this.revealSeq++; this.revealed = false; this.loginDone = true; this.desktopPicture = false; this.virtualAsked = 0; this.askedSize = null; this.encodedSize = null;
    this.signingSince = isWin && creds?.password ? Date.now() : 0;
    this.set(!isWin && creds ? { k: "login", phase: "waking" } : this.handedOver ? { k: "handover" } : { k: "connecting" });
    // The hand-over has one time limit over all its attempts, whatever happens to them: the page
    // must never wait on it for ever (real Mac, 2026-12-15: it stayed at "connecting").
    if (!creds && this.handedOver) {
      this.later(() => {
        if (gen === this.gen && this.view.k === "handover") {
          this.handedOver = false;
          this.teardownKeepView();
          this.set({ k: "failed", code: "handover_timeout", afterLogin: true });
        }
      }, Math.max(0, HANDOVER_GIVE_UP_MS - (Date.now() - this.handoverSince)));
    }
    let token: string;
    try { token = await this.host.token(); } catch {
      if (gen === this.gen) {
        if (!isWin) this.stopReconnecting();
        this.set({ k: "failed", code: "unauthorized" });
      }
      return;
    }
    if (gen !== this.gen || this.macRetryExpired()) return;
    this.dialStep("prepare_and_token");
    this.trail = [];
    this.frames = 0; this.videoBytes = 0; this.connectedAt = Date.now();
    this.videoDecoder.framesRendered = 0; this.videoDecoder.videoBytes = 0;
    this.videoProtocol = VIDEO_PROTOCOL_V1;
    this.videoFallbackNotice = null;
    this.hostVideoCodecs = null;
    this.controllerVideoCodecs = null;
    this.controllerDecoders = null;
    this.streamMode = null;
    this.networkSlow = false; this.pingSentAt = 0; this.slowStreak = 0; this.goodStreak = 0;
    const ws = new WebSocket(this.host.url);
    ws.binaryType = "arraybuffer";
    this.ws = ws;
    ws.onerror = () => { if (gen === this.gen) this.trail.push("error"); };
    ws.onopen = () => {
      if (gen !== this.gen || this.macRetryExpired()) return;
      ws.onopen = null;
      this.trail.push("open");
      this.dialStep("websocket_open");
      this.heartbeat = setInterval(() => {
        const now = Date.now();
        // A sign-in has its own screen, and the host is quiet in the middle of it.
        if (this.view.k === "session" && !this.networkStalled && !this.signingIn && now - this.lastFrameAt >= STALLED_MS) {
          this.networkStalled = true;
          this.host.onState();
        }
        if (this.view.k === "session" && this.pingSentAt > 0 && now - this.pingSentAt >= 1500) {
          this.notePingSample(now - this.pingSentAt);
        }
        this.pingSentAt = now;
        this.send(T.ping);
      }, 2000);
      ws.send(JSON.stringify({
        token, peer: this.host.peer, name: this.host.name,
        account: creds?.account || undefined,
        password: creds?.password || undefined,
        audio: this.audioWanted || undefined,
        files: this.filesWanted || undefined,
        privacy: this.host.targetOS === "windows" ? this.privacyWanted : undefined,
        display: (this.host.targetOS === "windows" && this.host.displaySize?.()) || undefined,
        video_protocol: supportedVideoProtocols(this.host.allowedCodecs),
      }));
    };
    ws.onmessage = ev => {
      if (gen !== this.gen || !(ev.data instanceof ArrayBuffer)) return;
      this.lastFrameAt = Date.now();
      if (this.networkStalled) { this.networkStalled = false; this.host.onState(); }
      const f = decodeFrame(ev.data);
      if (f && f.type !== T.video && f.type !== T.picture && f.type !== T.loginNet && f.type !== T.stats && f.type !== T.pong && this.trail.length < 24) this.trail.push(String(f.type));
      if (f) this.onFrame(f, gen);
    };
    ws.onclose = ev => {
      if (gen !== this.gen) return;
      this.trail.push(`close:${ev.code}`);
      this.noteDrop();
      if (this.closing) {
        // Socket dropped before TypeEnd lock confirmation arrived during a privacy disconnect.
        this.closing = false;
        this.privacyLockWarning = true;
        this.resolvePendingClose({ confirmed: false, lockWarning: true, timedOut: true });
        this.set({ k: "ended", reason: "connection closed before privacy lock confirmation" });
        this.teardownKeepView();
        return;
      }
      if (this.hostOS === "darwin") this.logDiag(`socket closed code=${ev.code}`);
      if (this.reconnectLater()) return;
      if (this.hostOS === "darwin") this.stopReconnecting();
      const k = this.view.k;
      if (k === "session" || k === "login" || k === "connecting" || k === "handover") {
        this.set({ k: "failed", code: "closed", afterLogin: k === "handover" });
        this.teardownKeepView();
      }
    };
  }

  /**
   * The connection went away without the computer saying it is locked. It is about to be brought
   * back, which puts the screen under cover again, so the warning waits until that is given up.
   */
  private noteDrop() {
    if (this.hostOS === "windows" && this.privacyWanted && this.view.k === "session") this.unconfirmedDrop = true;
  }

  private noteUnexpectedClose() {
    if (this.hostOS === "windows" && this.privacyWanted && this.view.k === "session") {
      this.privacyLockWarning = true;
    }
  }

  private resolvePendingClose(res: { confirmed: boolean; lockWarning: boolean; timedOut: boolean }) {
    if (this.closeTimer) {
      clearTimeout(this.closeTimer);
      this.closeTimer = null;
    }
    const r = this.closeResolver;
    this.closeResolver = null;
    r?.(res);
  }

  /**
   * Gracefully ends a Windows privacy session by sending TypeBye and waiting for the host's
   * TypeEnd (carrying lock confirmation / lock_confirmed: false) before closing the WebSocket.
   */
  gracefulDisconnect(timeoutMs = 4500): Promise<{ confirmed: boolean; lockWarning: boolean; timedOut: boolean }> {
    if (
      this.hostOS !== "windows" ||
      !this.privacyWanted ||
      this.view.k !== "session" ||
      this.ws?.readyState !== WebSocket.OPEN
    ) {
      this.disconnect();
      return Promise.resolve({ confirmed: !this.privacyLockWarning, lockWarning: this.privacyLockWarning, timedOut: false });
    }
    if (this.closing && this.closeResolver) {
      return new Promise(resolve => {
        const prev = this.closeResolver;
        this.closeResolver = res => { prev?.(res); resolve(res); };
      });
    }
    this.closing = true;
    this.host.onState();
    this.logDiag("send bye (awaiting privacy lock confirmation)");
    this.send(T.bye);
    return new Promise(resolve => {
      this.closeResolver = resolve;
      this.closeTimer = setTimeout(() => {
        if (!this.closing) return;
        this.closing = false;
        this.privacyLockWarning = true;
        this.logDiag("privacy disconnect lock confirmation timed out");
        this.resolvePendingClose({ confirmed: false, lockWarning: true, timedOut: true });
        this.set({ k: "ended", reason: "privacy lock confirmation timed out" });
        this.teardownKeepView();
      }, timeoutMs);
    });
  }

  disconnect() {
    this.creds = null;
    this.noteUnexpectedClose();
    this.stopReconnecting();
    this.keptPassword = "";
    this.autoLogin = false;
    this.closing = false;
    this.switchingDisplay = null;
    this.resolvePendingClose({ confirmed: !this.privacyLockWarning, lockWarning: this.privacyLockWarning, timedOut: false });
    if (this.hostOS === "windows" && this.privacyWanted && this.view.k === "session" && this.ws?.readyState === WebSocket.OPEN) {
      this.send(T.bye);
    }
    this.teardown();
  }
  private teardown() {
    this.gen++;
    this.autoPending = "";
    this.userReady = false;
    this.invalidateClipboard();
    this.clearTimers();
    this.pingSentAt = 0; this.slowStreak = 0; this.goodStreak = 0; this.networkSlow = false; this.networkStalled = false;
    try { this.ws?.close(); } catch { /* already closed */ }
    this.ws = null;
    this.closeDecoder();
    this.host.audio?.stop();
  }
  private closeDecoder() {
    this.videoDecoder.close();
  }

  // ---- frames from the daemon -----------------------------------------------------------------

  private onFrame(f: Frame, gen: number) {
    if (this.dialPending) {
      if (f.type === T.connecting || f.type === T.connected) {
        const connecting = f.type === T.connecting;
        const metrics = jsonOf(f);
        const value = connecting ? metrics?.resolve_ms : metrics?.dial_ms;
        this.dialStep(connecting ? "relay_dial_start" : "relay_connected",
          validMS(value) ? ` ${connecting ? "resolve" : "dial"}=${value}ms` : "");
      } else if (f.type === T.ready || f.type === T.reject || f.type === T.failed || f.type === T.busy) {
        this.dialStep("answered");
        this.dialPending = false;
      }
    }
    switch (f.type) {
      case T.ready: {
        this.displayNotices = [];
        const info = jsonOf(f);
        if (this.reconnecting && this.hostOS === "darwin") {
          if (this.macRetryExpired()) return;
          if (info?.mode === "login") {
            this.logDiag("reconnect: login required");
            this.showForm();
            return;
          }
          this.logDiag("reconnect: desktop ready");
          this.stopReconnecting();
        }
        this.reconnectUntil = 0;
        if (this.privacyWanted) this.unconfirmedDrop = false;
        this.cursor = null;
        if (info?.os === "windows" || info?.os === "darwin") this.hostOS = info.os;
        if (typeof info?.privacy === "string") this.privacyState = info.privacy;
        this.displays = Array.isArray(info?.displays) ? info.displays : this.displays;
        this.virtualOk = info?.virtual === true;
        this.userReady = this.hostOS !== "windows" || info?.user_ready === true;
        this.clipboardOk = info?.mode !== "login" && info?.clipboard === true;
        this.clipboardImageOk = info?.mode !== "login" && info?.clipboard_image === true;
        this.filesOk = info?.mode !== "login" && info?.files === true && this.filesWanted && !!this.host.files;
        this.pasteOk = info?.mode !== "login" && info?.files === true && this.filesWanted && !!this.host.paste;
        if (info?.mode !== "login" && this.audioWanted) {
          // An older Mac does not know the option and sends no sound: say so rather than stay silent.
          this.audioNotice = !this.host.audio ? "noDecoder" : info?.audio === true ? null : "oldMac";
        }
        if (info?.mode === "login") {
          const auto = this.creds?.auto ?? true;
          this.set({ k: "login", phase: auto ? "typing" : "manual" });
          this.pictureSeen = false;
          this.loginSteps = []; this.loginAt = Date.now();
          this.loginReceiving = false; this.loginNetLines = 0;
          const readyTag = this.darkRetries > 0 ? `ready-r${this.darkRetries}` : "ready";
          this.loginStep(auto && this.creds?.password ? readyTag : "ready-nopw");
          if (auto && this.creds) {
            // A: the password goes into the login window for the person. It is kept only until now.
            const retryCreds: Credentials | null = this.darkRetries < DARK_MAX_RETRIES ? { ...this.creds } : null;
            let checks = 0;
            // Still dark. Once it is lit, the typing that follows has its own limit.
            const stillDark = () => {
              if (gen !== this.gen || this.pictureSeen || this.view.k !== "login" || this.view.phase === "manual") return;
              const receiving = this.loginReceiving;
              if (receiving && checks < LOGIN_RECEIVE_CHECKS) {
                // The next picture is on its way over a slow line: reconnecting would throw it
                // away and start it over.
                if (checks++ === 0) this.loginStep("receiving");
                this.later(stillDark, 1_000);
                return;
              }
              if (receiving || !retryCreds) {
                this.autoPending = "";
                this.set({ k: "login", phase: "manual" });
                return;
              }
              this.darkRetries++;
              this.teardownKeepView();
              const waitGen = this.gen;
              this.later(() => {
                if (waitGen === this.gen && this.view.k === "login" && this.view.phase !== "manual") {
                  void this.connect(retryCreds, true);
                }
              }, DARK_RECONNECT_GAP_MS);
            };
            this.later(stillDark, retryCreds ? DARK_RECONNECT_MS : WAKE_GIVE_UP_MS);
            const pw = this.creds.password;
            this.creds = { ...this.creds, password: "" };
            this.autoPending = pw;
            this.scheduleWakeNudges(gen);
            this.tryAutoType();
          }
        } else {
          this.handedOver = false;
          this.busyRetries = 0;
          if (this.hostOS === "darwin") this.creds = null;
          this.videoProtocol = info?.video_protocol === VIDEO_PROTOCOL_V2 ? VIDEO_PROTOCOL_V2 : VIDEO_PROTOCOL_V1;
          if (Array.isArray(info?.video_codecs)) {
            this.hostVideoCodecs = (info.video_codecs as unknown[]).filter(
              (c): c is VideoCodecName => c === "h264" || c === "hevc" || c === "av1",
            );
          } else {
            this.hostVideoCodecs = null;
          }
          if (this.hostOS === "darwin") this.desktopReadyAt = performance.now();
          this.logHandover(info);
          this.logDiag(`recv ready proto=v${this.videoProtocol} virtual=${this.virtualOk} displays=${this.displays.length}${this.hostVideoCodecs ? ` host_codecs=[${this.hostVideoCodecs.join(",")}]` : ""}`);
          this.set({ k: "session" });
          // The password is only for a lock screen that shows up right now (the Mac was locked, or
          // the login hand-over left the new session locked). It is not kept for later.
          this.unlockUntil = Date.now() + KEPT_PASSWORD_MS;
          this.later(() => { if (gen === this.gen) this.keptPassword = ""; }, KEPT_PASSWORD_MS);
          this.later(() => { if (gen === this.gen) { this.waited = true; this.host.onState(); } },
            this.hostOS === "windows" ? WIN_UNLOCK_WAIT_MS : UNLOCK_WAIT_MS);
          this.later(() => { if (gen === this.gen && this.signingSince) { this.signingSince = 0; this.host.onState(); } }, SIGN_IN_GIVE_UP_MS);
          if (this.videoProtocol === VIDEO_PROTOCOL_V2) {
            void this.sendVideoCapabilities(gen);
          } else {
            this.requestKey();
          }
        }
        break;
      }
      case T.userState:
      case T.stats: {
        const st = jsonOf(f);
        if (this.hostOS === "darwin" && st?.capture_ms) this.logCapture(st.capture_ms);
        const windows = this.hostOS === "windows";
        if (f.type === T.userState && !windows) break;
        const desktopNow = typeof st?.desktop === "string" ? st.desktop : this.desktop;
        const privacyNow = typeof st?.privacy === "string" ? st.privacy : this.privacyState;
        const exposedNow = windows && typeof st?.privacy_exposed === "string" ? st.privacy_exposed : this.privacyExposed;
        const lockedNow = !!st?.locked || (windows && desktopNow !== "default");
        const wasReady = this.userReady;
        if (windows && (f.type === T.userState || lockedNow)) {
          this.userReady = f.type === T.userState && st?.user_ready === true && !lockedNow;
        }
        if ((lockedNow && !this.locked) || (wasReady && !this.userReady)) this.invalidateClipboard();
        const doneNow = windows || st?.login_done !== false;
        if (doneNow !== this.loginDone) {
          this.loginDone = doneNow;
          this.logDiag(`desktop: login_done=${doneNow}`);
        }
        const lidNow = !windows && st?.lid_closed === true;
        const lidBefore = this.lidClosed;
        this.lidReports = lidNow ? this.lidReports + 1 : 0;
        if (this.lidClosed !== lidBefore) {
          this.logDiag(this.lidClosed ? "lid: shut, no screen is lit" : "lid: a screen is lit");
          if (this.lidClosed) this.waited = true;
          this.host.onState();
        }
        const first = !this.statsSeen;
        this.statsSeen = true;
        if (wasReady !== this.userReady || lockedNow !== this.locked || desktopNow !== this.desktop || privacyNow !== this.privacyState || exposedNow !== this.privacyExposed || first) {
          this.locked = lockedNow;
          this.desktop = desktopNow;
          this.privacyState = privacyNow;
          this.privacyExposed = exposedNow;
          this.host.onState();
        }
        if (this.view.k === "session" && this.keptPassword) {
          if (this.hostOS === "windows") {
            if (st?.locked === true || desktopNow === "winlogon") {
              const pw = this.keptPassword;
              this.keptPassword = "";
              this.sendUnlock(pw);
            } else if (desktopNow === "default") {
              this.keptPassword = "";
            }
          } else if (Date.now() >= this.unlockUntil || (st?.locked === false && this.loginDone)) {
            // A suspended WebView may deliver a later lock before its expiry timer fires.
            this.keptPassword = "";
          } else if (lockedNow && !lidNow) {
            const pw = this.keptPassword;
            this.keptPassword = "";
            this.sendUnlock(pw);
          }
        }
        if (windows && this.autoLogin && !lockedNow && !this.userReady && !this.desktopWait) {
          const gen = this.gen;
          this.desktopWait = true;
          this.later(() => { if (gen === this.gen && !this.userReady) { this.waited = true; this.host.onState(); } }, WIN_DESKTOP_WAIT_MS);
        }
        this.holdReveal();
        if (this.signingSince && desktopNow === "default" && !lockedNow) {
          this.signingSince = 0;
          this.host.onState();
        }
        break;
      }
      case T.displays: {
        const info = jsonOf(f);
        if (Array.isArray(info?.displays)) {
          this.displays = info.displays;
          if (this.hostOS === "windows") {
            if (this.switchingDisplay !== null && !this.displays.some(d => d.id === this.switchingDisplay)) {
              this.failDisplaySwitch();
            } else if (this.display && !this.displays.some(d => d.id === this.display)) {
              this.waitingForPicture = true;
              this.videoDecoder.setExpectedDisplay(this.switchingDisplay);
              this.requestKey();
            }
          }
          this.virtualOk = info?.virtual === true;
          this.displayNotices = displayWarnings(info);
          if (!info.status_only && this.virtualAsked > 0) {
            this.virtualAsked--;
            this.holdReveal();
          }
          const desc = this.displays.map(d => `${d.id}:${d.w}x${d.h}@${d.scale}`).join(",");
          if (this.hostOS === "darwin") {
            const ms = info.virtual_ms;
            if (validMS(ms?.total)) {
              const fields = timingFields(ms, { total: "total", install: "create_or_resize", online_awake: "online_awake",
                mirror: "mirror", mode: "mode_switch", confirm: "mirror_confirm", list: "display_list_after" });
              this.logDiag(`virtual: ${ms.ok === 1 ? "done" : "incomplete"} ${fields}`);
            }
          }
          const counters = this.hostOS === "darwin" && validMS(info.display_callbacks) && validMS(info.capture_epoch)
            ? ` callbacks=${info.display_callbacks} epoch=${info.capture_epoch}` : "";
          this.logDiag(`recv displays virtual=${this.virtualOk} [${desc}]${counters}`);
          this.host.onState();
        }
        break;
      }
      case T.cursor: { const c = parseCursor(f.payload); if (c) { this.cursor = c; this.host.onState(); } break; }
      case T.audio: if (this.audioWanted) this.host.audio?.push(f.payload); break;
      case T.audioState: {
        const st = jsonOf(f);
        if (!this.audioWanted || !st) break;
        if (st.state === "on") {
          if (typeof st.config === "string") this.host.audio?.configure(st.config, Number(st.sample_rate) || 48000, Number(st.channels) || 2);
          this.audioNotice = !this.host.audio ? "noDecoder" : st.local_muted === false ? "notMuted" : null;
        } else {
          this.host.audio?.stop();
          this.audioNotice = st.state === "unsupported" ? "unsupported" : "failed";
        }
        this.host.onState();
        break;
      }
      case T.fileRead: {
        if (!this.userReady || this.locked) break;
        const r = jsonOf(f);
        if (!this.filesOk || !r || typeof r.offer !== "string" || r.offer !== this.lastOffer) break;
        void this.answerRead(r.offer, Number(r.seq) >>> 0, Number(r.index), Number(r.offset), Number(r.count), gen);
        break;
      }
      case T.fileState: {
        if (!this.userReady || this.locked) break;
        const st = jsonOf(f);
        if (!this.filesOk || !st || typeof st.offer !== "string") break;
        if (st.state === "failed" && this.lastOffer === st.offer) this.lastOffer = null;
        this.fileTransfer = { offer: st.offer, state: st.state, done: Number(st.done) || 0, total: Number(st.total) || 0, reason: st.reason };
        this.host.onState();
        break;
      }
      case T.macFileOffer: {
        if (!this.userReady || this.locked) break;
        // Files copied on the Mac: a list, a refusal, or "something else was copied".
        const o = jsonOf(f);
        if (!this.pasteOk || !o) break;
        this.dropMacOffer();
        if (typeof o.refused === "string") {
          this.macRefusal = { reason: o.refused, n: (this.macRefusal?.n ?? 0) + 1 };
          this.host.onState();
          break;
        }
        if (typeof o.offer !== "string" || !Array.isArray(o.files)) break;
        const files = (o.files as unknown[]).flatMap(x => {
          const e = x as { name?: unknown; size?: unknown };
          return typeof e?.name === "string" && Number.isSafeInteger(e.size) && (e.size as number) >= 0 ? [{ name: e.name, size: e.size as number }] : [];
        });
        if (!files.length || files.length !== o.files.length) break;
        const id: string = o.offer;
        this.macOffer = id;
        void this.host.paste!.offer(id, files)
          .then(ok => { if (ok && gen === this.gen && this.macOffer === id) void this.pumpPaste(id, gen); else if (this.macOffer === id) this.macOffer = null;
            else if (ok) void this.host.paste!.clear(id).catch(() => undefined); })
          .catch(() => { if (this.macOffer === id) this.macOffer = null; });
        break;
      }
      case T.macFileData: {
        if (!this.userReady || this.locked) break;
        if (!this.pasteOk || f.payload.length < 5) break;
        const seq = new DataView(f.payload.buffer, f.payload.byteOffset, 4).getUint32(0);
        const r = this.pasteReads.get(seq);
        if (!r) break;
        this.pasteReads.delete(seq);
        void this.host.paste!.data(r.offer, r.index, r.offset, f.payload[4], f.payload.subarray(5))
          .then(reply => { if (gen === this.gen && this.macOffer === r.offer && reply.live) this.askMac(r.offer, reply.reads); })
          .catch(() => undefined);
        break;
      }
      case T.macClipboard: {
        if (!this.userReady || this.locked) break;
        let text: string;
        try { text = new TextDecoder("utf-8", { fatal: true }).decode(f.payload); } catch { break; }
        if (!text) break;
        this.lastClip = toMacText(text);
        this.lastClipImageKey = null;
        this.host.onClipboard?.(this.lastClip);
        break;
      }
      case T.macClipboardImage: {
        if (!this.userReady || this.locked) break;
        if (!isValidPng(f.payload) || f.payload.length > CLIPBOARD_IMAGE_LIMIT) break;
        const key = pngHashKey(f.payload);
        if (key === this.lastClipImageKey) break;
        this.lastClipImageKey = key;
        this.lastClip = null;
        this.host.onClipboardImage?.(f.payload);
        break;
      }
      case T.ping:
        // Timers can be throttled in a background WebView. Answer on the live socket.
        if (this.hostOS === "darwin" && this.view.k === "session") this.send(T.pong);
        break;
      case T.pong: {
        if (this.pingSentAt > 0) {
          const rtt = Date.now() - this.pingSentAt;
          this.pingSentAt = 0;
          this.notePingSample(rtt);
        }
        break;
      }
      case T.video: this.onVideo(f.payload); break;
      case T.videoConfig: this.onVideoConfig(f.payload); break;
      case T.videoV2: this.onVideoV2(f.payload); break;
      case T.loginNet: this.onLoginNet(jsonOf(f)); break;
      case T.picture: void this.onPicture(f.payload, gen); break;
      case T.unlockResult: {
        const r = jsonOf(f);
        // In the login window the result only goes into the automatic login's steps.
        if (this.view.k === "login") { this.loginStep(`result:${r?.reason ?? (r?.ok ? "ok" : "no")}`); break; }
        if (this.hostOS === "darwin") {
          const steps = Array.isArray(r?.unlock_steps)
            ? r.unlock_steps.slice(0, 16).filter((step: unknown) => typeof step === "string" && MAC_UNLOCK_STEPS.has(step))
            : [];
          const reason = ["not-locked", "still-locked", "focus-unconfirmed", "lid-closed"].includes(r?.reason) ? r.reason : undefined;
          const ok = r?.ok === true;
          this.logDiag(`unlock: ${steps.length ? steps.join(" -> ") : "no_focus_diagnostics"} result=${ok ? "success" : reason ?? "failed"}`);
          this.unlockNotice = { ok, reason: ok ? undefined : reason ?? "still-locked" };
        } else {
          this.unlockNotice = { ok: !!r?.ok, reason: r?.reason };
        }
        // A sign-in that did not work shows the remote screen; "ok" waits for the desktop itself.
        if (!r?.ok) this.signingSince = 0;
        // Show the lock screen so the person can type. "not-locked" means there is none.
        if (!this.unlockNotice.ok && this.unlockNotice.reason !== "not-locked") this.waited = true;
        this.host.onState();
        break;
      }
      case T.failed: case T.reject: {
        const info = jsonOf(f);
        if (f.type === T.failed) {
          this.noteDrop();
          if (this.closing) {
            this.closing = false;
            this.resolvePendingClose({ confirmed: false, lockWarning: true, timedOut: true });
          }
        }
        const code = info?.code ?? "protocol";
        const reason = info?.reason;
        if (info?.lock_confirmed === false) this.privacyLockWarning = true;
        if (f.type === T.reject) this.logHandover(info);
        this.logDiag(`recv ${f.type === T.failed ? "failed" : "reject"} code=${code}${reason ? " reason=" + reason : ""}`);
        this.onFailure(code, reason, f.type === T.failed);
        break;
      }
      case T.busy: this.logDiag("recv busy"); this.onFailure("busy"); break;
      case T.end: {
        const info = jsonOf(f);
        const reason = info?.reason;
        if (info?.lock_confirmed === false) this.privacyLockWarning = true;
        this.logDiag(`recv end${reason ? " reason=" + reason : ""}${info?.lock_confirmed === false ? " lock_confirmed=false" : ""}`);
        this.closing = false;
        this.switchingDisplay = null;
        this.resolvePendingClose({
          confirmed: !this.privacyLockWarning,
          lockWarning: this.privacyLockWarning,
          timedOut: false,
        });
        // The host going away (an update, a restart, a network change) is not the person ending it.
        const interrupted = this.hostOS === "darwin" ? macServiceInterrupted(reason) : hostWentAway(reason);
        if (!this.privacyLockWarning && interrupted && this.reconnectLater()) break;
        this.stopReconnecting();
        this.set({ k: "ended", reason });
        this.teardownKeepView();
        break;
      }
      case T.error: {
        const e = jsonOf(f);
        if (e) {
          const code = typeof e.code === "string" ? e.code : "";
          const detail = typeof e.detail === "string" ? e.detail : undefined;
          this.logDiag(`recv error code=${code} detail=${detail ?? ""}`);
          if (code === "privacy_lock_failed") {
            this.privacyLockWarning = true;
            this.host.onState();
          } else if (code === "display_switch_failed") {
            if (this.switchingDisplay === null || (e.request_id && e.request_id !== this.displayRequest) ||
                (e.display_id && e.display_id !== this.switchingDisplay)) break;
            this.failDisplaySwitch(detail);
          } else if (
            code === "virtual_display_failed" ||
            code === "display_mode_failed" ||
            code === "sas_unavailable" ||
            code === "sas_failed" ||
            code === "lock_failed" ||
            code === "input_unavailable" ||
            code === "no_display" ||
            code === "capture_unavailable" ||
            code === "codec_unsupported" ||
            code === "codec_policy"
          ) {
            if (code === "no_display" || code === "capture_unavailable") {
              this.waitingForPicture = true;
              this.videoDecoder.setExpectedDisplay(this.switchingDisplay);
            }
            this.errorNotice = { code, detail, seq: ++this.errorSeq };
            this.host.onState();
          }
        }
        break;
      }
      default: break;
    }
  }

  private teardownKeepView() {
    this.gen++;
    this.autoPending = "";
    this.userReady = false;
    this.invalidateClipboard();
    this.clearTimers();
    try { this.ws?.close(); } catch { /* ignore */ }
    this.ws = null;
    this.closeDecoder();
    this.host.audio?.stop();
  }

  private onFailure(code: string, reason?: string, dialFailure = false) {
    const kind = failureKind(code);
    // While bringing a session back, a host that cannot be reached yet is expected.
    if (this.hostOS === "darwin") {
      // A refused dial during a restart is transient. An explicit host refusal
      // (permissions, remote control switched off, another user) is final.
      const network = code === "offline" || code === "timeout";
      const waiting = this.reconnecting && (code === "busy" || code === "login_in_progress" ||
        (code === "refused" && dialFailure));
      if ((network || waiting) && this.reconnectLater()) return;
    } else if (this.reconnecting && kind !== "login" && this.reconnectLater()) return;
    this.stopReconnecting();
    this.teardownKeepView();
    // The previous page's connection (a reload) may still be closing: try again a few times.
    if (code === "busy" && this.busyRetries < (this.hostOS === "darwin" ? MAC_BUSY_RETRIES : 5)) {
      this.busyRetries++;
      // During a hand-over the retry continues the hand-over: the login has gone in already.
      const creds = this.handedOver ? undefined : this.creds ?? undefined;
      this.set(this.handedOver ? { k: "handover" } : { k: "connecting" });
      if (this.hostOS === "darwin") this.retryScheduledAt = performance.now();
      this.later(() => { void this.connect(creds); }, 1200);
      return;
    }
    this.busyRetries = 0;
    if (kind !== "handover") this.keptPassword = "";
    if (kind === "login") {
      if (this.handedOver && Date.now() - this.handoverSince < LOGIN_RETURN_MS) {
        this.set({ k: "handover" });
        if (this.hostOS === "darwin") this.retryScheduledAt = performance.now();
        this.later(() => { void this.connect(); }, 1500);
        return;
      }
      this.set({ k: "form", message: this.handedOver ? "login_not_done" : undefined });
      this.handedOver = false;
      return;
    }
    if (kind === "wrongPassword") { this.handedOver = false; this.set({ k: "form", message: "wrong_password" }); return; }
    if (kind === "handover") {
      const firstAttempt = !this.handedOver;
      if (firstAttempt) { this.handedOver = true; this.handoverSince = Date.now(); }
      this.afterLogin = true;
      if (Date.now() - this.handoverSince > HANDOVER_GIVE_UP_MS) {
        this.handedOver = false;
        this.set({ k: "failed", code: "handover_timeout", afterLogin: true });
        return;
      }
      this.set({ k: "handover" });
      // Probe promptly once. Keep the usual backoff while macOS is still signing in.
      if (this.hostOS === "darwin") this.retryScheduledAt = performance.now();
      this.later(() => { void this.connect(); }, firstAttempt ? 350 : 1500);
      return;
    }
    // A failure while taking over the desktop after a login: the person must know the login
    // itself went through (the Mac is now logged in and locked).
    const afterLogin = this.handedOver;
    this.handedOver = false;
    this.set({ k: "failed", code, reason, afterLogin });
  }
  /** Seconds since the login went in, while the page waits for the desktop. */
  get handoverSeconds() { return this.handedOver ? Math.floor((Date.now() - this.handoverSince) / 1000) : 0; }

  // ---- login window pictures ------------------------------------------------------------------

  private pictureSeen = false;
  private autoPending = "";
  /** A login window picture has begun to arrive and is still coming in. */
  private loginReceiving = false;
  private loginNetLines = 0;

  /** How the login window pictures arrive, from the daemon: tells a slow line from a dark screen. */
  private onLoginNet(n: any) {
    if (this.view.k !== "login" || !n || ![n.bytes, n.updates, n.idle_ms, n.size, n.took_ms].every(v => Number.isSafeInteger(v) && v >= 0)) return;
    this.loginReceiving = n.receiving === true && n.idle_ms < LOGIN_NET_STALL_MS;
    if (this.pictureSeen || this.loginNetLines >= LOGIN_NET_LINES) return;
    this.loginNetLines++;
    const kb = (b: number) => `${Math.round(b / 1024)}KB`;
    this.logDiag(`login-net: received=${kb(n.bytes)} frames=${n.updates} `
      + `${n.receiving === true ? "receiving" : "last_frame"}=${kb(n.size)} took=${n.took_ms}ms idle=${n.idle_ms}ms`);
  }

  private async onPicture(p: Uint8Array, gen: number) {
    if (p.length < 5) return;
    let bmp: ImageBitmap;
    try { bmp = await createImageBitmap(new Blob([p.slice(4)], { type: "image/jpeg" })); } catch { return; }
    if (gen !== this.gen) { bmp.close(); return; }
    const c = this.host.canvas();
    if (!c) { bmp.close(); return; }
    if (c.width !== bmp.width || c.height !== bmp.height) { c.width = bmp.width; c.height = bmp.height; this.host.onState(); }
    const ctx = c.getContext("2d");
    ctx?.drawImage(bmp, 0, 0);
    // The first picture can be black: the Mac's display was asleep and wakes with the connection.
    // Typing starts only once the window is really lit, or the keys would go nowhere.
    if (!this.pictureSeen) {
      if (isDark(bmp)) { if (!this.loginSteps.some(x => x.startsWith("dark"))) this.loginStep("dark"); }
      else { this.pictureSeen = true; this.loginStep("lit"); this.host.onState(); this.tryAutoType(); }
    }
    bmp.close();
  }

  /** Periodically nudges the pointer and a modifier key while the login window is still dark so a sleeping/VM display wakes and pushes a lit frame. */
  private scheduleWakeNudges(gen: number) {
    for (let i = 0; i < WAKE_NUDGES; i++) {
      this.later(() => {
        if (gen !== this.gen || this.pictureSeen || this.view.k !== "login" || !this.ws) return;
        this.send(T.input, movePayload(0, 0.5 + (i % 2) * 0.01, 0.5));
        // Shift and Control in turn: five Shifts in a row can switch Sticky Keys on.
        const key = i % 2 ? 59 : 56;
        this.send(T.input, keyPayload(key, true, 0));
        this.send(T.input, keyPayload(key, false, 0));
        this.loginStep(`wake${i + 1}`);
      }, 1_500 + i * WAKE_NUDGE_INTERVAL_MS);
    }
  }

  /** Clicks a normalized point on the login window (e.g. to focus the macOS password pill). */
  private clickLoginAt(x: number, y: number) {
    this.send(T.input, movePayload(0, x, y));
    this.send(T.input, buttonPayload(0, x, y, 0, true, 1));
    this.send(T.input, buttonPayload(0, x, y, 0, false, 1));
  }

  private tryAutoType() {
    if (!this.pictureSeen || !this.autoPending || !this.ws || this.view.k !== "login") return;
    const pw = this.autoPending;
    this.autoPending = "";
    const gen = this.gen;
    // The login window has just woken: tap Shift and click the macOS password field area so the
    // secure text box actually receives keyboard focus before we type (macOS Sonoma/Sequoia
    // shows the field unfocused until clicked, causing Return to submit an empty password).
    this.send(T.input, keyPayload(56, true, 0));
    this.send(T.input, keyPayload(56, false, 0));
    this.clickLoginAt(0.5, 0.895);
    this.loginStep("shift");
    this.later(() => {
      if (gen !== this.gen || this.view.k !== "login" || this.view.phase !== "typing") return;
      this.clickLoginAt(0.5, 0.895);
      this.later(() => {
        if (gen !== this.gen || this.view.k !== "login" || this.view.phase !== "typing") return;
        this.sendUnlock(pw);
        this.loginStep("typed");
        // A slow login is not evidence that the first password was lost. Never submit it twice.
        this.later(() => {
          if (gen === this.gen && this.view.k === "login" && this.view.phase === "typing") {
            this.set({ k: "login", phase: "manual" });
          }
        }, AUTO_LOGIN_GIVE_UP_MS);
      }, 250);
    }, AUTO_TYPE_DELAY_MS);
  }
  get lit() { return this.pictureSeen; }
  private notePingSample(rttMs: number) {
    if (this.view.k !== "session") return;
    if (rttMs >= 300) {
      this.slowStreak++;
      this.goodStreak = 0;
      if (!this.networkSlow && this.slowStreak >= 2) {
        this.networkSlow = true;
        this.host.onState();
      }
    } else if (rttMs < 250) {
      this.goodStreak++;
      this.slowStreak = 0;
      if (this.networkSlow && this.goodStreak >= 3) {
        this.networkSlow = false;
        this.host.onState();
      }
    }
  }

  /** What the connection info shows: the numbers behind resolution, frame rate, receive rate and duration. */
  stats() {
    const c = this.host.canvas();
    return {
      width: c?.width ?? 0, height: c?.height ?? 0,
      frames: this.videoDecoder.framesRendered || this.frames,
      bytes: this.videoDecoder.videoBytes || this.videoBytes,
      codec: this.videoDecoder.codec ?? "h264",
      capFps: this.streamMode?.fps,
      connectedMs: this.connectedAt ? Date.now() - this.connectedAt : 0, at: performance.now(),
    };
  }
  /**
   * The screen is there to be looked at. While a password is being typed for the person it is not,
   * until the desktop is up (or the unlock failed or timed out). Windows with nothing to type shows
   * at once.
   */
  // After signing Windows in, the picture stays covered while the display changes size (no new
  // picture meanwhile, the last one being the lock screen) and while the lock screen fades.
  private holdReveal() {
    // Once shown it stays shown: a lock later on has to be seen, to type the password by hand.
    if (!this.autoLogin || this.revealed) return;
    const windows = this.hostOS === "windows";
    if (!windows && !this.statsSeen) return;
    // After a login the session counts as unlocked while macOS still shows "logging in", so the
    // delay starts when the login is done and there is a picture. `waited` ends any wait.
    const loggingIn = !windows && this.afterLogin && (!this.loginDone ||
      (this.videoProtocol === VIDEO_PROTOCOL_V2 && !this.desktopPicture)); // v1 does not tell
    if (this.locked || loggingIn || (windows && !this.userReady)) {
      this.revealDelay = 0; this.revealSeq++;
      return;
    }
    const delay = this.resizing ? WIN_RESIZE_WAIT_MS : windows ? WIN_REVEAL_MS : MAC_REVEAL_MS;
    if (this.revealDelay === delay) return;
    this.revealDelay = delay;
    const gen = this.gen, seq = ++this.revealSeq;
    this.later(() => {
      if (gen === this.gen && seq === this.revealSeq) {
        this.revealed = true;
        if (!windows && this.afterLogin) this.logDiag("desktop: shown");
        this.host.onState();
      }
    }, delay);
  }
  // The display change that was asked for is not in the picture yet. The computer's display list
  // alone does not say so: it also sends one when its agent starts over after the unlock.
  get resizing() {
    if (this.virtualAsked > 0) return true;
    const a = this.askedSize, e = this.encodedSize;
    return !!a && !!e && Math.abs(e.w / e.h - a.w / a.h) >= 0.08;
  }
  /** Where signing Windows in has got to: 1 signing in, 2 resizing the display, 3 opening. */
  get signInStep() {
    if (this.locked || !this.userReady) return 1;
    return this.resizing ? 2 : 3;
  }
  get settled() {
    if (this.hostOS === "windows") {
      return this.view.k === "session" &&
        (!this.autoLogin || this.waited || this.revealed);
    }
    return this.view.k === "session" && this.statsSeen &&
      (this.waited || (!this.locked && (!this.autoLogin || this.revealed)));
  }
  /** Signed in to the Mac and its desktop is there; what is left is fitting the picture. */
  get desktopUp() { return this.statsSeen && !this.locked; }
  /** While the account and password are being typed into the Mac's lock screen the picture stays covered. */
  get cover() { return this.view.k === "session" && this.autoLogin && !this.settled; }

  // ---- video ----------------------------------------------------------------------------------

  private requestKey() {
    const now = Date.now();
    if (now - this.lastKeyRequest < 500) return;
    this.lastKeyRequest = now;
    this.send(T.keyframe);
  }

  private async sendVideoCapabilities(gen: number) {
    const request = ++this.capabilityRequest;
    const caps = await buildVideoCapabilities({
      preference: this.videoPreference,
      allowedCodecs: this.host.allowedCodecs,
      customCheck: this.host.videoProbeCheck,
    });
    if (request !== this.capabilityRequest || gen !== this.gen || this.view.k !== "session" || this.videoProtocol !== VIDEO_PROTOCOL_V2) return;
    this.controllerVideoCodecs = caps.decoders.map(d => d.codec);
    this.controllerDecoders = caps.decoders;
    const decSummary = caps.decoders.map(d => `${d.codec}(${d.acceleration})`).join(",") || "none";
    this.logDiag(`send video_capabilities pref=${caps.preference} decoders=[${decSummary}]`);
    this.send(T.videoCapabilities, new TextEncoder().encode(JSON.stringify(caps)));
    this.host.onState();
  }

  private onVideo(p: Uint8Array) {
    if (this.videoProtocol === VIDEO_PROTOCOL_V2) return;
    this.videoDecoder.decodeV1(p);
    this.frames = this.videoDecoder.framesRendered;
    this.videoBytes = this.videoDecoder.videoBytes;
  }

  private onVideoConfig(p: Uint8Array) {
    if (this.videoProtocol !== VIDEO_PROTOCOL_V2) return;
    const cfg = parseVideoConfigJson(jsonOf({ type: T.videoConfig, payload: p }));
    if (!cfg) return;
    if (this.hostOS === "darwin") this.videoConfigAt = performance.now();
    this.logDiag(`recv video_config gen=${cfg.generation} codec=${cfg.codec} ${cfg.width}x${cfg.height}@${cfg.fps} bitrate=${cfg.bitrate}`);
    if (cfg.width > 0 && cfg.height > 0) this.encodedSize = { w: cfg.width, h: cfg.height };
    if (!this.revealed) this.holdReveal();
    this.videoDecoder.applyConfig(cfg);
    this.streamMode = { width: cfg.width, height: cfg.height, fps: cfg.fps };
    this.host.onState();
  }

  private onVideoV2(p: Uint8Array) {
    if (this.videoProtocol !== VIDEO_PROTOCOL_V2) return;
    this.videoDecoder.decodeV2(p);
    this.frames = this.videoDecoder.framesRendered;
    this.videoBytes = this.videoDecoder.videoBytes;
  }

  // ---- to the Mac -----------------------------------------------------------------------------

  /**
   * Offers the files copied on this computer to the Mac: just the list, the Mac asks for the content
   * when ⌘V is pressed there. Null (no files on the clipboard any more) withdraws the last offer, so
   * a later ⌘V on the Mac does not paste old files. True when something was sent.
   */
  offerFiles(listing: FileListing | null): boolean {
    if (!this.filesOk || this.view.k !== "session" || this.locked || !this.userReady) return false;
    if (!listing) {
      if (!this.lastOffer) return false;
      this.send(T.fileCancel, new TextEncoder().encode(JSON.stringify({ offer: this.lastOffer })));
      this.lastOffer = null;
      return true;
    }
    if (listing.offer === this.lastOffer) return false;
    this.send(T.fileOffer, new TextEncoder().encode(JSON.stringify(listing)));
    this.lastOffer = listing.offer;
    // Files replace whatever text/image the Mac had from here: copying that content again must send it again.
    this.lastClip = null;
    this.lastClipImageKey = null;
    return true;
  }

  // ---- files copied on the Mac, pasted here -------------------------------------------

  /** The file agent no longer offers the Mac's files to Explorer. */
  private dropMacOffer() {
    const old = this.macOffer;
    this.macOffer = null;
    this.pasteReads.clear();
    if (old) void this.host.paste?.clear(old).catch(() => undefined);
  }

  /** Asks the file agent which pieces Explorer waits for, while the offer stands. */
  private async pumpPaste(id: string, gen: number) {
    while (gen === this.gen && this.macOffer === id) {
      let reply: PasteReply;
      try { reply = await this.host.paste!.wants(id); } catch { reply = { reads: [], live: true }; }
      if (gen !== this.gen || this.macOffer !== id) return;
      if (!reply.live) { this.macOffer = null; return; }
      this.askMac(id, reply.reads);
      await new Promise(done => setTimeout(done, reply.reads.length ? 50 : 250));
    }
  }

  private askMac(offer: string, reads: PasteReply["reads"]) {
    for (const r of reads) {
      this.pasteSeq = (this.pasteSeq + 1) >>> 0;
      // Reads the Mac never answered (the agent asks again after its timeout) do not pile up.
      if (this.pasteReads.size >= 64) this.pasteReads.delete(this.pasteReads.keys().next().value as number);
      this.pasteReads.set(this.pasteSeq, { offer, index: r.index, offset: r.offset });
      this.send(T.macFileRead, new TextEncoder().encode(JSON.stringify({ offer, seq: this.pasteSeq, index: r.index, offset: r.offset, count: r.count })));
    }
  }

  /** Stops the Mac receiving the current offer. */
  cancelFiles() {
    const offer = this.fileTransfer?.offer;
    if (offer && this.fileTransfer?.state === "receiving") this.send(T.fileCancel, new TextEncoder().encode(JSON.stringify({ offer })));
  }

  private async answerRead(offer: string, seq: number, index: number, offset: number, count: number, gen: number) {
    const epoch = this.clipboardEpoch;
    let status = 0;
    let bytes: Uint8Array = new Uint8Array(0);
    try {
      bytes = await this.host.files!.read(offer, index, offset, count);
      if (bytes.length !== count) { status = 1; bytes = new Uint8Array(0); }
    } catch { status = 1; }
    if (gen !== this.gen || epoch !== this.clipboardEpoch || this.locked || !this.userReady || offer !== this.lastOffer) return;
    const out = new Uint8Array(5 + bytes.length);
    new DataView(out.buffer).setUint32(0, seq);
    out[4] = status;
    out.set(bytes, 5);
    this.send(T.fileData, out);
  }

  /**
   * Offers this computer's clipboard text to the Mac. It goes only into a running, unlocked session
   * of a Mac that takes it, and only when it is not what the Mac already has. True when it was sent.
   */
  offerClipboard(text: string): boolean {
    if (!this.clipboardOk || this.view.k !== "session" || this.locked || !this.userReady) return false;
    const mac = toMacText(text);
    if (!mac || mac === this.lastClip) return false;
    const bytes = new TextEncoder().encode(mac);
    if (bytes.length > CLIPBOARD_LIMIT) return false;
    this.send(T.clipboard, bytes);
    this.lastClip = mac;
    this.lastClipImageKey = null;
    // The Mac drops a file offer it has not received yet when text comes: offer the files again later.
    this.lastOffer = null;
    return true;
  }

  /**
   * Offers a PNG image (e.g. screenshot) from this computer's clipboard to the Mac.
   */
  offerClipboardImage(png: Uint8Array): boolean {
    if (!this.clipboardImageOk || this.view.k !== "session" || this.locked || !this.userReady) return false;
    if (!isValidPng(png) || png.length > CLIPBOARD_IMAGE_LIMIT) return false;
    const key = pngHashKey(png);
    if (key === this.lastClipImageKey) return false;
    this.send(T.clipboardImage, png);
    this.lastClipImageKey = key;
    this.lastClip = null;
    this.lastOffer = null;
    return true;
  }

  send(type: number, payload?: Uint8Array) {
    if (this.ws?.readyState === WebSocket.OPEN) this.ws.send(encodeFrame(type, payload));
  }
  get inputPaused() {
    return this.closing || (this.hostOS === "windows" && (this.switchingDisplay !== null || this.waitingForPicture));
  }
  sendInput(payload: Uint8Array) {
    if (this.inputPaused) return;
    if (this.view.k === "session" || (this.view.k === "login" && this.view.phase === "manual")) this.send(T.input, payload);
  }
  sendUnlock(password: string) {
    this.unlockNotice = null;
    if (this.hostOS === "darwin" && this.view.k === "session" && this.ws?.readyState === WebSocket.OPEN) {
      this.logDiag("unlock: requested");
    }
    this.send(T.unlock, new TextEncoder().encode(password));
  }
  /** Sends a Windows v2 system action (Ctrl+Alt+Del / Win key / Task Manager / Lock). */
  sendSystemAction(action: WindowsSystemAction) {
    if (this.view.k !== "session" || this.closing) return;
    if (this.inputPaused && (action === "win_key" || action === "task_manager")) return;
    this.logDiag(`send system_action action=${action}`);
    this.send(T.systemAction, systemActionPayload(action));
  }
  private failDisplaySwitch(detail?: string) {
    this.switchingDisplay = null;
    // Wait for a fresh keyframe from whichever monitor the agent actually restored.
    this.waitingForPicture = true;
    this.videoDecoder.setExpectedDisplay(null);
    this.send(T.keyframe);
    this.errorNotice = { code: "display_switch_failed", detail, seq: ++this.errorSeq };
    this.host.onState();
  }

  selectDisplay(id: number) {
    if (this.closing || this.view.k !== "session") return;
    if (this.hostOS === "windows" && id === this.display && this.switchingDisplay === null && !this.waitingForPicture) {
      return;
    }
    const request = ++this.displayRequest;
    this.send(T.selectDisplay, new TextEncoder().encode(JSON.stringify({
      id, request_id: this.hostOS === "windows" ? request : undefined,
    })));
    if (this.hostOS === "windows") {
      // Hold `this.display` at the currently rendered monitor until the new monitor's keyframe renders.
      this.switchingDisplay = id;
      this.waitingForPicture = true;
      this.later(() => {
        if (this.displayRequest === request && this.switchingDisplay === id) this.failDisplaySwitch();
      }, 5000);
      this.cursor = null;
      this.videoDecoder.setExpectedDisplay(id);
      this.host.onState();
      return;
    }
    this.display = id; this.videoDecoder.markNeedKeyframe(); this.host.onState();
  }
  /** Sets the Mac's own display scaling ("looks like" w×h); the Mac sends its displays again when it changed. */
  setDisplayMode(id: number, w: number, h: number) {
    this.logDiag(`send display_mode id=${id} ${w}x${h}`);
    this.send(T.displayMode, new TextEncoder().encode(JSON.stringify({ id, w, h })));
  }
  /** Sets a Windows computer's physical screen; 0 puts back what it had before the session. */
  setPhysicalDisplay({ id, w, h, scale }: PhysicalRequest) {
    this.logDiag(`send display_mode id=${id} ${w}x${h} scale=${scale}%`);
    this.send(T.displayMode, new TextEncoder().encode(JSON.stringify({ id, w, h, scale })));
    this.videoDecoder.markNeedKeyframe();
  }
  /** Asks the Mac for a desktop of exactly `w`×`h` pixels at `scale` percent (a made-up display the real screens mirror). */
  setVirtualDisplay(w: number, h: number, scale: number) {
    this.logDiag(`send virtual_display ${w}x${h} scale=${scale}%`);
    this.send(T.virtualDisplay, new TextEncoder().encode(JSON.stringify({ w, h, scale })));
    // macOS supersedes pending size changes and publishes the final layout once.
    this.virtualAsked = this.hostOS === "darwin" ? 1 : this.virtualAsked + 1;
    this.askedSize = { w, h };
    if (!this.revealed) this.holdReveal();
    this.videoDecoder.markNeedKeyframe();
  }
  /** Updates capture parameters (fps, bitrate, optional max_edge). */
  setConfig(cfg: { fps?: number; bitrate?: number; max_edge?: number }) {
    this.logDiag(`send config fps=${cfg.fps ?? "-"} bitrate=${cfg.bitrate ?? "-"} max_edge=${cfg.max_edge ?? "-"}`);
    this.send(T.config, new TextEncoder().encode(JSON.stringify(cfg)));
    this.videoDecoder.markNeedKeyframe();
  }
  /** The longest edge, in pixels, of the picture the Mac sends (the agent never enlarges the screen). */
  setMaxEdge(edge: number) {
    this.setConfig({ max_edge: edge });
  }
  /** Gives up waiting for the automatic login and lets the person work in the login window. */
  takeOverLogin() { this.autoPending = ""; if (this.view.k === "login") this.set({ k: "login", phase: "manual" }); }
}

// The pkg postinstall bootouts the guard (SIGTERM) before restarting the
// daemon. Never match arbitrary guard failures, exit gestures or account changes.
function macServiceInterrupted(reason: unknown): boolean {
  return reason === "the guard failed: terminated_by_signal_15" ||
    reason === "daemon stopping" || reason === "controller disconnected" ||
    reason === "controller silent for too long" ||
    (typeof reason === "string" && reason.startsWith("controller connection failed: "));
}

function hostWentAway(reason: unknown): boolean {
  const r = typeof reason === "string" ? reason.toLowerCase() : "";
  return !r || r === "controller disconnected" || r === "daemon stopping" || r.includes("shutting down") || r.includes("silent");
}

export function endedReasonKey(reason?: string): string | null {
  const r = (reason ?? "").trim().toLowerCase();
  if (!r || r === "controller disconnected") return null;
  if (r.includes("emergency exit")) return "localEmergencyExit";
  if (r.includes("privacy")) return "privacyLost";
  if (r.includes("no user is logged in")) return "loggedOut";
  if (r.includes("another user")) return "otherUser";
  if (r.includes("switched off") || r === "the person at the mac used the exit gesture") return "switchedOff";
  if (r.includes("too slow")) return "tooSlow";
  if (
    r.includes("guard") ||
    r.includes("capture process") ||
    r.includes("shutting down") ||
    r.includes("stopped") ||
    r.includes("terminated")
  ) {
    return "serviceRestarted";
  }
  return "interrupted";
}

/** Mean brightness of a 16×9 copy; a picture of a sleeping display is black. */
function isDark(bmp: ImageBitmap): boolean {
  const c = document.createElement("canvas"); c.width = 16; c.height = 9;
  const ctx = c.getContext("2d");
  if (!ctx) return false;
  ctx.drawImage(bmp, 0, 0, 16, 9);
  const d = ctx.getImageData(0, 0, 16, 9).data;
  let sum = 0;
  for (let i = 0; i < d.length; i += 4) sum += d[i] + d[i + 1] + d[i + 2];
  return sum / (16 * 9 * 3) < 4;
}
