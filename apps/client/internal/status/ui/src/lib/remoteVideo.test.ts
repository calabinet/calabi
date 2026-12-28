// Cross-language golden fixture & WebCodecs V2 tests for the shared remote video layer.
import { test, mock } from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import {
  CODEC_ID,
  VIDEO_FRAME,
  parseV1Header,
  parseV2Header,
  parseVideoConfigJson,
  type VideoConfig,
  type VideoFallback,
  type VideoReady,
} from "./remote/video/protocol.ts";
import { parseHevcAccessUnit } from "./remote/video/hevc.ts";
import { buildVideoCapabilities, probeVideoDecoders, resetVideoProbeCache, supportedVideoProtocols } from "./remote/video/probe.ts";
import { RemoteVideoDecoder } from "./remote/video/decoder.ts";
import type { VideoRenderer } from "./remote/video/renderer.ts";
import { T, decodeFrame, encodeFrame } from "./macRemote/protocol.ts";
import { MacSession } from "./macRemote/session.ts";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const TESTDATA_DIR = path.resolve(__dirname, "../../../../remote/video/testdata");

test("cross-language golden fixtures parse identically in TypeScript (including real VideoToolbox HEVC)", () => {
  const manifest = JSON.parse(fs.readFileSync(path.join(TESTDATA_DIR, "golden_manifest.json"), "utf8"));
  for (const bf of manifest.binary_frames) {
    const raw = new Uint8Array(fs.readFileSync(path.join(TESTDATA_DIR, bf.file)));
    assert.equal(raw.length, bf.header_size + bf.payload_len, bf.file);
    if (bf.frame_type === VIDEO_FRAME.videoV1) {
      const parsed = parseV1Header(raw);
      assert.ok(parsed, bf.file);
      assert.equal(parsed.header.display_id, bf.display_id);
      assert.equal(parsed.header.sequence, bf.sequence);
      assert.equal(parsed.header.pts_us, bf.pts_us);
      assert.equal(parsed.header.keyframe, bf.keyframe);
    } else if (bf.frame_type === VIDEO_FRAME.videoV2) {
      const parsed = parseV2Header(raw);
      assert.ok(parsed, bf.file);
      assert.equal(parsed.header.display_id, bf.display_id);
      assert.equal(parsed.header.sequence, bf.sequence);
      assert.equal(parsed.header.pts_us, bf.pts_us);
      assert.equal(parsed.header.keyframe, bf.keyframe);
      assert.equal(parsed.header.codec_id, bf.codec_id);
      assert.equal(parsed.header.codec, bf.codec);
      assert.equal(parsed.header.reserved, 0);
      assert.equal(parsed.header.generation, bf.generation);
    }
  }

  // Verify real Apple Silicon VideoToolbox HEVC keyframe builds valid hvc1.* + ISO 14496-15 hvcC.
  const vtAnnexB = new Uint8Array(fs.readFileSync(path.join(TESTDATA_DIR, "hevc_keyframe_videotoolbox.annexb")));
  const hevcUnit = parseHevcAccessUnit(vtAnnexB, true);
  assert.ok(hevcUnit, "real VideoToolbox HEVC keyframe must parse");
  assert.ok(hevcUnit.config, "HEVC keyframe must produce hvcC config");
  assert.ok(hevcUnit.spsInfo, "HEVC SPS info must be extracted");
  assert.equal(hevcUnit.spsInfo.profileIdc, 1, "HEVC Main profile_idc = 1");
  assert.equal(hevcUnit.spsInfo.width, 640, "SPS width matches 640");
  assert.equal(hevcUnit.spsInfo.height, 360, "SPS height matches 360");
  assert.equal(hevcUnit.spsInfo.chromaFormatIdc, 1, "4:2:0 chroma_format_idc = 1");
  assert.equal(hevcUnit.spsInfo.bitDepthLumaMinus8, 0, "8-bit luma");
  assert.match(hevcUnit.config.codec, /^hvc1\.1\.[0-9A-F]+\.L\d+\.[0-9A-F.]+$/);

  const hvcc = hevcUnit.config.description!;
  assert.ok(hvcc.length > 23, "hvcC must contain 23-byte header + VPS/SPS/PPS arrays");
  assert.equal(hvcc[0], 1, "hvcC configurationVersion = 1");
  assert.equal(hvcc[21] & 0x03, 3, "lengthSizeMinusOne = 3 (4-byte NAL length)");
  assert.equal(hvcc[22], 3, "hvcC has 3 arrays (VPS, SPS, PPS)");
  assert.ok(hevcUnit.chunk.length > 0, "HVCC VCL chunk must be non-empty");

  // Validate JSON config golden fixtures.
  const cfgHevc = parseVideoConfigJson(JSON.parse(fs.readFileSync(path.join(TESTDATA_DIR, "config_hevc_gen1.json"), "utf8")));
  assert.ok(cfgHevc && cfgHevc.codec === "hevc" && cfgHevc.codec_id === CODEC_ID.hevc);
  const cfgAv1 = parseVideoConfigJson(JSON.parse(fs.readFileSync(path.join(TESTDATA_DIR, "config_av1_gen2.json"), "utf8")));
  assert.ok(cfgAv1 && cfgAv1.codec === "av1" && cfgAv1.codec_id === CODEC_ID.av1);
});

