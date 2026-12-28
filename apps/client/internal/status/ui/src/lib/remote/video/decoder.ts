// Cross-platform WebCodecs video decoder supporting both V1 (legacy H.264) and V2
// (generation-gated H.264 / HEVC with first-frame timeout hot fallback and Phase 1 feedback).
import { parseH264AccessUnit, parseVideo } from "./h264.ts";
import { parseHevcAccessUnit } from "./hevc.ts";
import {
  CODEC_ID,
  parseV2Header,
  type DecoderInitConfig,
  type VideoAcceleration,
  type VideoCodecName,
  type VideoConfig,
  type VideoFallback,
  type VideoFallbackReason,
  type VideoFeedback,
  type VideoReady,
} from "./protocol.ts";
import type { VideoRenderer } from "./renderer.ts";

export const DEFAULT_FIRST_FRAME_TIMEOUT_MS = 1800;

export interface RemoteVideoDecoderCallbacks {
  renderer: VideoRenderer;
  onDisplayId?: (displayId: number) => void;
  onDisplayRendered?: (displayId: number) => void;
  onRequestKeyframe: () => void;
  onVideoReady?: (ready: VideoReady) => void;
  onVideoFallback?: (fb: VideoFallback) => void;
  onVideoFeedback?: (fb: VideoFeedback) => void;
  onFatalDecoderError?: () => void;
  /** Optional policy allowlist: if a legacy host sends a disallowed codec, refuse to decode. */
  allowedCodecs?: readonly VideoCodecName[];
  firstFrameTimeoutMs?: number;
}

export class RemoteVideoDecoder {
  private cb: RemoteVideoDecoderCallbacks;
  private decoder: VideoDecoder | null = null;
  private instanceId = 0;
  private cfgId = "";
  private needKey = true;

  // V2 active config state
  private activeConfig: VideoConfig | null = null;
  private activeAccel: VideoAcceleration = "hardware";
  private firstFrameDelivered = false;
  private firstKeyAt = 0;
  private firstFrameTimer: ReturnType<typeof setTimeout> | null = null;
  private fallbackSentForGen = 0;
  private consecutiveErrors = 0;

  // Counters & 1s Phase 1 feedback diagnostics
  framesRendered = 0;
  videoBytes = 0;
  private fbTimer: ReturnType<typeof setInterval> | null = null;
  private fbStartedAt = 0;
  private fbReceived = 0;
  private fbDecoded = 0;
  private fbRendered = 0;
  private fbDropped = 0;
  private decodeLatenciesUs: number[] = [];
  private enqueueTimes = new Map<number, number>();
  private expectedDisplayId: number | null = null;
  private displayByPts = new Map<number, number>();

  constructor(cb: RemoteVideoDecoderCallbacks) {
    this.cb = cb;
  }

  get generation(): number {
    return this.activeConfig?.generation ?? 0;
  }

  get codec(): VideoCodecName | null {
    return this.activeConfig?.codec ?? null;
  }

  private isAllowed(codec: VideoCodecName): boolean {
    return !this.cb.allowedCodecs || this.cb.allowedCodecs.includes(codec);
  }

  /** Applies a new TypeVideoConfig (116) from the host and resets decoder state for this generation. */
  applyConfig(cfg: VideoConfig): void {
    if (this.activeConfig && cfg.generation <= this.activeConfig.generation) {
      return;
    }
    this.clearFirstFrameTimer();
    this.closeDecoder();
    this.activeConfig = cfg;
    this.firstFrameDelivered = false;
    this.firstKeyAt = 0;
    this.consecutiveErrors = 0;
    this.needKey = true;
    this.resetFeedbackWindow();
    this.startFeedbackTimer();

    if (!this.isAllowed(cfg.codec)) {
      this.emitFallback(cfg.generation, cfg.codec, "codec_unsupported", false);
    }
  }

