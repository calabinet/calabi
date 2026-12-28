// Annex B H.264 parser -> length-prefixed AVCC access units + avcC WebCodecs description.
import { parseV1Header, type DecoderInitConfig } from "./protocol.ts";
import { lowDelaySps } from "./h264Sps.ts";

/** Splits an Annex B access unit into NAL units (3- or 4-byte start codes removed). */
export function splitNals(b: Uint8Array): Uint8Array[] {
  const res: Uint8Array[] = [];
  let i = 0, start = -1;
  const n = b.length;
  while (i + 3 <= n) {
    if (b[i] === 0 && b[i + 1] === 0 && (b[i + 2] === 1 || (b[i + 2] === 0 && i + 4 <= n && b[i + 3] === 1))) {
      const sc = b[i + 2] === 1 ? 3 : 4;
      if (start >= 0) res.push(b.subarray(start, i));
      start = i + sc; i += sc;
    } else i++;
  }
  if (start >= 0) res.push(b.subarray(start));
  return res;
}

export function avcC(sps: Uint8Array, pps: Uint8Array): Uint8Array {
  const o = new Uint8Array(6 + 2 + sps.length + 1 + 2 + pps.length);
  let p = 0;
  o[p++] = 1; o[p++] = sps[1]; o[p++] = sps[2]; o[p++] = sps[3]; o[p++] = 0xff; o[p++] = 0xe1;
  o[p++] = sps.length >> 8; o[p++] = sps.length & 255; o.set(sps, p); p += sps.length;
  o[p++] = 1; o[p++] = pps.length >> 8; o[p++] = pps.length & 255; o.set(pps, p);
  return o;
}

/** Length-prefixed NAL units; parameter sets (7, 8) and AUD (9) stay out (they live in avcC). */
export function toAvcc(units: Uint8Array[]): Uint8Array {
  const keep = units.filter(u => { const t = u[0] & 31; return t !== 7 && t !== 8 && t !== 9; });
  let size = 0;
  for (const u of keep) size += 4 + u.length;
  const o = new Uint8Array(size);
  let p = 0;
  for (const u of keep) {
    o[p++] = u.length >>> 24; o[p++] = (u.length >>> 16) & 255; o[p++] = (u.length >>> 8) & 255; o[p++] = u.length & 255;
    o.set(u, p); p += u.length;
  }
  return o;
}

const hex = (n: number) => n.toString(16).padStart(2, "0");

export function parseH264AccessUnit(annexB: Uint8Array, key: boolean): { chunk: Uint8Array; config?: DecoderInitConfig } | null {
  const units = splitNals(annexB);
  if (units.length === 0) return null;
  const chunk = toAvcc(units);
  if (chunk.length === 0) return null;
  let config: DecoderInitConfig | undefined;
  if (key) {
    const sps = units.find(u => (u[0] & 31) === 7);
    const pps = units.find(u => (u[0] & 31) === 8);
    if (sps && pps && sps.length >= 4) {
      const description = avcC(lowDelaySps(sps), pps);
      config = {
        codec: "avc1." + hex(sps[1]) + hex(sps[2]) + hex(sps[3]),
        description,
        id: "h264:" + Array.from(description, hex).join(""),
      };
    }
  }
  return { chunk, config };
}

export interface VideoUnit {
  display: number;
  key: boolean;
  pts: number;          // microseconds
  chunk: Uint8Array;    // AVCC
  config?: DecoderInitConfig;
}

/** Parses a legacy V1 TypeVideo (103) payload: 17-byte header + H.264 Annex B. */
export function parseVideo(p: Uint8Array): VideoUnit | null {
  const v1 = parseV1Header(p);
  if (!v1 || v1.data.length === 0) return null;
  const parsed = parseH264AccessUnit(v1.data, v1.header.keyframe);
  if (!parsed) return null;
  return {
    display: v1.header.display_id,
    key: v1.header.keyframe,
    pts: v1.header.pts_us,
    chunk: parsed.chunk,
    config: parsed.config,
  };
}
