package video

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestFrameLimitsAndDirection(t *testing.T) {
	// Controller -> Daemon allowed types
	wantCtl := map[byte]int{
		TypeVideoCapabilities: MaxCapabilitiesBytes,
		TypeVideoReady:        MaxReadyBytes,
		TypeVideoFallback:     MaxFallbackBytes,
		TypeVideoFeedback:     MaxFeedbackBytes,
		TypeVideoSelect:       -1, // MUST be rejected from controller
		TypeVideoConfig:       -1,
		TypeVideoV2:           -1,
	}
	for typ, want := range wantCtl {
		got, handled := ControllerLimit(typ)
		if !handled || got != want {
			t.Errorf("ControllerLimit(%d) = (%d, %v), want (%d, true)", typ, got, handled, want)
		}
	}
	if _, handled := ControllerLimit(1); handled {
		t.Errorf("ControllerLimit(1) unexpectedly handled")
	}

	// Capture -> Daemon allowed types
	wantCap := map[byte]int{
		TypeVideoConfig:       MaxConfigBytes,
		TypeVideoV2:           MaxVideoV2Bytes,
		TypeVideoCapabilities: -1,
		TypeVideoReady:        -1,
		TypeVideoFallback:     -1,
		TypeVideoFeedback:     -1,
		TypeVideoSelect:       -1,
	}
	for typ, want := range wantCap {
		got, handled := CaptureLimit(typ)
		if !handled || got != want {
			t.Errorf("CaptureLimit(%d) = (%d, %v), want (%d, true)", typ, got, handled, want)
		}
	}
}

func TestV1AndV2HeadersExactBytesAndValidation(t *testing.T) {
	h1 := V1Header{DisplayID: 0x01020304, Sequence: 0x05060708, PTSUs: 0x0102030405060708, Flags: FlagKeyframe}
	raw1, err := EncodeV1Frame(h1, []byte{0xaa, 0xbb})
	if err != nil {
		t.Fatalf("EncodeV1Frame: %v", err)
	}
	if len(raw1) != V1HeaderSize+2 {
		t.Fatalf("len(raw1) = %d, want %d", len(raw1), V1HeaderSize+2)
	}
	got1, data1, err := DecodeV1Frame(raw1)
	if err != nil {
		t.Fatalf("DecodeV1Frame: %v", err)
	}
	if got1 != h1 || !got1.Keyframe() || !bytes.Equal(data1, []byte{0xaa, 0xbb}) {
		t.Fatalf("DecodeV1Frame mismatch: got=%+v data=%x", got1, data1)
	}

	h2 := V2Header{
		DisplayID:  0x11223344,
		Sequence:   0x55667788,
		PTSUs:      0x0102030405060708,
		Flags:      FlagKeyframe,
		CodecID:    CodecIDHEVC,
		Reserved:   0,
		Generation: 0x10203040,
	}
	raw2, err := EncodeV2Frame(h2, []byte{0xde, 0xad})
	if err != nil {
		t.Fatalf("EncodeV2Frame: %v", err)
	}
	if len(raw2) != V2HeaderSize+2 {
		t.Fatalf("len(raw2) = %d, want %d", len(raw2), V2HeaderSize+2)
	}
	// Verify exact byte offsets:
	// 16: flags, 17: codec_id, 18..19: reserved(0), 20..23: generation BE
	if raw2[16] != 0x01 || raw2[17] != CodecIDHEVC || raw2[18] != 0 || raw2[19] != 0 {
		t.Fatalf("unexpected header bytes 16..19: %x", raw2[16:20])
	}
	if !bytes.Equal(raw2[20:24], []byte{0x10, 0x20, 0x30, 0x40}) {
		t.Fatalf("unexpected generation bytes 20..23: %x", raw2[20:24])
	}
	got2, data2, err := DecodeV2Frame(raw2)
	if err != nil {
		t.Fatalf("DecodeV2Frame: %v", err)
	}
	if got2 != h2 || got2.Codec() != CodecHEVC || !bytes.Equal(data2, []byte{0xde, 0xad}) {
		t.Fatalf("DecodeV2Frame mismatch: got=%+v data=%x", got2, data2)
	}

	// Negative header checks
	if _, _, err := DecodeV2Frame(raw2[:23]); !errors.Is(err, ErrShortFrame) {
		t.Errorf("short V2 frame err = %v, want ErrShortFrame", err)
	}
	badFlags := slices.Clone(raw2)
	badFlags[16] = 0x03 // bit 1 must be zero
	if _, _, err := DecodeV2Frame(badFlags); !errors.Is(err, ErrInvalidFlags) {
		t.Errorf("non-zero upper flags err = %v, want ErrInvalidFlags", err)
	}
	badCodec := slices.Clone(raw2)
	badCodec[17] = 0 // unknown codec
	if _, _, err := DecodeV2Frame(badCodec); !errors.Is(err, ErrInvalidCodecID) {
		t.Errorf("codec_id=0 err = %v, want ErrInvalidCodecID", err)
	}
	badReserved := slices.Clone(raw2)
	badReserved[18] = 1
	if _, _, err := DecodeV2Frame(badReserved); !errors.Is(err, ErrInvalidReserved) {
		t.Errorf("reserved!=0 err = %v, want ErrInvalidReserved", err)
	}
	badGen := slices.Clone(raw2)
	badGen[20], badGen[21], badGen[22], badGen[23] = 0, 0, 0, 0
	if _, _, err := DecodeV2Frame(badGen); !errors.Is(err, ErrInvalidGen) {
		t.Errorf("generation=0 err = %v, want ErrInvalidGen", err)
	}
}