  /** Decodes a legacy V1 TypeVideo (103) payload (H.264 only). */
  decodeV1(payload: Uint8Array): void {
    if (!this.isAllowed("h264")) return;
    const u = parseVideo(payload);
    if (!u) return;
    if (this.expectedDisplayId !== null && u.display !== this.expectedDisplayId) {
      return;
    }
    this.videoBytes += payload.length;
    if (u.config && u.config.id !== this.cfgId) {
      if (!this.configureDecoder(u.config, 0, "h264", false)) {
        this.cb.onFatalDecoderError?.();
        return;
      }
    }
    this.feedChunk(u.chunk, u.key, u.pts, u.display, 0, "h264", false);
  }

  /** Decodes a V2 TypeVideoV2 (117) payload strictly gated by active generation & codec_id. */
  decodeV2(payload: Uint8Array): void {
    const cfg = this.activeConfig;
    if (!cfg || !this.isAllowed(cfg.codec)) return;
    const parsed = parseV2Header(payload);
    if (!parsed) return;
    const { header, data } = parsed;
    // Strict generation & codec_id gate: drop stale frames from previous generations.
    if (header.generation !== cfg.generation || header.codec_id !== cfg.codec_id) {
      return;
    }
    // Drop in-flight frames from the old display while a display switch is pending.
    if (this.expectedDisplayId !== null && header.display_id !== this.expectedDisplayId) {
      return;
    }
    this.videoBytes += payload.length;
    this.fbReceived++;

    let unit: { chunk: Uint8Array; config?: DecoderInitConfig } | null = null;
    switch (header.codec_id) {
      case CODEC_ID.h264:
        unit = parseH264AccessUnit(data, header.keyframe);
        break;
      case CODEC_ID.hevc:
        unit = parseHevcAccessUnit(data, header.keyframe);
        break;
      default:
        this.emitFallback(cfg.generation, cfg.codec, "codec_unsupported", true);
        return;
    }
    if (!unit) return;

    if (unit.config && unit.config.id !== this.cfgId) {
      const codedW = unit.config.width || cfg.width;
      const codedH = unit.config.height || cfg.height;
      if (!this.configureDecoder(unit.config, cfg.generation, cfg.codec, true, codedW, codedH)) {
        this.emitFallback(cfg.generation, cfg.codec, "decoder_init_failed", true);
        return;
      }
      // Start first-frame decode timeout ONLY once complete init data + decodable keyframe arrive.
      if (!this.firstFrameDelivered && header.keyframe) {
        this.armFirstFrameTimeout(cfg.generation, cfg.codec);
      }
    } else if (!this.firstFrameDelivered && header.keyframe && this.decoder && !this.firstFrameTimer) {
      this.armFirstFrameTimeout(cfg.generation, cfg.codec);
    }

    this.feedChunk(unit.chunk, header.keyframe, header.pts_us, header.display_id, cfg.generation, cfg.codec, true);
  }

  /** Forces the next frame to be a keyframe (e.g. after display switch). */
  markNeedKeyframe(): void {
    this.needKey = true;
  }

  /** Filters out in-flight frames from other displays until the target display renders a keyframe. */
  setExpectedDisplay(displayId: number | null): void {
    this.expectedDisplayId = displayId;
    // Frames already queued in WebCodecs must not unlock input on recovery.
    this.displayByPts.clear();
    this.needKey = true;
  }

  close(): void {
    this.clearFirstFrameTimer();
    this.stopFeedbackTimer();
    this.closeDecoder();
    this.activeConfig = null;
    this.firstFrameDelivered = false;
    this.fallbackSentForGen = 0;
    this.expectedDisplayId = null;
    this.displayByPts.clear();
    this.cb.renderer.reset();
  }

