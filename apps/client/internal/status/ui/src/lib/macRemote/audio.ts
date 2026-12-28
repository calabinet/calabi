// The Mac's sound on this computer: AAC-LC frames from the
// Mac, decoded with WebCodecs and played through Web Audio a little behind real time, enough to
// ride out network jitter. When it falls too far behind it drops sound to catch up; it is not tied
// to the picture (both are kept as close to live as they can be).

/** How far ahead of now sound is started after a gap (seconds). */
export const AUDIO_LEAD = 0.08;
/** More queued than this and new sound is dropped until the queue drains (seconds). */
export const AUDIO_MAX_AHEAD = 0.3;

/**
 * Where a decoded chunk of `duration` seconds is played, given the audio clock `now` and where the
 * previous chunk ends (`next`). Null drops it: too much is queued already.
 */
export function placeChunk(now: number, next: number, duration: number): { start: number; next: number } | null {
  let start = next;
  if (start < now + 0.005) start = now + AUDIO_LEAD; // the first chunk, or a gap: build up a little lead again
  if (start - now > AUDIO_MAX_AHEAD) return null;
  return { start, next: start + duration };
}

/** One sound frame from the Mac: u64 time in microseconds (big endian), then one AAC access unit. */
export function parseAudioFrame(p: Uint8Array): { us: number; data: Uint8Array } | null {
  if (p.length <= 8) return null;
  const dv = new DataView(p.buffer, p.byteOffset, p.byteLength);
  return { us: dv.getUint32(0) * 0x100000000 + dv.getUint32(4), data: p.subarray(8) };
}

const hexBytes = (hex: string) => Uint8Array.from((hex.match(/../g) ?? []).map(h => parseInt(h, 16)));

/**
 * Copies decoded WebCodecs AudioData into a Web Audio AudioBuffer using the AudioData's native
 * sample format. Safari / macOS WKWebView outputs interleaved `f32` or `s16` and throws
 * NotSupportedError when `copyTo` is asked to convert directly to `f32-planar`.
 */
export function copyAudioDataToBuffer(
  data: Pick<AudioData, "format" | "numberOfChannels" | "numberOfFrames" | "copyTo">,
  buf: Pick<AudioBuffer, "getChannelData" | "copyToChannel">,
) {
  const fmt = data.format;
  const frames = data.numberOfFrames;
  const channels = data.numberOfChannels;
  if (fmt === "f32-planar" || !fmt) {
    for (let ch = 0; ch < channels; ch++) {
      const plane = new Float32Array(frames);
      data.copyTo(plane, { planeIndex: ch, format: "f32-planar" });
      buf.copyToChannel(plane, ch);
    }
    return;
  }
  if (fmt === "f32") {
    const interleaved = new Float32Array(frames * channels);
    data.copyTo(interleaved, { planeIndex: 0, format: "f32" });
    for (let ch = 0; ch < channels; ch++) {
      const plane = buf.getChannelData(ch);
      for (let i = 0; i < frames; i++) plane[i] = interleaved[i * channels + ch];
    }
    return;
  }
  if (fmt === "s16-planar") {
    for (let ch = 0; ch < channels; ch++) {
      const raw = new Int16Array(frames);
      data.copyTo(raw, { planeIndex: ch, format: "s16-planar" });
      const plane = buf.getChannelData(ch);
      for (let i = 0; i < frames; i++) plane[i] = raw[i] / 32768;
    }
    return;
  }
  if (fmt === "s16") {
    const raw = new Int16Array(frames * channels);
    data.copyTo(raw, { planeIndex: 0, format: "s16" });
    for (let ch = 0; ch < channels; ch++) {
      const plane = buf.getChannelData(ch);
      for (let i = 0; i < frames; i++) plane[i] = raw[i * channels + ch] / 32768;
    }
    return;
  }
  if (fmt === "s32-planar") {
    for (let ch = 0; ch < channels; ch++) {
      const raw = new Int32Array(frames);
      data.copyTo(raw, { planeIndex: ch, format: "s32-planar" });
      const plane = buf.getChannelData(ch);
      for (let i = 0; i < frames; i++) plane[i] = raw[i] / 2147483648;
    }
    return;
  }
  if (fmt === "s32") {
    const raw = new Int32Array(frames * channels);
    data.copyTo(raw, { planeIndex: 0, format: "s32" });
    for (let ch = 0; ch < channels; ch++) {
      const plane = buf.getChannelData(ch);
      for (let i = 0; i < frames; i++) plane[i] = raw[i * channels + ch] / 2147483648;
    }
    return;
  }
  for (let ch = 0; ch < channels; ch++) {
    const plane = new Float32Array(frames);
    data.copyTo(plane, { planeIndex: ch, format: "f32-planar" });
    buf.copyToChannel(plane, ch);
  }
}

