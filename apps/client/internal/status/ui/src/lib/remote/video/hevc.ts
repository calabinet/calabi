// Annex B HEVC (H.265) parser -> length-prefixed HVCC access units + ISO/IEC 14496-15 hvcC
// decoder configuration record + RFC 6381 hvc1.* WebCodecs codec string.
import { splitNals } from "./h264.ts";
import type { DecoderInitConfig } from "./protocol.ts";

export const HEVC_NAL_VPS = 32;
export const HEVC_NAL_SPS = 33;
export const HEVC_NAL_PPS = 34;
export const HEVC_NAL_AUD = 35;

/** Extracts the 6-bit HEVC NAL unit type from byte 0 of a NAL unit. */
export function hevcNalType(nal: Uint8Array): number {
  return nal.length >= 2 ? (nal[0] >> 1) & 0x3f : -1;
}

/** Removes emulation prevention bytes (0x00 0x00 0x03 -> 0x00 0x00) to obtain RBSP. */
function ebspToRbsp(nal: Uint8Array, startOffset: number): Uint8Array {
  const out = new Uint8Array(nal.length - startOffset);
  let p = 0;
  let zeros = 0;
  for (let i = startOffset; i < nal.length; i++) {
    const b = nal[i];
    if (zeros === 2 && b === 0x03) {
      zeros = 0;
      continue;
    }
    out[p++] = b;
    zeros = b === 0 ? zeros + 1 : 0;
  }
  return out.subarray(0, p);
}

class BitReader {
  private buf: Uint8Array;
  private bitPos = 0;

  constructor(buf: Uint8Array) {
    this.buf = buf;
  }

  readBits(n: number): number {
    let val = 0;
    for (let i = 0; i < n; i++) {
      const byteIdx = this.bitPos >>> 3;
      if (byteIdx >= this.buf.length) return val;
      const bitIdx = 7 - (this.bitPos & 7);
      val = (val * 2) + ((this.buf[byteIdx] >>> bitIdx) & 1);
      this.bitPos++;
    }
    return val;
  }

  readBytes(n: number): Uint8Array {
    const out = new Uint8Array(n);
    for (let i = 0; i < n; i++) out[i] = this.readBits(8);
    return out;
  }

  readUE(): number {
    let zeros = 0;
    while (this.bitPos < this.buf.length * 8 && this.readBits(1) === 0) {
      zeros++;
      if (zeros > 31) return 0;
    }
    if (zeros === 0) return 0;
    return (1 << zeros) - 1 + this.readBits(zeros);
  }
}

export interface HevcSpsInfo {
  profileSpace: number;
  tierFlag: number;
  profileIdc: number;
  profileCompatibilityFlags: Uint8Array; // 4 bytes
  constraintIndicatorFlags: Uint8Array;  // 6 bytes
  levelIdc: number;
  chromaFormatIdc: number;
  bitDepthLumaMinus8: number;
  bitDepthChromaMinus8: number;
  temporalIdNested: number;
  maxSubLayersMinus1: number;
  width: number;
  height: number;
}