func TestGoldenFixtures(t *testing.T) {
	dir := filepath.Join("testdata")
	rawManifest, err := os.ReadFile(filepath.Join(dir, "golden_manifest.json"))
	if err != nil {
		t.Fatalf("read golden_manifest.json: %v", err)
	}
	var manifest struct {
		Version      int `json:"version"`
		BinaryFrames []struct {
			File       string `json:"file"`
			FrameType  byte   `json:"frame_type"`
			HeaderSize int    `json:"header_size"`
			DisplayID  uint32 `json:"display_id"`
			Sequence   uint32 `json:"sequence"`
			PTSUs      uint64 `json:"pts_us"`
			Flags      uint8  `json:"flags"`
			Keyframe   bool   `json:"keyframe"`
			Codec      string `json:"codec"`
			CodecID    uint8  `json:"codec_id"`
			Reserved   uint16 `json:"reserved"`
			Generation uint32 `json:"generation"`
			PayloadLen int    `json:"payload_len"`
		} `json:"binary_frames"`
		JSONFrames []struct {
			File      string `json:"file"`
			FrameType byte   `json:"frame_type"`
		} `json:"json_frames"`
	}
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}

	for _, bf := range manifest.BinaryFrames {
		raw, err := os.ReadFile(filepath.Join(dir, bf.File))
		if err != nil {
			t.Fatalf("read %s: %v", bf.File, err)
		}
		if len(raw) != bf.HeaderSize+bf.PayloadLen {
			t.Fatalf("%s: len=%d, want %d", bf.File, len(raw), bf.HeaderSize+bf.PayloadLen)
		}
		switch bf.FrameType {
		case 103:
			h, payload, err := DecodeV1Frame(raw)
			if err != nil {
				t.Fatalf("%s: DecodeV1Frame: %v", bf.File, err)
			}
			if h.DisplayID != bf.DisplayID || h.Sequence != bf.Sequence || h.PTSUs != bf.PTSUs || h.Flags != bf.Flags || h.Keyframe() != bf.Keyframe {
				t.Fatalf("%s: V1 header mismatch: %+v", bf.File, h)
			}
			re, err := EncodeV1Frame(h, payload)
			if err != nil || !bytes.Equal(re, raw) {
				t.Fatalf("%s: V1 round-trip mismatch", bf.File)
			}
		case TypeVideoV2:
			h, payload, err := DecodeV2Frame(raw)
			if err != nil {
				t.Fatalf("%s: DecodeV2Frame: %v", bf.File, err)
			}
			if h.DisplayID != bf.DisplayID || h.Sequence != bf.Sequence || h.PTSUs != bf.PTSUs ||
				h.Flags != bf.Flags || h.Keyframe() != bf.Keyframe || h.CodecID != bf.CodecID ||
				h.Codec() != bf.Codec || h.Reserved != bf.Reserved || h.Generation != bf.Generation {
				t.Fatalf("%s: V2 header mismatch: got=%+v", bf.File, h)
			}
			re, err := EncodeV2Frame(h, payload)
			if err != nil || !bytes.Equal(re, raw) {
				t.Fatalf("%s: V2 round-trip mismatch", bf.File)
			}
		default:
			t.Fatalf("%s: unexpected frame_type %d", bf.File, bf.FrameType)
		}
	}

	for _, jf := range manifest.JSONFrames {
		raw, err := os.ReadFile(filepath.Join(dir, jf.File))
		if err != nil {
			t.Fatalf("read %s: %v", jf.File, err)
		}
		switch jf.FrameType {
		case TypeVideoCapabilities:
			if _, err := ParseCapabilities(raw); err != nil {
				t.Fatalf("%s: ParseCapabilities: %v", jf.File, err)
			}
		case TypeVideoReady:
			if _, err := ParseReady(raw); err != nil {
				t.Fatalf("%s: ParseReady: %v", jf.File, err)
			}
		case TypeVideoFallback:
			if _, err := ParseFallback(raw); err != nil {
				t.Fatalf("%s: ParseFallback: %v", jf.File, err)
			}
		case TypeVideoFeedback:
			if _, err := ParseFeedback(raw); err != nil {
				t.Fatalf("%s: ParseFeedback: %v", jf.File, err)
			}
		case TypeVideoSelect:
			if _, err := ParseSelect(raw); err != nil {
				t.Fatalf("%s: ParseSelect: %v", jf.File, err)
			}
		case TypeVideoConfig:
			if _, err := ParseConfig(raw); err != nil {
				t.Fatalf("%s: ParseConfig: %v", jf.File, err)
			}
		default:
			t.Fatalf("%s: unexpected json frame_type %d", jf.File, jf.FrameType)
		}
	}
}