  private configureDecoder(
    init: DecoderInitConfig,
    gen: number,
    codec: VideoCodecName,
    isV2: boolean,
    codedWidth?: number,
    codedHeight?: number,
  ): boolean {
    this.closeDecoder();
    const myInstance = ++this.instanceId;
    const myGen = gen;
    const myCodec = codec;
    this.activeAccel = "hardware";

    let dec: VideoDecoder;
    try {
      dec = new VideoDecoder({
        output: frame => {
          // Stale callback from an older decoder or generation: release frame only, never render or touch new decoder.
          if (myInstance !== this.instanceId || (isV2 && this.activeConfig?.generation !== myGen)) {
            frame.close();
            return;
          }
          const t0 = this.enqueueTimes.get(frame.timestamp);
          if (t0 !== undefined) {
            this.enqueueTimes.delete(frame.timestamp);
            const durUs = Math.max(0, Math.round((performance.now() - t0) * 1000));
            this.decodeLatenciesUs.push(durUs);
          }
          this.framesRendered++;
          this.fbDecoded++;
          this.fbRendered++;
          this.consecutiveErrors = 0;
          const renderedDisplay = this.displayByPts.get(frame.timestamp) ?? 0;
          this.displayByPts.delete(frame.timestamp);
          if (this.cb.renderer.render(frame) === false) {
            this.needKey = true;
            this.cb.onRequestKeyframe();
            return;
          }
          if (renderedDisplay) {
            if (this.expectedDisplayId === renderedDisplay) {
              this.expectedDisplayId = null;
            }
            this.cb.onDisplayRendered?.(renderedDisplay);
          }
          if (isV2 && !this.firstFrameDelivered) {
            this.firstFrameDelivered = true;
            this.clearFirstFrameTimer();
            const firstMs = this.firstKeyAt > 0 ? Math.max(0, Math.round(performance.now() - this.firstKeyAt)) : 0;
            this.cb.onVideoReady?.({
              generation: myGen,
              codec: myCodec,
              acceleration: this.activeAccel,
              first_frame_ms: firstMs,
            });
          }
        },
        error: () => {
          if (myInstance !== this.instanceId || (isV2 && this.activeConfig?.generation !== myGen)) {
            return;
          }
          this.consecutiveErrors++;
          this.closeDecoder();
          if (isV2 && (!this.firstFrameDelivered || this.consecutiveErrors >= 2)) {
            this.emitFallback(myGen, myCodec, "decode_error", true);
            return;
          }
          this.cb.onRequestKeyframe();
        },
      });
    } catch {
      return false;
    }

    try {
      const decCfg: VideoDecoderConfig = {
        codec: init.codec,
        description: init.description,
        hardwareAcceleration: "prefer-hardware",
        optimizeForLatency: true,
      };
      // Chromium/WebView2 Windows HEVC hardware decoders default coded_size / displayWidth
      // to 1280x720 when codedWidth/codedHeight are omitted from VideoDecoderConfig.
      const w = codedWidth ?? init.width;
      const h = codedHeight ?? init.height;
      if (w && h) {
        decCfg.codedWidth = w;
        decCfg.codedHeight = h;
        decCfg.displayAspectWidth = w;
        decCfg.displayAspectHeight = h;
      }
      dec.configure(decCfg);
    } catch {
      try { if (dec.state !== "closed") dec.close(); } catch { /* ignore */ }
      return false;
    }

    this.decoder = dec;
    this.cfgId = init.id;
    this.needKey = true;
    return true;
  }

  private feedChunk(
    chunk: Uint8Array,
    key: boolean,
    pts: number,
    displayId: number,
    gen: number,
    codec: VideoCodecName,
    isV2: boolean,
  ): void {
    const dec = this.decoder;
    if (!dec || dec.state !== "configured") {
      this.fbDropped++;
      this.cb.onRequestKeyframe();
      return;
    }
    if (this.needKey && !key) {
      this.fbDropped++;
      this.cb.onRequestKeyframe();
      return;
    }
    if (dec.decodeQueueSize > 24 && !key) {
      this.needKey = true;
      this.fbDropped++;
      this.cb.onRequestKeyframe();
      return;
    }
    this.needKey = false;
    if (displayId) {
      if (this.displayByPts.size > 64) {
        this.displayByPts.delete(this.displayByPts.keys().next().value as number);
      }
      this.displayByPts.set(pts, displayId);
      this.cb.onDisplayId?.(displayId);
    }
    if (isV2) {
      if (this.enqueueTimes.size > 64) {
        this.enqueueTimes.delete(this.enqueueTimes.keys().next().value as number);
      }
      this.enqueueTimes.set(pts, performance.now());
    }
    try {
      dec.decode(new EncodedVideoChunk({ type: key ? "key" : "delta", timestamp: pts, data: chunk }));
    } catch {
      this.consecutiveErrors++;
      this.closeDecoder();
      if (isV2 && (!this.firstFrameDelivered || this.consecutiveErrors >= 2)) {
        this.emitFallback(gen, codec, "decode_error", true);
        return;
      }
      this.cb.onRequestKeyframe();
    }
  }

