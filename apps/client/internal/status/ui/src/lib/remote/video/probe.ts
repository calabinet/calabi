// WebCodecs hardware-first decoder capability probing with app-lifetime caching.
import {
  VIDEO_PROTOCOL_V1,
  VIDEO_PROTOCOL_V2,
  type DecoderCapability,
  type VideoCapabilities,
  type VideoCodecName,
  type VideoMode,
  type VideoPreference,
} from "./protocol.ts";

const REPRESENTATIVE_MODES: readonly VideoMode[] = [
  { width: 3840, height: 2160, fps: 120 },
  { width: 3840, height: 2160, fps: 60 },
  { width: 3840, height: 2160, fps: 30 },
  { width: 2560, height: 1440, fps: 120 },
  { width: 2560, height: 1440, fps: 60 },
  { width: 1920, height: 1080, fps: 120 },
  { width: 1920, height: 1080, fps: 60 },
];

export type IsConfigSupportedFn = (cfg: VideoDecoderConfig) => Promise<{ supported?: boolean; config?: VideoDecoderConfig }>;

let cachedDecoders: DecoderCapability[] | null = null;
let inflightProbe: Promise<DecoderCapability[]> | null = null;

/** Resets the cached probe result (for unit tests). */
export function resetVideoProbeCache() {
  cachedDecoders = null;
  inflightProbe = null;
}

/** WebCodecs takes no frame rate, only the codec level says how fast a stream is: modes beyond
 *  4K@30 are asked about at the level they need (H.264 5.2 / 6.0, HEVC 5.1 / 5.2). */
function atLevel(codecString: string, mode: VideoMode): string {
  const rate = mode.width * mode.height * mode.fps;
  if (rate <= 3840 * 2160 * 30) return codecString;
  const beyond4k60 = rate > 3840 * 2160 * 60;
  if (codecString.startsWith("avc1.")) return codecString.slice(0, -2) + (beyond4k60 ? "3c" : "34");
  if (codecString.startsWith("hvc1.")) return codecString.replace(/L\d+/, beyond4k60 ? "L156" : "L153");
  return codecString;
}

async function probeModes(
  check: IsConfigSupportedFn,
  codecString: string,
  hardwareAcceleration: HardwareAcceleration,
): Promise<VideoMode[]> {
  const modes: VideoMode[] = [];
  for (const m of REPRESENTATIVE_MODES) {
    try {
      const res = await check({
        codec: atLevel(codecString, m),
        codedWidth: m.width,
        codedHeight: m.height,
        hardwareAcceleration,
        optimizeForLatency: true,
      });
      if (res?.supported) {
        modes.push({ width: m.width, height: m.height, fps: m.fps });
      }
    } catch {
      // Unsupported codec string or runtime error: skip this mode.
    }
  }
  return modes;
}

async function runProbe(check: IsConfigSupportedFn): Promise<DecoderCapability[]> {
  const decoders: DecoderCapability[] = [];

  // 1. HEVC Main (near-term primary on Mac/Windows/Apple Silicon)
  const hevcHwModes = await probeModes(check, "hvc1.1.6.L120.90", "prefer-hardware");
  if (hevcHwModes.length > 0) {
    decoders.push({
      codec: "hevc",
      profiles: ["main"],
      bit_depths: [8],
      chroma: ["420"],
      acceleration: "hardware",
      low_latency: true,
      modes: hevcHwModes,
    });
  }

  // 2. H.264 Main / High (compatibility baseline)
  const h264MainHw = await probeModes(check, "avc1.4d4028", "prefer-hardware");
  const h264HighHw = await probeModes(check, "avc1.640028", "prefer-hardware");
  if (h264MainHw.length > 0 || h264HighHw.length > 0) {
    const profiles: string[] = [];
    if (h264MainHw.length > 0) profiles.push("main");
    if (h264HighHw.length > 0) profiles.push("high");
    decoders.push({
      codec: "h264",
      profiles,
      bit_depths: [8],
      chroma: ["420"],
      acceleration: "hardware",
      low_latency: true,
      modes: h264MainHw.length >= h264HighHw.length ? h264MainHw : h264HighHw,
    });
  } else {
    const h264Sw = await probeModes(check, "avc1.4d4028", "prefer-software");
    if (h264Sw.length > 0) {
      decoders.push({
        codec: "h264",
        profiles: ["main"],
        bit_depths: [8],
        chroma: ["420"],
        acceleration: "software",
        low_latency: false,
        modes: h264Sw,
      });
    }
  }

  // 3. AV1 Main (only advertised when prefer-hardware probe succeeds; Phase 1 reserved)
  const av1HwModes = await probeModes(check, "av01.0.08M.08", "prefer-hardware");
  if (av1HwModes.length > 0) {
    decoders.push({
      codec: "av1",
      profiles: ["main"],
      bit_depths: [8],
      chroma: ["420"],
      acceleration: "hardware",
      low_latency: true,
      modes: av1HwModes,
    });
  }

  return decoders;
}

/** Probes WebCodecs decoder support once per application lifetime and caches the result. */
export async function probeVideoDecoders(customCheck?: IsConfigSupportedFn): Promise<DecoderCapability[]> {
  if (!customCheck && cachedDecoders) return cachedDecoders;
  const check = customCheck ?? (typeof VideoDecoder !== "undefined" && typeof VideoDecoder.isConfigSupported === "function"
    ? (cfg: VideoDecoderConfig) => VideoDecoder.isConfigSupported(cfg)
    : null);
  if (!check) return [];

  if (customCheck) {
    return runProbe(check);
  }
  if (!inflightProbe) {
    inflightProbe = runProbe(check)
      .then(res => { cachedDecoders = res; inflightProbe = null; return res; })
      .catch(() => { inflightProbe = null; return []; });
  }
  return inflightProbe;
}

export function supportedVideoProtocols(allowedCodecs?: readonly VideoCodecName[]): number[] {
  if (!allowedCodecs) return [VIDEO_PROTOCOL_V1, VIDEO_PROTOCOL_V2];
  const out: number[] = [];
  if (allowedCodecs.includes("h264")) out.push(VIDEO_PROTOCOL_V1);
  if (allowedCodecs.length > 0) out.push(VIDEO_PROTOCOL_V2);
  return out;
}

export async function buildVideoCapabilities(opts?: {
  preference?: VideoPreference;
  allowedCodecs?: readonly VideoCodecName[];
  customCheck?: IsConfigSupportedFn;
}): Promise<VideoCapabilities> {
  const probed = await probeVideoDecoders(opts?.customCheck);
  const allowed = opts?.allowedCodecs;
  const decoders = allowed ? probed.filter(d => allowed.includes(d.codec)) : probed;
  const frameVersions = supportedVideoProtocols(allowed);
  return {
    version: VIDEO_PROTOCOL_V2,
    frame_versions: frameVersions.includes(VIDEO_PROTOCOL_V2) ? frameVersions : [VIDEO_PROTOCOL_V2],
    preference: opts?.preference ?? "auto",
    decoders,
  };
}