func TestSchemaValidationBounds(t *testing.T) {
	// Payload size limit exceeded
	oversized := bytes.Repeat([]byte(" "), MaxCapabilitiesBytes+1)
	if _, err := ParseCapabilities(oversized); !errors.Is(err, ErrPayloadTooLarge) {
		t.Errorf("oversized capabilities err = %v, want ErrPayloadTooLarge", err)
	}

	// Too many decoders (> 8)
	baseDec := CodecCapability{
		Codec: CodecH264, Profiles: []string{ProfileMain}, BitDepths: []int{8},
		Chroma: []string{Chroma420}, Acceleration: AccelHardware, LowLatency: true,
		Modes: []Mode{{Width: 1920, Height: 1080, FPS: 60}},
	}
	tooManyDecs := Capabilities{
		Version: ProtocolV2, FrameVersions: []int{1, 2}, Preference: PrefAuto,
		Decoders: slices.Repeat([]CodecCapability{baseDec}, MaxDecoders+1),
	}
	if err := tooManyDecs.Validate(); !errors.Is(err, ErrInvalidSchema) {
		t.Errorf("9 decoders err = %v, want ErrInvalidSchema", err)
	}

	// Too many modes (> 16)
	badModes := baseDec
	badModes.Modes = slices.Repeat([]Mode{{Width: 1920, Height: 1080, FPS: 60}}, MaxModes+1)
	if err := badModes.Validate(); !errors.Is(err, ErrInvalidSchema) {
		t.Errorf("17 modes err = %v, want ErrInvalidSchema", err)
	}

	// Mode bounds
	for _, m := range []Mode{
		{Width: 63, Height: 1080, FPS: 60},
		{Width: 16385, Height: 1080, FPS: 60},
		{Width: 1920, Height: 1080, FPS: 0},
		{Width: 1920, Height: 1080, FPS: 241},
	} {
		if err := m.Validate(); !errors.Is(err, ErrInvalidSchema) {
			t.Errorf("Mode%+v Validate = %v, want ErrInvalidSchema", m, err)
		}
	}

	// Invalid profile for HEVC (Phase 1 only allows main)
	badHEVC := baseDec
	badHEVC.Codec = CodecHEVC
	badHEVC.Profiles = []string{ProfileHigh}
	if err := badHEVC.Validate(); !errors.Is(err, ErrInvalidSchema) {
		t.Errorf("HEVC high profile err = %v, want ErrInvalidSchema", err)
	}

	// Config codec_id mismatch
	badCfg := Config{
		Generation: 1, Codec: CodecHEVC, CodecID: CodecIDH264, Profile: ProfileMain,
		Width: 1920, Height: 1080, FPS: 60, Bitrate: 5_000_000, BitDepth: 8, Chroma: Chroma420,
	}
	if err := badCfg.Validate(); !errors.Is(err, ErrInvalidSchema) {
		t.Errorf("Config codec_id mismatch err = %v, want ErrInvalidSchema", err)
	}

	// Invalid fallback reason
	badFB := Fallback{Generation: 1, FailedCodec: CodecHEVC, Reason: "random_error", Retryable: true}
	if err := badFB.Validate(); !errors.Is(err, ErrInvalidSchema) {
		t.Errorf("unknown fallback reason err = %v, want ErrInvalidSchema", err)
	}
}