test("capability probing caches results and respects policy allowlist", async () => {
  resetVideoProbeCache();
  let calls = 0;
  const fakeCheck = async (cfg: VideoDecoderConfig) => {
    calls++;
    const supported = cfg.codec.startsWith("hvc1.") || cfg.codec.startsWith("avc1.");
    return { supported, config: cfg };
  };
  const caps = await buildVideoCapabilities({ preference: "auto", allowedCodecs: ["hevc"], customCheck: fakeCheck });
  assert.equal(caps.version, 2);
  assert.deepEqual(caps.frame_versions, [2]);
  assert.deepEqual(caps.decoders.map(d => d.codec), ["hevc"]);
  assert.deepEqual(supportedVideoProtocols(["hevc"]), [2]);
  assert.deepEqual(supportedVideoProtocols(["h264", "hevc"]), [1, 2]);
  assert.ok(calls > 0);

  // App-lifetime cache when using global VideoDecoder.isConfigSupported.
  const prevVD = (globalThis as { VideoDecoder?: unknown }).VideoDecoder;
  let globalCalls = 0;
  (globalThis as { VideoDecoder?: unknown }).VideoDecoder = {
    isConfigSupported: async (cfg: VideoDecoderConfig) => {
      globalCalls++;
      return { supported: cfg.codec.startsWith("avc1."), config: cfg };
    },
  };
  try {
    resetVideoProbeCache();
    const first = await probeVideoDecoders();
    const callsAfterFirst = globalCalls;
    const second = await probeVideoDecoders();
    assert.equal(globalCalls, callsAfterFirst, "second probe must use cached result");
    assert.deepEqual(second, first);
  } finally {
    (globalThis as { VideoDecoder?: unknown }).VideoDecoder = prevVD;
    resetVideoProbeCache();
  }
});