  private armFirstFrameTimeout(gen: number, codec: VideoCodecName): void {
    this.clearFirstFrameTimer();
    this.firstKeyAt = performance.now();
    const myInstance = this.instanceId;
    const timeoutMs = this.cb.firstFrameTimeoutMs ?? DEFAULT_FIRST_FRAME_TIMEOUT_MS;
    this.firstFrameTimer = setTimeout(() => {
      this.firstFrameTimer = null;
      if (myInstance !== this.instanceId || this.activeConfig?.generation !== gen || this.firstFrameDelivered) {
        return;
      }
      this.emitFallback(gen, codec, "first_frame_timeout", true);
    }, timeoutMs);
  }

  private clearFirstFrameTimer(): void {
    if (this.firstFrameTimer) {
      clearTimeout(this.firstFrameTimer);
      this.firstFrameTimer = null;
    }
  }

  private emitFallback(gen: number, failedCodec: VideoCodecName, reason: VideoFallbackReason, retryable: boolean): void {
    if (gen === 0 || this.fallbackSentForGen === gen) return;
    this.fallbackSentForGen = gen;
    this.clearFirstFrameTimer();
    this.cb.onVideoFallback?.({
      generation: gen,
      failed_codec: failedCodec,
      reason,
      retryable,
    });
  }

  private closeDecoder(): void {
    this.instanceId++;
    this.enqueueTimes.clear();
    try { if (this.decoder && this.decoder.state !== "closed") this.decoder.close(); } catch { /* ignore */ }
    this.decoder = null;
    this.cfgId = "";
    this.needKey = true;
  }

  private resetFeedbackWindow(): void {
    this.fbStartedAt = performance.now();
    this.fbReceived = 0;
    this.fbDecoded = 0;
    this.fbRendered = 0;
    this.fbDropped = 0;
    this.decodeLatenciesUs = [];
  }

  private startFeedbackTimer(): void {
    if (this.fbTimer || !this.cb.onVideoFeedback) return;
    this.fbTimer = setInterval(() => {
      const cfg = this.activeConfig;
      if (!cfg) return;
      const now = performance.now();
      const intervalMs = Math.max(1, Math.round(now - this.fbStartedAt));
      const p95 = computeP95(this.decodeLatenciesUs);
      const fb: VideoFeedback = {
        generation: cfg.generation,
        interval_ms: intervalMs,
        received_frames: this.fbReceived,
        decoded_frames: this.fbDecoded,
        rendered_frames: this.fbRendered,
        decode_p95_us: p95,
        queue_depth: this.decoder?.decodeQueueSize ?? 0,
        dropped_frames: this.fbDropped,
      };
      this.resetFeedbackWindow();
      this.cb.onVideoFeedback?.(fb);
    }, 1000);
  }

  private stopFeedbackTimer(): void {
    if (this.fbTimer) {
      clearInterval(this.fbTimer);
      this.fbTimer = null;
    }
  }
}

function computeP95(samples: number[]): number {
  if (samples.length === 0) return 0;
  const sorted = samples.slice().sort((a, b) => a - b);
  const idx = Math.min(sorted.length - 1, Math.floor(sorted.length * 0.95));
  return sorted[idx];
}