/** Parses ITU-T H.265 SPS RBSP fields needed for hvcC and the RFC 6381 hvc1.* codec string. */
export function parseHevcSps(spsNal: Uint8Array): HevcSpsInfo | null {
  if (spsNal.length < 16 || hevcNalType(spsNal) !== HEVC_NAL_SPS) return null;
  const rbsp = ebspToRbsp(spsNal, 2);
  if (rbsp.length < 13) return null;
  const br = new BitReader(rbsp);

  br.readBits(4); // sps_video_parameter_set_id
  const maxSubLayersMinus1 = br.readBits(3);
  const temporalIdNested = br.readBits(1);

  // profile_tier_level(1, maxSubLayersMinus1)
  const profileSpace = br.readBits(2);
  const tierFlag = br.readBits(1);
  const profileIdc = br.readBits(5);
  const profileCompatibilityFlags = br.readBytes(4);
  const constraintIndicatorFlags = br.readBytes(6);
  const levelIdc = br.readBits(8);

  const subLayerProfilePresent: number[] = [];
  const subLayerLevelPresent: number[] = [];
  for (let i = 0; i < maxSubLayersMinus1; i++) {
    subLayerProfilePresent.push(br.readBits(1));
    subLayerLevelPresent.push(br.readBits(1));
  }
  if (maxSubLayersMinus1 > 0) {
    for (let i = maxSubLayersMinus1; i < 8; i++) br.readBits(2);
  }
  for (let i = 0; i < maxSubLayersMinus1; i++) {
    if (subLayerProfilePresent[i]) {
      br.readBytes(11); // 2+1+5+32+48 = 88 bits
    }
    if (subLayerLevelPresent[i]) {
      br.readBits(8);
    }
  }

  br.readUE(); // sps_seq_parameter_set_id
  const chromaFormatIdc = br.readUE();
  if (chromaFormatIdc === 3) {
    br.readBits(1); // separate_colour_plane_flag
  }
  let width = br.readUE();
  let height = br.readUE();
  if (br.readBits(1) === 1) { // conformance_window_flag
    const cropLeft = br.readUE();
    const cropRight = br.readUE();
    const cropTop = br.readUE();
    const cropBottom = br.readUE();
    const subWidthC = (chromaFormatIdc === 1 || chromaFormatIdc === 2) ? 2 : 1;
    const subHeightC = chromaFormatIdc === 1 ? 2 : 1;
    width = Math.max(0, width - subWidthC * (cropLeft + cropRight));
    height = Math.max(0, height - subHeightC * (cropTop + cropBottom));
  }
  const bitDepthLumaMinus8 = br.readUE();
  const bitDepthChromaMinus8 = br.readUE();

  return {
    profileSpace,
    tierFlag,
    profileIdc,
    profileCompatibilityFlags,
    constraintIndicatorFlags,
    levelIdc,
    chromaFormatIdc: chromaFormatIdc <= 3 ? chromaFormatIdc : 1,
    bitDepthLumaMinus8: bitDepthLumaMinus8 <= 7 ? bitDepthLumaMinus8 : 0,
    bitDepthChromaMinus8: bitDepthChromaMinus8 <= 7 ? bitDepthChromaMinus8 : 0,
    temporalIdNested,
    maxSubLayersMinus1,
    width,
    height,
  };
}

/** Reverses the 32-bit general_profile_compatibility_flags per RFC 6381 / ISO 14496-15 Annex E.3. */
function reverseBits32(v: number): number {
  let x = v >>> 0;
  let r = 0;
  for (let i = 0; i < 32; i++) {
    r = ((r << 1) | (x & 1)) >>> 0;
    x >>>= 1;
  }
  return r >>> 0;
}

/** Builds the RFC 6381 WebCodecs codec string (e.g. "hvc1.1.6.L90."). */
export function hevcCodecString(info: HevcSpsInfo): string {
  const space = ["", "A", "B", "C"][info.profileSpace] ?? "";
  const compatRaw =
    ((info.profileCompatibilityFlags[0] << 24) |
      (info.profileCompatibilityFlags[1] << 16) |
      (info.profileCompatibilityFlags[2] << 8) |
      info.profileCompatibilityFlags[3]) >>> 0;
  const compatHex = reverseBits32(compatRaw).toString(16).toUpperCase();
  const tier = info.tierFlag ? "H" : "L";

  // Trim trailing zero constraint bytes (always emit at least one byte if all zero -> ".00" omitted per spec, emit non-empty).
  let lastNonZero = info.constraintIndicatorFlags.length - 1;
  while (lastNonZero > 0 && info.constraintIndicatorFlags[lastNonZero] === 0) {
    lastNonZero--;
  }
  const constraints: string[] = [];
  for (let i = 0; i <= lastNonZero; i++) {
    constraints.push(info.constraintIndicatorFlags[i].toString(16).toUpperCase());
  }
  return `hvc1.${space}${info.profileIdc}.${compatHex}.${tier}${info.levelIdc}.${constraints.join(".")}`;
}