test("RemoteVideoDecoder gates generations, handles stale async callbacks, and triggers first-frame timeout fallback", () => {
  mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  const prevVD = (globalThis as { VideoDecoder?: unknown }).VideoDecoder;
  const prevChunk = (globalThis as { EncodedVideoChunk?: unknown }).EncodedVideoChunk;

  class MockDecoder {
    static instances: MockDecoder[] = [];
    state = "unconfigured";
    decodeQueueSize = 0;
    configuredWith: VideoDecoderConfig | null = null;
    decodedCount = 0;
    closed = false;
    private init: { output: (f: VideoFrame) => void; error: (e: unknown) => void };
    constructor(init: { output: (f: VideoFrame) => void; error: (e: unknown) => void }) {
      this.init = init;
      MockDecoder.instances.push(this);
    }
    configure(cfg: VideoDecoderConfig) {
      this.configuredWith = cfg;
      this.state = "configured";
    }
    decode(_chunk: unknown) {
      this.decodedCount++;
    }
    close() {
      this.closed = true;
      this.state = "closed";
    }
    emitFrame(w: number, h: number, ts = 16667) {
      let frameClosed = false;
      this.init.output({
        displayWidth: w,
        displayHeight: h,
        timestamp: ts,
        close: () => { frameClosed = true; },
      } as unknown as VideoFrame);
      return frameClosed;
    }
    emitError() {
      this.init.error(new Error("decode fail"));
    }
  }
  class MockChunk {
    constructor(_init: unknown) {}
  }

  (globalThis as { VideoDecoder?: unknown }).VideoDecoder = MockDecoder;
  (globalThis as { EncodedVideoChunk?: unknown }).EncodedVideoChunk = MockChunk;

  try {
    let rendered = 0;
    const renderer: VideoRenderer = {
      render(f) { rendered++; f.close(); },
      reset() {},
    };
    const readies: VideoReady[] = [];
    const fallbacks: VideoFallback[] = [];
    const dec = new RemoteVideoDecoder({
      renderer,
      firstFrameTimeoutMs: 1500,
      onRequestKeyframe() {},
      onVideoReady: r => readies.push(r),
      onVideoFallback: fb => fallbacks.push(fb),
    });

    const hevcFrame = new Uint8Array(fs.readFileSync(path.join(TESTDATA_DIR, "video_v2_hevc_videotoolbox_key.bin")));
    const cfg7: VideoConfig = {
      generation: 7, codec: "hevc", codec_id: CODEC_ID.hevc, profile: "main",
      width: 640, height: 360, fps: 60, bitrate: 3_000_000, bit_depth: 8, chroma: "420", low_latency: true,
    };
    dec.applyConfig(cfg7);
    dec.decodeV2(hevcFrame);
    assert.equal(MockDecoder.instances.length, 1);
    const hevcDec = MockDecoder.instances[0];
    assert.ok(hevcDec.configuredWith?.codec.startsWith("hvc1."), "configured with hvc1.*");
    assert.equal(hevcDec.configuredWith?.codedWidth, 640, "must pass codedWidth so Windows WebView2 HEVC does not default to 1280x720");
    assert.equal(hevcDec.configuredWith?.codedHeight, 360, "must pass codedHeight so Windows WebView2 HEVC does not default to 1280x720");
    assert.equal(hevcDec.configuredWith?.displayAspectWidth, 640);
    assert.equal(hevcDec.configuredWith?.displayAspectHeight, 360);
    assert.equal(hevcDec.decodedCount, 1);

    // No frame emitted within 1500ms -> triggers first_frame_timeout fallback for gen=7.
    mock.timers.tick(1600);
    assert.equal(fallbacks.length, 1);
    assert.deepEqual(fallbacks[0], {
      generation: 7, failed_codec: "hevc", reason: "first_frame_timeout", retryable: true,
    });

    // Switch to gen=8 H.264; stale frame from gen=7 and stale async callback from hevcDec MUST be ignored.
    const cfg8: VideoConfig = {
      generation: 8, codec: "h264", codec_id: CODEC_ID.h264, profile: "main",
      width: 640, height: 360, fps: 60, bitrate: 3_000_000, bit_depth: 8, chroma: "420", low_latency: true,
    };
    dec.applyConfig(cfg8);
    // Feed stale gen=7 HEVC frame -> ignored (no new decoder created).
    dec.decodeV2(hevcFrame);
    assert.equal(MockDecoder.instances.length, 1);
    // Stale async output from old hevcDec -> frame is closed, NOT rendered, no VideoReady.
    const staleClosed = hevcDec.emitFrame(640, 360);
    assert.equal(staleClosed, true, "stale VideoFrame must be closed to avoid GPU leak");
    assert.equal(rendered, 0);
    assert.equal(readies.length, 0);
    // Stale error callback from old hevcDec -> must NOT trigger fallback for gen=8.
    hevcDec.emitError();
    assert.equal(fallbacks.length, 1);

    // Valid gen=8 H.264 keyframe -> configures H.264 decoder, renders, emits VideoReady(gen=8).
    const h264Frame = new Uint8Array(fs.readFileSync(path.join(TESTDATA_DIR, "video_v2_h264_gen1_key.bin")));
    const h264Gen8 = h264Frame.slice();
    new DataView(h264Gen8.buffer).setUint32(20, 8);
    dec.decodeV2(h264Gen8);
    assert.equal(MockDecoder.instances.length, 2);
    const h264Dec = MockDecoder.instances[1];
    assert.ok(h264Dec.configuredWith?.codec.startsWith("avc1."));
    h264Dec.emitFrame(640, 360, 16667);
    assert.equal(rendered, 1);
    assert.equal(readies.length, 1);
    assert.equal(readies[0].generation, 8);
    assert.equal(readies[0].codec, "h264");

    dec.close();
  } finally {
    mock.timers.reset();
    (globalThis as { VideoDecoder?: unknown }).VideoDecoder = prevVD;
    (globalThis as { EncodedVideoChunk?: unknown }).EncodedVideoChunk = prevChunk;
  }
});