func TestPolicyAndProtocolNegotiation(t *testing.T) {
	t.Setenv(EnvAllowedCodecs, "hevc,av1")
	p := PolicyFromEnv()
	if p.Allows(CodecH264) || !p.Allows(CodecHEVC) || !p.Allows(CodecAV1) {
		t.Fatalf("unexpected policy from env: %+v", p)
	}
	if vers := p.ProtocolVersions(true); !slices.Equal(vers, []int{ProtocolV2}) {
		t.Fatalf("ProtocolVersions(true) with H.264 disabled = %v, want [2]", vers)
	}
	// Controller with H.264 disabled ([2]) vs legacy V1 host (nil -> [1]) must NOT negotiate V1.
	if got := NegotiateProtocol([]int{ProtocolV2}, nil); got != 0 {
		t.Fatalf("NegotiateProtocol([2], legacy) = %d, want 0", got)
	}
	// Legacy controller (nil -> [1]) vs V2 host with H.264 allowed ([1, 2]) negotiates V1.
	if got := NegotiateProtocol(nil, []int{ProtocolV1, ProtocolV2}); got != ProtocolV1 {
		t.Fatalf("NegotiateProtocol(legacy, [1,2]) = %d, want 1", got)
	}
	// Both support V2 -> negotiates V2.
	if got := NegotiateProtocol([]int{ProtocolV1, ProtocolV2}, []int{ProtocolV1, ProtocolV2}); got != ProtocolV2 {
		t.Fatalf("NegotiateProtocol([1,2], [1,2]) = %d, want 2", got)
	}

	// Unknown / empty env never fails open.
	t.Setenv(EnvAllowedCodecs, "vp9,unknown")
	if PolicyFromEnv().AnyAllowed() {
		t.Fatalf("unknown tokens must not fail open")
	}
	t.Setenv(EnvAllowedCodecs, "none")
	if PolicyFromEnv().AnyAllowed() {
		t.Fatalf("none must disable all codecs")
	}
}