/** Constructs an ISO/IEC 14496-15 HEVCDecoderConfigurationRecord (hvcC) from VPS, SPS, and PPS. */
export function hvcC(vps: Uint8Array, sps: Uint8Array, pps: Uint8Array, info: HevcSpsInfo): Uint8Array {
  const arrays: Array<{ type: number; nal: Uint8Array }> = [
    { type: HEVC_NAL_VPS, nal: vps },
    { type: HEVC_NAL_SPS, nal: sps },
    { type: HEVC_NAL_PPS, nal: pps },
  ];
  let total = 23;
  for (const a of arrays) total += 3 + 2 + a.nal.length;

  const out = new Uint8Array(total);
  let p = 0;
  out[p++] = 1; // configurationVersion
  out[p++] = ((info.profileSpace & 0x03) << 6) | ((info.tierFlag & 0x01) << 5) | (info.profileIdc & 0x1f);
  out.set(info.profileCompatibilityFlags, p); p += 4;
  out.set(info.constraintIndicatorFlags, p); p += 6;
  out[p++] = info.levelIdc & 0xff;
  out[p++] = 0xf0; out[p++] = 0x00; // min_spatial_segmentation_idc = 0
  out[p++] = 0xfc; // parallelismType = 0
  out[p++] = 0xfc | (info.chromaFormatIdc & 0x03);
  out[p++] = 0xf8 | (info.bitDepthLumaMinus8 & 0x07);
  out[p++] = 0xf8 | (info.bitDepthChromaMinus8 & 0x07);
  out[p++] = 0x00; out[p++] = 0x00; // avgFrameRate = 0
  const numTemporalLayers = Math.min(7, info.maxSubLayersMinus1 + 1);
  out[p++] = ((numTemporalLayers & 0x07) << 3) | ((info.temporalIdNested & 0x01) << 2) | 3; // lengthSizeMinusOne = 3 (4 bytes)
  out[p++] = arrays.length;

  for (const a of arrays) {
    out[p++] = 0x80 | (a.type & 0x3f); // array_completeness = 1
    out[p++] = 0x00; out[p++] = 0x01; // numNalus = 1
    out[p++] = (a.nal.length >>> 8) & 0xff;
    out[p++] = a.nal.length & 0xff;
    out.set(a.nal, p);
    p += a.nal.length;
  }
  return out;
}

/** Length-prefixed HVCC NAL units; strips VPS (32), SPS (33), PPS (34), and AUD (35). */
export function toHvcc(units: Uint8Array[]): Uint8Array {
  const keep = units.filter(u => {
    const t = hevcNalType(u);
    return t >= 0 && t !== HEVC_NAL_VPS && t !== HEVC_NAL_SPS && t !== HEVC_NAL_PPS && t !== HEVC_NAL_AUD;
  });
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

const hex2 = (n: number) => n.toString(16).padStart(2, "0");

export function parseHevcAccessUnit(annexB: Uint8Array, key: boolean): { chunk: Uint8Array; config?: DecoderInitConfig; spsInfo?: HevcSpsInfo } | null {
  const units = splitNals(annexB);
  if (units.length === 0) return null;
  const chunk = toHvcc(units);
  if (chunk.length === 0) return null;
  let config: DecoderInitConfig | undefined;
  let spsInfo: HevcSpsInfo | undefined;
  if (key) {
    const vps = units.find(u => hevcNalType(u) === HEVC_NAL_VPS);
    const sps = units.find(u => hevcNalType(u) === HEVC_NAL_SPS);
    const pps = units.find(u => hevcNalType(u) === HEVC_NAL_PPS);
    if (vps && sps && pps) {
      const parsedSps = parseHevcSps(sps);
      if (parsedSps) {
        spsInfo = parsedSps;
        const description = hvcC(vps, sps, pps, parsedSps);
        config = {
          codec: hevcCodecString(parsedSps),
          description,
          id: "hevc:" + Array.from(description, hex2).join(""),
          width: parsedSps.width || undefined,
          height: parsedSps.height || undefined,
        };
      }
    }
  }
  return { chunk, config, spsInfo };
}