test("MacSession V2 handshake advertises video_protocol [1,2] and sends TypeVideoCapabilities without premature keyframe", async () => {
  const prevWS = (globalThis as { WebSocket?: unknown }).WebSocket;
  class FakeWS {
    static last: FakeWS | null = null;
    binaryType = "";
    readyState = 1;
    onopen: (() => void) | null = null;
    onmessage: ((ev: { data: ArrayBuffer }) => void) | null = null;
    onclose: ((ev: { code: number }) => void) | null = null;
    onerror: (() => void) | null = null;
    sent: unknown[] = [];
    constructor(_url: string) { FakeWS.last = this; }
    send(d: unknown) { this.sent.push(d); }
    close() {}
    frame(type: number, body?: unknown) {
      const bytes = encodeFrame(type, body === undefined ? new Uint8Array(0) : new TextEncoder().encode(JSON.stringify(body)));
      this.onmessage?.({ data: bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer });
    }
  }
  (globalThis as { WebSocket?: unknown }).WebSocket = Object.assign(FakeWS, { OPEN: 1 });
  const flush = () => new Promise(r => setImmediate(r));

  try {
    const s = new MacSession({
      onState() {},
      canvas: () => null,
      token: async () => "tok",
      url: "ws://127.0.0.1:7400/v1/mac-remote/connect",
      peer: "100.64.0.38",
      name: "Mac",
      videoProbeCheck: async cfg => ({ supported: cfg.codec.startsWith("hvc1.") || cfg.codec.startsWith("avc1."), config: cfg }),
    });
    void s.connect();
    await flush();
    const ws = FakeWS.last!;
    ws.onopen?.();
    const first = JSON.parse(ws.sent[0] as string);
    assert.deepEqual(first.video_protocol, [1, 2]);

    ws.frame(T.ready, { version: 1, displays: [], video_protocol: 2, video_codecs: ["hevc", "h264"] });
    await flush();
    await flush();

    const sentFrames = ws.sent
      .filter((x): x is Uint8Array => x instanceof Uint8Array)
      .map(b => decodeFrame(b)!)
      .filter(Boolean);
    assert.equal(sentFrames.some(f => f.type === T.keyframe), false, "V2 handshake must not send premature TypeKeyframe");
    const capsFrame = sentFrames.find(f => f.type === T.videoCapabilities);
    assert.ok(capsFrame, "must send TypeVideoCapabilities (20) after Ready(video_protocol=2)");
    const capsBody = JSON.parse(new TextDecoder().decode(capsFrame.payload));
    assert.equal(capsBody.version, 2);
    assert.equal(capsBody.preference, "auto");
    assert.deepEqual(capsBody.decoders.map((d: { codec: string }) => d.codec), ["hevc", "h264"]);

    // AV1 unsupported on both controller and host -> rejected with reason "both", no frame sent.
    assert.deepEqual(s.setVideoPreference("av1"), { ok: false, reason: "both" });
    // Simulate host supporting av1 while controller does not -> reason "controller".
    s.hostVideoCodecs = ["hevc", "h264", "av1"];
    assert.deepEqual(s.setVideoPreference("av1"), { ok: false, reason: "controller" });
    // Simulate controller supporting av1 while host does not -> reason "host".
    s.hostVideoCodecs = ["hevc", "h264"];
    s.controllerVideoCodecs = ["hevc", "h264", "av1"];
    assert.deepEqual(s.setVideoPreference("av1"), { ok: false, reason: "host" });

    // Manual codec switch to mutually supported h264 hot-sends a new TypeVideoCapabilities.
    assert.deepEqual(s.setVideoPreference("h264"), { ok: true });
    await flush();
    await flush();
    const allCaps = ws.sent
      .filter((x): x is Uint8Array => x instanceof Uint8Array)
      .map(b => decodeFrame(b)!)
      .filter(f => f && f.type === T.videoCapabilities)
      .map(f => JSON.parse(new TextDecoder().decode(f.payload)));
    assert.equal(allCaps.length, 2);
    assert.equal(allCaps[1].preference, "h264");

    const logs = s.getDiagnosticLogs();
    assert.ok(logs.some(l => l.includes("recv ready proto=v2")), "logs must record ready");
    assert.ok(logs.some(l => l.includes("user video preference -> h264")), "logs must record preference change");
    s.clearDiagnosticLogs();
    assert.equal(s.getDiagnosticLogs().length, 0);

    // Clipboard PNG image sync: ignored unless ready advertised clipboard_image, deduplicated by hash.
    const pngSample = new Uint8Array([
      0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
      0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
      0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
    ]);
    assert.equal(s.offerClipboardImage(pngSample), false, "must not send image when clipboard_image is false");
    s.clipboardImageOk = true;
    assert.equal(s.offerClipboardImage(pngSample), true, "sends valid PNG when clipboard_image is true");
    assert.equal(s.offerClipboardImage(pngSample), false, "deduplicates identical PNG");
    const imgFrames = ws.sent
      .filter((x): x is Uint8Array => x instanceof Uint8Array)
      .map(b => decodeFrame(b)!)
      .filter(f => f && f.type === T.clipboardImage);
    assert.equal(imgFrames.length, 1);
    assert.deepEqual(imgFrames[0].payload, pngSample);
    s.disconnect();
  } finally {
    (globalThis as { WebSocket?: unknown }).WebSocket = prevWS;
  }
});