func TestSelectorAutoPreferenceModesAndFallback(t *testing.T) {
	macEncoders := []CodecCapability{
		{
			Codec: CodecHEVC, Profiles: []string{ProfileMain}, BitDepths: []int{8}, Chroma: []string{Chroma420},
			Acceleration: AccelHardware, LowLatency: true,
			Modes: []Mode{{Width: 3840, Height: 2160, FPS: 30}, {Width: 2560, Height: 1440, FPS: 60}, {Width: 1920, Height: 1080, FPS: 120}},
		},
		{
			Codec: CodecH264, Profiles: []string{ProfileMain}, BitDepths: []int{8}, Chroma: []string{Chroma420},
			Acceleration: AccelHardware, LowLatency: true,
			Modes: []Mode{{Width: 3840, Height: 2160, FPS: 30}, {Width: 2560, Height: 1440, FPS: 60}, {Width: 1920, Height: 1080, FPS: 120}},
		},
	}
	ctlCaps := Capabilities{
		Version: ProtocolV2, FrameVersions: []int{1, 2}, Preference: PrefAuto,
		Decoders: []CodecCapability{
			{
				Codec: CodecHEVC, Profiles: []string{ProfileMain}, BitDepths: []int{8}, Chroma: []string{Chroma420},
				Acceleration: AccelHardware, LowLatency: true,
				Modes: []Mode{{Width: 3840, Height: 2160, FPS: 30}, {Width: 2560, Height: 1440, FPS: 60}},
			},
			{
				Codec: CodecH264, Profiles: []string{ProfileMain, ProfileHigh}, BitDepths: []int{8}, Chroma: []string{Chroma420},
				Acceleration: AccelHardware, LowLatency: true,
				Modes: []Mode{{Width: 3840, Height: 2160, FPS: 30}, {Width: 2560, Height: 1440, FPS: 60}},
			},
		},
	}

	// 1. Auto mode picks HEVC hardware over H.264 hardware.
	sel := NewSelector(DefaultPolicy(), macEncoders, ctlCaps, Target{Width: 2560, Height: 1440, FPS: 60})
	ch, err := sel.Select()
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if ch.Codec != CodecHEVC || ch.Profile != ProfileMain || ch.Width != 2560 || ch.Height != 1440 || ch.FPS != 60 || ch.Reduced {
		t.Fatalf("unexpected auto choice: %+v", ch)
	}

	// 2. Stale or future fallback generation is ignored.
	if _, err := sel.HandleFallback(Fallback{
		Generation: 1, FailedCodec: CodecHEVC, Reason: ReasonFirstFrameTimeout, Retryable: true,
	}, 2); !errors.Is(err, ErrStaleGeneration) {
		t.Fatalf("stale fallback err = %v, want ErrStaleGeneration", err)
	}
	if _, err := sel.HandleFallback(Fallback{
		Generation: 3, FailedCodec: CodecHEVC, Reason: ReasonFirstFrameTimeout, Retryable: true,
	}, 2); !errors.Is(err, ErrStaleGeneration) {
		t.Fatalf("future fallback err = %v, want ErrStaleGeneration", err)
	}

	// 3. Active fallback on HEVC excludes HEVC and switches to H.264.
	next, err := sel.HandleFallback(Fallback{
		Generation: 2, FailedCodec: CodecHEVC, Reason: ReasonFirstFrameTimeout, Retryable: true,
	}, 2)
	if err != nil {
		t.Fatalf("HandleFallback HEVC->H264: %v", err)
	}
	if next.Codec != CodecH264 {
		t.Fatalf("fallback choice = %s, want h264", next.Codec)
	}

	// 4. Policy disabling H.264 MUST NOT be bypassed by manual preference or fallback.
	onlyHEVC := PolicyFromAllowed(CodecHEVC)
	prefH264 := ctlCaps
	prefH264.Preference = PrefH264
	selPolicy := NewSelector(onlyHEVC, macEncoders, prefH264, Target{Width: 1920, Height: 1080, FPS: 60})
	ch, err = selPolicy.Select()
	if err != nil || ch.Codec != CodecHEVC {
		t.Fatalf("policy must override H.264 preference: got (%+v, %v)", ch, err)
	}
	// If HEVC also fails while H.264 is disabled, fallback MUST NOT select H.264.
	if _, err := selPolicy.HandleFallback(Fallback{
		Generation: 1, FailedCodec: CodecHEVC, Reason: ReasonDecodeError, Retryable: true,
	}, 1); !errors.Is(err, ErrNoCommonCodec) && !errors.Is(err, ErrDisallowedByPolicy) {
		t.Fatalf("fallback with H.264 disabled should fail, got err=%v", err)
	}

	// 5. Mode non-mixing: 4K@30 + 1080p@60 MUST NOT satisfy 4K@60 unreduced.
	nonMixEnc := []CodecCapability{{
		Codec: CodecHEVC, Profiles: []string{ProfileMain}, BitDepths: []int{8}, Chroma: []string{Chroma420},
		Acceleration: AccelHardware, LowLatency: true,
		Modes: []Mode{{Width: 3840, Height: 2160, FPS: 30}, {Width: 1920, Height: 1080, FPS: 60}},
	}}
	nonMixCaps := Capabilities{
		Version: ProtocolV2, FrameVersions: []int{2}, Preference: PrefAuto,
		Decoders: nonMixEnc,
	}
	selMix := NewSelector(DefaultPolicy(), nonMixEnc, nonMixCaps, Target{Width: 3840, Height: 2160, FPS: 60})
	chMix, err := selMix.Select()
	if err != nil {
		t.Fatalf("non-mixing Select: %v", err)
	}
	if !chMix.Reduced || (chMix.Width == 3840 && chMix.FPS == 60) {
		t.Fatalf("4K@30 + 1080p@60 must NOT mix into 4K@60: got %+v", chMix)
	}

	// 6. AV1 hardware-only requirement in auto mode; software AV1 decode rejected by default.
	av1Enc := []CodecCapability{{
		Codec: CodecAV1, Profiles: []string{ProfileMain}, BitDepths: []int{8}, Chroma: []string{Chroma420},
		Acceleration: AccelHardware, LowLatency: true,
		Modes: []Mode{{Width: 1920, Height: 1080, FPS: 60}},
	}}
	av1SwDec := Capabilities{
		Version: ProtocolV2, FrameVersions: []int{2}, Preference: PrefAuto,
		Decoders: []CodecCapability{{
			Codec: CodecAV1, Profiles: []string{ProfileMain}, BitDepths: []int{8}, Chroma: []string{Chroma420},
			Acceleration: AccelSoftware, LowLatency: false,
			Modes: []Mode{{Width: 1920, Height: 1080, FPS: 60}},
		}},
	}
	if _, err := NewSelector(DefaultPolicy(), av1Enc, av1SwDec, Target{Width: 1920, Height: 1080, FPS: 60}).Select(); !errors.Is(err, ErrNoCommonCodec) {
		t.Fatalf("AV1 software decode should be rejected by default, got err=%v", err)
	}
	// Hardware AV1 on both sides with PreferAV1Auto selects AV1 ahead of HEVC.
	winEnc := append(slices.Clone(macEncoders), av1Enc...)
	av1HwCaps := ctlCaps
	av1HwCaps.Decoders = append(slices.Clone(ctlCaps.Decoders), av1Enc...)
	chAV1, err := NewSelector(DefaultPolicy(), winEnc, av1HwCaps, Target{Width: 1920, Height: 1080, FPS: 60, PreferAV1Auto: true}).Select()
	if err != nil || chAV1.Codec != CodecAV1 {
		t.Fatalf("PreferAV1Auto with HW AV1 both sides got (%+v, %v), want av1", chAV1, err)
	}

	// 7. Transient busy error retries once before excluding codec.
	selBusy := NewSelector(DefaultPolicy(), macEncoders, ctlCaps, Target{Width: 1920, Height: 1080, FPS: 60})
	ch1, err := selBusy.HandleFallback(Fallback{Generation: 1, FailedCodec: CodecHEVC, Reason: ReasonEncoderBusy, Retryable: true}, 1)
	if err != nil || ch1.Codec != CodecHEVC {
		t.Fatalf("first transient busy should retry hevc once, got (%+v, %v)", ch1, err)
	}
	ch2, err := selBusy.HandleFallback(Fallback{Generation: 2, FailedCodec: CodecHEVC, Reason: ReasonEncoderBusy, Retryable: true}, 2)
	if err != nil || ch2.Codec != CodecH264 {
		t.Fatalf("second transient busy should exclude hevc and pick h264, got (%+v, %v)", ch2, err)
	}

	// 8. Allowed explicit preference is honored over auto priority.
	prefH264Allowed := ctlCaps
	prefH264Allowed.Preference = PrefH264
	chPref, err := NewSelector(DefaultPolicy(), macEncoders, prefH264Allowed, Target{Width: 2560, Height: 1440, FPS: 60}).Select()
	if err != nil || chPref.Codec != CodecH264 {
		t.Fatalf("allowed preference h264 got (%+v, %v), want h264", chPref, err)
	}

	// 9. Exhausting MaxFallbacks returns ErrFallbackExhausted.
	selLimit := NewSelector(DefaultPolicy(), macEncoders, ctlCaps, Target{Width: 1920, Height: 1080, FPS: 60})
	selLimit.MaxFallbacks = 1
	if _, err := selLimit.HandleFallback(Fallback{Generation: 1, FailedCodec: CodecHEVC, Reason: ReasonFirstFrameTimeout, Retryable: true}, 1); err != nil {
		t.Fatalf("first fallback err = %v", err)
	}
	if _, err := selLimit.HandleFallback(Fallback{Generation: 2, FailedCodec: CodecH264, Reason: ReasonDecodeError, Retryable: true}, 2); !errors.Is(err, ErrFallbackExhausted) {
		t.Fatalf("second fallback past MaxFallbacks err = %v, want ErrFallbackExhausted", err)
	}
}
