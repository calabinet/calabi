// An H.264 SPS that does not say how many pictures may be reordered lets a decoder hold back as many as
// its level allows (5 at 4K) before giving out the first one. A still desktop sends a single key frame,
// so nothing ever comes out. This adds that statement to the SPS (our hosts encode without B-frames).

class Reader {
  pos = 0;
  private b: Uint8Array;
  constructor(b: Uint8Array) { this.b = b; }
  bit(): number {
    if (this.pos >= this.b.length * 8) throw new Error("sps: out of data");
    const v = (this.b[this.pos >> 3] >> (7 - (this.pos & 7))) & 1;
    this.pos++;
    return v;
  }
  bits(n: number): number {
    let v = 0;
    for (let i = 0; i < n; i++) v = v * 2 + this.bit();
    return v;
  }
  ue(): number {
    let zeros = 0;
    while (!this.bit()) if (++zeros > 31) throw new Error("sps: bad code");
    return 2 ** zeros - 1 + this.bits(zeros);
  }
  se(): number {
    const v = this.ue();
    return v % 2 ? (v + 1) / 2 : -v / 2;
  }
}

const HIGH_PROFILES = [100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135];

function skipScalingList(r: Reader, size: number): void {
  let last = 8, next = 8;
  for (let i = 0; i < size; i++) {
    if (next) next = (last + r.se() + 256) % 256;
    last = next || last;
  }
}

function skipHrd(r: Reader): void {
  const count = r.ue() + 1;
  r.bits(8);
  for (let i = 0; i < count; i++) { r.ue(); r.ue(); r.bit(); }
  r.bits(20);
}

/** Reads up to the VUI; returns max_num_ref_frames with the reader on vui_parameters_present_flag. */
function skipToVui(r: Reader): number {
  const profile = r.bits(8);
  r.bits(16); // constraint flags, level
  r.ue(); // seq_parameter_set_id
  if (HIGH_PROFILES.includes(profile)) {
    const chroma = r.ue();
    if (chroma === 3) r.bit();
    r.ue(); r.ue(); r.bit();
    if (r.bit()) {
      for (let i = 0; i < (chroma === 3 ? 12 : 8); i++) if (r.bit()) skipScalingList(r, i < 6 ? 16 : 64);
    }
  }
  r.ue(); // log2_max_frame_num
  const pocType = r.ue();
  if (pocType === 0) r.ue();
  else if (pocType === 1) {
    r.bit(); r.se(); r.se();
    const n = r.ue();
    for (let i = 0; i < n; i++) r.se();
  }
  const refs = r.ue();
  r.bit(); r.ue(); r.ue();
  if (!r.bit()) r.bit(); // frame_mbs_only, mb_adaptive
  r.bit(); // direct_8x8
  if (r.bit()) { r.ue(); r.ue(); r.ue(); r.ue(); } // cropping
  return refs;
}

/** Reads the VUI up to bitstream_restriction_flag. */
function skipToRestriction(r: Reader): void {
  if (r.bit() && r.bits(8) === 255) r.bits(32); // aspect ratio
  if (r.bit()) r.bit(); // overscan
  if (r.bit()) { r.bits(4); if (r.bit()) r.bits(24); } // video signal type
  if (r.bit()) { r.ue(); r.ue(); } // chroma location
  if (r.bit()) { r.bits(32); r.bits(32); r.bit(); } // timing
  const nal = r.bit();
  if (nal) skipHrd(r);
  const vcl = r.bit();
  if (vcl) skipHrd(r);
  if (nal || vcl) r.bit();
  r.bit(); // pic_struct
}

/** Takes a whole SPS NAL unit and returns one that lets the decoder output every picture at once. A unit
 *  that already says so, declares reordering, or cannot be read is returned as it is. */
export function lowDelaySps(sps: Uint8Array): Uint8Array {
  // Drop the emulation prevention bytes.
  const rbsp: number[] = [];
  for (let i = 1, zeros = 0; i < sps.length; i++) {
    if (zeros >= 2 && sps[i] === 3) { zeros = 0; continue; }
    zeros = sps[i] ? 0 : zeros + 1;
    rbsp.push(sps[i]);
  }
  const data = Uint8Array.from(rbsp);
  const r = new Reader(data);
  const out: number[] = []; // bits
  const put = (v: number, n: number) => { for (let i = n - 1; i >= 0; i--) out.push(Math.floor(v / 2 ** i) & 1); };
  const putUe = (v: number) => { const n = Math.floor(Math.log2(v + 1)); put(0, n); put(v + 1, n + 1); };
  const copyTo = (end: number) => { for (let i = 0; i < end; i++) out.push((data[i >> 3] >> (7 - (i & 7))) & 1); };
  try {
    const refs = skipToVui(r);
    const vuiAt = r.pos;
    if (r.bit()) {
      skipToRestriction(r);
      const at = r.pos;
      if (r.bit()) {
        r.bit(); r.ue(); r.ue(); r.ue(); r.ue();
        const reorder = r.ue(), buffering = r.ue();
        if (reorder > 0 || buffering <= refs) return sps;
      }
      copyTo(at);
    } else {
      copyTo(vuiAt);
      put(1, 1); // vui_parameters_present
      put(0, 8); // none of the other VUI parts
    }
    put(1, 1); // bitstream_restriction
    put(1, 1); // motion_vectors_over_pic_boundaries
    putUe(2); putUe(1); putUe(16); putUe(16); // the standard's defaults
    putUe(0); // max_num_reorder_frames
    putUe(refs); // max_dec_frame_buffering
  } catch {
    return sps;
  }
  put(1, 1); // stop bit
  while (out.length % 8) out.push(0);
  const res = [sps[0]];
  for (let i = 0, zeros = 0; i < out.length; i += 8) {
    let byte = 0;
    for (let j = 0; j < 8; j++) byte = byte * 2 + out[i + j];
    if (zeros >= 2 && byte <= 3) { res.push(3); zeros = 0; }
    zeros = byte ? 0 : zeros + 1;
    res.push(byte);
  }
  return Uint8Array.from(res);
}
