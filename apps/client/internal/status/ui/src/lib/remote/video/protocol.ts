// Frozen Phase 1 unified video negotiation protocol types and binary V1/V2 header parsers.

export const VIDEO_PROTOCOL_V1 = 1;
export const VIDEO_PROTOCOL_V2 = 2;

export const VIDEO_FRAME = {
  capabilities: 20, // Controller -> Daemon
  ready: 21,        // Controller -> Daemon
  fallback: 22,     // Controller -> Daemon
  feedback: 23,     // Controller -> Daemon
  select: 24,       // Daemon -> Capture ONLY (never sent by controller)
  config: 116,      // Capture -> Daemon -> Controller
  videoV1: 103,     // Legacy 17-byte header + H.264 Annex B
  videoV2: 117,     // 24-byte header + encoded access unit
} as const;

export const V1_HEADER_SIZE = 17;
export const V2_HEADER_SIZE = 24;
export const FLAG_KEYFRAME = 0x01;

export type VideoCodecName = "h264" | "hevc" | "av1";
export type VideoPreference = "auto" | VideoCodecName;
export type VideoAcceleration = "hardware" | "software" | "unknown";

export type VideoFallbackReason =
  | "codec_unsupported"
  | "profile_unsupported"
  | "resolution_unsupported"
  | "encoder_busy"
  | "encoder_init_failed"
  | "decoder_init_failed"
  | "hardware_lost"
  | "driver_reset"
  | "first_frame_timeout"
  | "decode_error"
  | "performance_degraded";

export const CODEC_ID = {
  unknown: 0,
  h264: 1,
  hevc: 2,
  av1: 3,
} as const;

export function codecNameFromId(id: number): VideoCodecName | null {
  switch (id) {
    case CODEC_ID.h264: return "h264";
    case CODEC_ID.hevc: return "hevc";
    case CODEC_ID.av1:  return "av1";
    default: return null;
  }
}

export function codecIdFromName(name: string): number {
  switch (name) {
    case "h264": return CODEC_ID.h264;
    case "hevc": return CODEC_ID.hevc;
    case "av1":  return CODEC_ID.av1;
    default: return CODEC_ID.unknown;
  }
}

export interface VideoMode {
  width: number;
  height: number;
  fps: number;
}

export interface DecoderCapability {
  codec: VideoCodecName;
  profiles: string[];
  bit_depths: number[];
  chroma: string[];
  acceleration: VideoAcceleration;
  low_latency: boolean;
  modes: VideoMode[];
}

export interface VideoCapabilities {
  version: 2;
  frame_versions: number[];
  preference: VideoPreference;
  decoders: DecoderCapability[];
}

export interface VideoConfig {
  generation: number;
  codec: VideoCodecName;
  codec_id: number;
  profile: string;
  width: number;
  height: number;
  fps: number;
  bitrate: number;
  bit_depth: number;
  chroma: string;
  low_latency: boolean;
}

export interface VideoReady {
  generation: number;
  codec: VideoCodecName;
  acceleration: VideoAcceleration;
  first_frame_ms: number;
}

export interface VideoFallback {
  generation: number;
  failed_codec: VideoCodecName;
  reason: VideoFallbackReason;
  retryable: boolean;
}

export interface VideoFeedback {
  generation: number;
  interval_ms: number;
  received_frames: number;
  decoded_frames: number;
  rendered_frames: number;
  decode_p95_us: number;
  queue_depth: number;
  dropped_frames: number;
}

export interface VideoV1Header {
  display_id: number;
  sequence: number;
  pts_us: number;
  flags: number;
  keyframe: boolean;
}

export interface VideoV2Header {
  display_id: number;
  sequence: number;
  pts_us: number;
  flags: number;
  keyframe: boolean;
  codec_id: number;
  codec: VideoCodecName;
  reserved: number;
  generation: number;
}

export interface DecoderInitConfig {
  codec: string;
  description?: Uint8Array;
  id: string;
  width?: number;
  height?: number;
}

export function parseV1Header(p: Uint8Array): { header: VideoV1Header; data: Uint8Array } | null {
  if (p.length < V1_HEADER_SIZE) return null;
  const flags = p[16];
  if ((flags & ~FLAG_KEYFRAME) !== 0) return null;
  const dv = new DataView(p.buffer, p.byteOffset, p.byteLength);
  return {
    header: {
      display_id: dv.getUint32(0),
      sequence: dv.getUint32(4),
      pts_us: Number(dv.getBigUint64(8)),
      flags,
      keyframe: (flags & FLAG_KEYFRAME) === FLAG_KEYFRAME,
    },
    data: p.subarray(V1_HEADER_SIZE),
  };
}

export function parseV2Header(p: Uint8Array): { header: VideoV2Header; data: Uint8Array } | null {
  if (p.length < V2_HEADER_SIZE) return null;
  const flags = p[16];
  if ((flags & ~FLAG_KEYFRAME) !== 0) return null;
  const codec_id = p[17];
  const codec = codecNameFromId(codec_id);
  if (!codec) return null;
  const dv = new DataView(p.buffer, p.byteOffset, p.byteLength);
  const reserved = dv.getUint16(18);
  if (reserved !== 0) return null;
  const generation = dv.getUint32(20);
  if (generation === 0) return null;
  return {
    header: {
      display_id: dv.getUint32(0),
      sequence: dv.getUint32(4),
      pts_us: Number(dv.getBigUint64(8)),
      flags,
      keyframe: (flags & FLAG_KEYFRAME) === FLAG_KEYFRAME,
      codec_id,
      codec,
      reserved,
      generation,
    },
    data: p.subarray(V2_HEADER_SIZE),
  };
}

export function parseVideoConfigJson(obj: unknown): VideoConfig | null {
  if (!obj || typeof obj !== "object") return null;
  const v = obj as Record<string, unknown>;
  const generation = typeof v.generation === "number" ? v.generation : 0;
  const codec = typeof v.codec === "string" ? v.codec : "";
  const codec_id = typeof v.codec_id === "number" ? v.codec_id : 0;
  if (generation < 1 || codecIdFromName(codec) !== codec_id || codec_id === 0) return null;
  const width = typeof v.width === "number" ? v.width : 0;
  const height = typeof v.height === "number" ? v.height : 0;
  const fps = typeof v.fps === "number" ? v.fps : 0;
  const bitrate = typeof v.bitrate === "number" ? v.bitrate : 0;
  const bit_depth = typeof v.bit_depth === "number" ? v.bit_depth : 0;
  const chroma = typeof v.chroma === "string" ? v.chroma : "";
  const profile = typeof v.profile === "string" ? v.profile : "main";
  const low_latency = v.low_latency === true;
  if (width < 64 || height < 64 || fps < 1 || bitrate <= 0 || bit_depth <= 0 || !chroma) return null;
  return {
    generation,
    codec: codec as VideoCodecName,
    codec_id,
    profile,
    width,
    height,
    fps,
    bitrate,
    bit_depth,
    chroma,
    low_latency,
  };
}