/** Plays one session's sound. Made only in a browser with WebCodecs and Web Audio. */
export class AudioPlayer {
  private ctx: AudioContext | null = null;
  private decoder: AudioDecoder | null = null;
  private config = "";
  private next = 0;
  played = 0;
  dropped = 0;

  static available() {
    return typeof AudioDecoder !== "undefined" && typeof AudioContext !== "undefined";
  }

  /** Starts (or keeps) decoding with the Mac's AudioSpecificConfig, e.g. "1190" for 48 kHz stereo. */
  configure(config: string, sampleRate: number, channels: number) {
    if (!AudioPlayer.available() || !/^([0-9a-f]{2})+$/i.test(config)) return;
    if (this.decoder && this.config === config) return;
    this.closeDecoder();
    this.ctx ??= new AudioContext({ latencyHint: "interactive" });
    if (this.ctx.state === "suspended") void this.ctx.resume().catch(() => undefined);
    this.config = config;
    this.next = 0;
    const decoder = new AudioDecoder({
      output: data => this.play(data),
      error: () => { this.closeDecoder(); },
    });
    decoder.configure({ codec: "mp4a.40.2", sampleRate, numberOfChannels: channels, description: hexBytes(config) });
    this.decoder = decoder;
  }

  /** One frame from the Mac. */
  push(payload: Uint8Array) {
    const f = parseAudioFrame(payload);
    if (!f || !this.decoder || this.decoder.state !== "configured") return;
    // A decoder that cannot keep up only grows its queue: drop instead.
    if (this.decoder.decodeQueueSize > 8) { this.dropped++; return; }
    try {
      this.decoder.decode(new EncodedAudioChunk({ type: "key", timestamp: f.us, data: f.data }));
    } catch { this.closeDecoder(); }
  }

  private play(data: AudioData) {
    const ctx = this.ctx;
    try {
      if (!ctx) return;
      if (ctx.state === "suspended") {
        void ctx.resume().catch(() => undefined);
        this.dropped++;
        return;
      }
      const frames = data.numberOfFrames;
      const channels = data.numberOfChannels;
      const place = placeChunk(ctx.currentTime, this.next, frames / data.sampleRate);
      if (!place) { this.dropped++; return; }
      const buf = ctx.createBuffer(channels, frames, data.sampleRate);
      copyAudioDataToBuffer(data, buf);
      const src = ctx.createBufferSource();
      src.buffer = buf;
      src.connect(ctx.destination);
      src.start(place.start);
      this.next = place.next;
      this.played++;
    } catch {
      this.dropped++;
    } finally {
      data.close();
    }
  }

  /** Web Audio may start suspended until the person interacts with the page. */
  resume() {
    if (this.ctx?.state === "suspended") void this.ctx.resume().catch(() => undefined);
  }

  private closeDecoder() {
    try { if (this.decoder && this.decoder.state !== "closed") this.decoder.close(); } catch { /* ignore */ }
    this.decoder = null;
    this.config = "";
  }

  /** Stops and lets go of the audio output. */
  close() {
    this.closeDecoder();
    void this.ctx?.close().catch(() => undefined);
    this.ctx = null;
    this.next = 0;
  }
}
