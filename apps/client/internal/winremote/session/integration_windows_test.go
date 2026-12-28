//go:build windows

package session

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/remote/video"
	"golang.org/x/sys/windows"
)

func TestQuerySessionLockedRealConsole(t *testing.T) {
	sid := windows.WTSGetActiveConsoleSessionId()
	if sid == 0xFFFFFFFF {
		t.Skip("no active console session")
	}
	st, err := QuerySessionLockState(sid)
	if err != nil {
		t.Fatalf("QuerySessionLockState(console session %d) failed: %v", sid, err)
	}
	t.Logf("Active console session %d state=%s safeToRelease=%v", sid, st, st.IsSafeToReleaseShield())
}

// openSyntheticAgent starts a session between the Go Manager,
// real Windows Named Pipe IPC (winio.ListenPipe <-> Rust FILE_FLAG_OVERLAPPED), and
// the real calabi-win-remote-host.exe encoding on real hardware (HEVC -> in-place bitrate ->
// hot fallback to H.264 with monotonic generation).
// Set CALABI_WIN_REMOTE_E2E_EXE to the path of calabi-win-remote-host.exe to enable.
func openSyntheticAgent(t *testing.T, more ...string) net.Conn {
	t.Helper()
	exe := os.Getenv("CALABI_WIN_REMOTE_E2E_EXE")
	if exe == "" {
		t.Skip("CALABI_WIN_REMOTE_E2E_EXE not set; skipping real Go+Rust Named Pipe E2E")
	}

	starter := &NamedPipeAgentStarter{
		ExePath:           exe,
		UseConsoleSession: false,
		ExtraArgs:         append([]string{"--synthetic", "--width", "1280", "--height", "720"}, more...),
	}

	_, addr := startTestManager(t, Deps{
		Agent:        starter,
		StartTimeout: 10 * time.Second,
	})

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	// 1. Hello (v2, privacy=false, video_protocol=[1,2])
	privacyOff := false
	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "e2e-controller",
		"privacy":        privacyOff,
		"video_protocol": []int{1, 2},
	}).Encode())

	readyF := readFrameTimeout(t, conn, controllerReadLimit)
	if readyF.Type != TypeReady {
		t.Fatalf("expected TypeReady, got %d (%s)", readyF.Type, string(readyF.Payload))
	}
	var ready struct {
		OS            string   `json:"os"`
		VideoProtocol int      `json:"video_protocol"`
		VideoCodecs   []string `json:"video_codecs"`
	}
	if err := json.Unmarshal(readyF.Payload, &ready); err != nil {
		t.Fatalf("unmarshal ready: %v", err)
	}
	if ready.OS != "windows" || ready.VideoProtocol != 2 || len(ready.VideoCodecs) == 0 {
		t.Fatalf("unexpected ready: %+v", ready)
	}
	t.Logf("E2E Ready: os=%s video_protocol=%d video_codecs=%v", ready.OS, ready.VideoProtocol, ready.VideoCodecs)

	return conn
}

func TestRealGoRustUpgradeAndManualSwitch(t *testing.T) {
	conn := openSyntheticAgent(t)
	send := func(f Frame) {
		t.Helper()
		if _, err := conn.Write(f.Encode()); err != nil {
			t.Fatal(err)
		}
	}
	awaitKey := func(gen uint32, codec string, width, height, fps int) {
		t.Helper()
		configured := false
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			f := readFrameTimeout(t, conn, controllerReadLimit)
			switch f.Type {
			case TypeVideoConfig:
				cfg, err := video.ParseConfig(f.Payload)
				if err != nil || cfg.Generation != gen || cfg.Codec != codec || cfg.FPS != fps ||
					cfg.Width != width || cfg.Height != height {
					t.Fatalf("unexpected configuration %s: %v", f.Payload, err)
				}
				configured = true
			case TypeVideoV2:
				h, data, err := video.DecodeV2Frame(f.Payload)
				if err != nil {
					t.Fatal(err)
				}
				if h.Generation < gen {
					continue
				}
				if !configured || h.Generation != gen || h.CodecID != video.CodecID(codec) || !h.Keyframe() || len(data) == 0 {
					t.Fatalf("generation %d did not start with the requested keyframe: %+v", gen, h)
				}
				return
			case TypeError, TypeEnd:
				t.Fatalf("unexpected host response: %s", f.Payload)
			}
		}
		t.Fatalf("timeout waiting for generation %d", gen)
	}
	send(JSONFrame(TypeConfig, map[string]int{"fps": 30, "max_edge": 960}))
	send(JSONFrame(TypeVideoCapabilities, testControllerCaps(video.PrefAuto)))
	awaitKey(1, video.CodecHEVC, 960, 540, 30)
	send(JSONFrame(TypeConfig, map[string]int{"fps": 60, "max_edge": 1280}))
	awaitKey(2, video.CodecHEVC, 1280, 720, 60)
	send(JSONFrame(TypeVideoCapabilities, testControllerCaps(video.CodecH264)))
	awaitKey(3, video.CodecH264, 1280, 720, 60)
	send(Frame{Type: TypeBye})
}

func TestRealGoRustNamedPipeE2E(t *testing.T) {
	conn := openSyntheticAgent(t)
	// Negotiate with a 30 fps capability ceiling, then verify higher requested FPS cannot exceed it.
	caps30 := testControllerCaps(video.PrefAuto)
	for i := range caps30.Decoders {
		for j := range caps30.Decoders[i].Modes {
			caps30.Decoders[i].Modes[j].FPS = 30
		}
	}
	_, _ = conn.Write(JSONFrame(TypeConfig, map[string]int{"fps": 30}).Encode())
	// 2. Send VideoCapabilities (auto -> should pick HEVC on hardware that supports HEVC, capped at 30 fps)
	_, _ = conn.Write(JSONFrame(TypeVideoCapabilities, caps30).Encode())

	var gen1Cfg video.Config
	var gen1KeyBytes int
	gen1Frames := 0
	var prevPTS uint64
	for gen1Frames < 8 {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		switch f.Type {
		case TypePing, TypeStats, TypeDisplays:
			continue
		case TypeVideoConfig:
			cfg, err := video.ParseConfig(f.Payload)
			if err != nil {
				t.Fatalf("ParseConfig gen1: %v", err)
			}
			gen1Cfg = cfg
			t.Logf("E2E Gen1 VideoConfig: gen=%d codec=%s %dx%d@%d br=%d",
				cfg.Generation, cfg.Codec, cfg.Width, cfg.Height, cfg.FPS, cfg.Bitrate)
		case TypeVideoV2:
			hdr, data, err := video.DecodeV2Frame(f.Payload)
			if err != nil {
				t.Fatalf("DecodeV2Frame gen1: %v", err)
			}
			if hdr.Generation != gen1Cfg.Generation || hdr.CodecID != gen1Cfg.CodecID {
				t.Fatalf("gen1 frame mismatch: hdr=%+v cfg=%+v", hdr, gen1Cfg)
			}
			if gen1Frames == 0 {
				if !hdr.Keyframe() {
					t.Fatalf("first V2 frame must be keyframe: %+v", hdr)
				}
				gen1KeyBytes = len(data)
				_, _ = conn.Write(JSONFrame(TypeConfig, map[string]int{"fps": 120, "max_edge": 3840}).Encode())
			} else if hdr.PTSUs < prevPTS+33000 {
				t.Fatalf("30 fps limit bypassed: prev=%d current=%d", prevPTS, hdr.PTSUs)
			}
			prevPTS = hdr.PTSUs
			_, _ = conn.Write(Frame{Type: TypeKeyframe}.Encode())
			gen1Frames++
		case TypeError, TypeEnd:
			t.Fatalf("unexpected error/end during gen1: type=%d payload=%s", f.Type, string(f.Payload))
		}
	}
	if gen1Cfg.FPS != 30 || gen1Cfg.Generation != 1 || gen1KeyBytes < 1000 {
		t.Fatalf("invalid gen1 result: cfg=%+v keyBytes=%d", gen1Cfg, gen1KeyBytes)
	}

	// 3. In-place bitrate change via TypeConfig: generation MUST remain 1 (no new VideoConfig!).
	_, _ = conn.Write(JSONFrame(TypeConfig, map[string]int{"bitrate": 2_000_000}).Encode())
	gotAfterBitrate := 0
	for gotAfterBitrate < 2 {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		switch f.Type {
		case TypePing, TypeStats:
			continue
		case TypeVideoConfig:
			t.Fatalf("in-place bitrate change must NOT emit new TypeVideoConfig: %s", string(f.Payload))
		case TypeVideoV2:
			hdr, _, err := video.DecodeV2Frame(f.Payload)
			if err != nil {
				t.Fatalf("DecodeV2Frame post-bitrate: %v", err)
			}
			if hdr.Generation != 1 {
				t.Fatalf("in-place bitrate change bumped generation to %d", hdr.Generation)
			}
			gotAfterBitrate++
		}
	}

	// 4. Hot fallback (HEVC -> H.264) without disconnecting!
	if gen1Cfg.Codec == video.CodecHEVC {
		_, _ = conn.Write(JSONFrame(TypeVideoFallback, video.Fallback{
			Generation:  gen1Cfg.Generation,
			FailedCodec: video.CodecHEVC,
			Reason:      video.ReasonFirstFrameTimeout,
			Retryable:   true,
		}).Encode())

		var gen2Cfg video.Config
		gotGen2Key := false
		deadline := time.Now().Add(8 * time.Second)
		for !gotGen2Key && time.Now().Before(deadline) {
			f := readFrameTimeout(t, conn, controllerReadLimit)
			switch f.Type {
			case TypePing, TypeStats:
				continue
			case TypeVideoConfig:
				cfg, err := video.ParseConfig(f.Payload)
				if err != nil {
					t.Fatalf("ParseConfig gen2: %v", err)
				}
				gen2Cfg = cfg
				t.Logf("E2E Gen2 VideoConfig (after fallback): gen=%d codec=%s %dx%d@%d",
					cfg.Generation, cfg.Codec, cfg.Width, cfg.Height, cfg.FPS)
			case TypeVideoV2:
				hdr, data, err := video.DecodeV2Frame(f.Payload)
				if err != nil {
					t.Fatalf("DecodeV2Frame gen2: %v", err)
				}
				if gen2Cfg.Generation == 2 && hdr.Generation == 2 {
					if hdr.CodecID != video.CodecIDH264 || !hdr.Keyframe() || len(data) < 1000 {
						t.Fatalf("unexpected gen2 keyframe: hdr=%+v bytes=%d", hdr, len(data))
					}
					gotGen2Key = true
					t.Logf("E2E Gen2 H.264 Keyframe OK: seq=%d bytes=%d", hdr.Sequence, len(data))
				}
			}
		}
		if !gotGen2Key {
			t.Fatal("timed out waiting for gen=2 H.264 keyframe after hot fallback")
		}
	}

	// 5. Clean shutdown via TypeBye.
	_, _ = conn.Write(Frame{Type: TypeBye}.Encode())
}

// TestRealGoRust4KDownscaleGPU verifies real GPU ID3D11VideoProcessor scaling (3840x2160 -> 1920x1080)
// via max_edge=1920 without cropping or crashing on real hardware.
func TestRealGoRust4KDownscaleGPU(t *testing.T) {
	exe := os.Getenv("CALABI_WIN_REMOTE_E2E_EXE")
	if exe == "" {
		t.Skip("CALABI_WIN_REMOTE_E2E_EXE not set; skipping 4K GPU downscale E2E")
	}

	starter := &NamedPipeAgentStarter{
		ExePath:           exe,
		UseConsoleSession: false,
		ExtraArgs:         []string{"--synthetic", "--width", "3840", "--height", "2160"},
	}

	_, addr := startTestManager(t, Deps{
		Agent:        starter,
		StartTimeout: 10 * time.Second,
	})

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	privacyOff := false
	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "e2e-4k-downscale",
		"privacy":        privacyOff,
		"video_protocol": []int{1, 2},
	}).Encode())

	readyF := readFrameTimeout(t, conn, controllerReadLimit)
	if readyF.Type != TypeReady {
		t.Fatalf("expected TypeReady, got %d", readyF.Type)
	}
	var ready map[string]any
	_ = json.Unmarshal(readyF.Payload, &ready)
	if ready["audio"] != true || ready["files"] != false || ready["clipboard"] != false {
		t.Fatalf("expected audio=true and unimplemented clipboard/files=false, got: %v", ready)
	}

	// Do NOT send TypeConfig max_edge: controller only advertises 1920x1080 decode mode,
	// so daemon MUST respect negotiated choice (1920x1080) even on a 3840x2160 desktop!
	_, _ = conn.Write(JSONFrame(TypeVideoCapabilities, testControllerCaps(video.PrefAuto)).Encode())

	var gotCfg video.Config
	gotKey := false
	for !gotKey {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		switch f.Type {
		case TypePing, TypeStats, TypeDisplays:
			continue
		case TypeVideoConfig:
			cfg, err := video.ParseConfig(f.Payload)
			if err != nil {
				t.Fatalf("ParseConfig: %v", err)
			}
			gotCfg = cfg
		case TypeVideoV2:
			hdr, data, err := video.DecodeV2Frame(f.Payload)
			if err != nil {
				t.Fatalf("DecodeV2Frame: %v", err)
			}
			if hdr.Keyframe() && len(data) > 500 {
				gotKey = true
			}
		case TypeError, TypeEnd:
			t.Fatalf("unexpected error/end during 4K downscale: type=%d payload=%s", f.Type, string(f.Payload))
		}
	}
	if gotCfg.Width != 1920 || gotCfg.Height != 1080 {
		t.Fatalf("expected 3840x2160 downscaled to 1920x1080, got %dx%d", gotCfg.Width, gotCfg.Height)
	}
	t.Logf("E2E 4K->1080p GPU downscale OK: codec=%s gen=%d %dx%d", gotCfg.Codec, gotCfg.Generation, gotCfg.Width, gotCfg.Height)
	_, _ = conn.Write(Frame{Type: TypeBye}.Encode())
}

// TestRealGoRustAudioE2E verifies-1 end-to-end on real Named Pipe + Media Foundation AAC-LC MFT:
// Hello(audio:true) -> Ready(audio:true) -> TypeAudioState(state="on", config, local_muted=false) -> TypeAudio AAC frames.
func TestRealGoRustAudioE2E(t *testing.T) {
	exe := os.Getenv("CALABI_WIN_REMOTE_E2E_EXE")
	if exe == "" {
		t.Skip("CALABI_WIN_REMOTE_E2E_EXE not set; skipping audio E2E")
	}

	starter := &NamedPipeAgentStarter{
		ExePath:           exe,
		UseConsoleSession: false,
		ExtraArgs:         []string{"--synthetic", "--width", "640", "--height", "360"},
	}

	_, addr := startTestManager(t, Deps{
		Agent:        starter,
		StartTimeout: 10 * time.Second,
	})

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	privacyOff := false
	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "e2e-audio",
		"privacy":        privacyOff,
		"audio":          true,
		"video_protocol": []int{1, 2},
	}).Encode())

	readyF := readFrameTimeout(t, conn, controllerReadLimit)
	if readyF.Type != TypeReady {
		t.Fatalf("expected TypeReady, got %d", readyF.Type)
	}
	var ready map[string]any
	_ = json.Unmarshal(readyF.Payload, &ready)
	if ready["audio"] != true {
		t.Fatalf("expected ready.audio=true, got %v", ready)
	}

	gotState := false
	audioPackets := 0
	var prevPts uint64
	deadline := time.Now().Add(6 * time.Second)
	for (!gotState || audioPackets < 4) && time.Now().Before(deadline) {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		switch f.Type {
		case TypeAudioState:
			var st struct {
				State      string `json:"state"`
				Config     string `json:"config"`
				SampleRate int    `json:"sample_rate"`
				Channels   int    `json:"channels"`
				LocalMuted *bool  `json:"local_muted"`
				Reason     string `json:"reason"`
			}
			if err := json.Unmarshal(f.Payload, &st); err != nil {
				t.Fatalf("unmarshal TypeAudioState: %v", err)
			}
			if st.State != "on" || len(st.Config) < 4 || st.SampleRate != 48000 || st.Channels != 2 || st.LocalMuted == nil || *st.LocalMuted {
				t.Fatalf("unexpected TypeAudioState: %+v (%s)", st, string(f.Payload))
			}
			gotState = true
			t.Logf("E2E AudioState OK: config=%s %dHz/%dch local_muted=%v", st.Config, st.SampleRate, st.Channels, *st.LocalMuted)
		case TypeAudio:
			if len(f.Payload) <= 8 {
				t.Fatalf("short TypeAudio payload: %d bytes", len(f.Payload))
			}
			pts := binary.BigEndian.Uint64(f.Payload[:8])
			if audioPackets > 0 && pts < prevPts {
				t.Fatalf("non-monotonic audio pts: prev=%d cur=%d", prevPts, pts)
			}
			prevPts = pts
			audioPackets++
		case TypeError, TypeEnd:
			t.Fatalf("unexpected error/end during audio E2E: type=%d payload=%s", f.Type, string(f.Payload))
		}
	}
	if !gotState || audioPackets < 4 {
		t.Fatalf("audio E2E incomplete: gotState=%v packets=%d", gotState, audioPackets)
	}
	t.Logf("E2E Audio AAC-LC OK: %d packets received", audioPackets)
	_, _ = conn.Write(Frame{Type: TypeBye}.Encode())
}

// TestRealGoRustClipboardE2E verifies-2 end-to-end across real Named Pipe + ordinary-user
// `calabi-win-remote-host.exe --user-helper --synthetic`: bidirectional UTF-8 text (CRLF->LF)
// and PNG image (PNG->CF_DIB->PNG round-trip).
func TestRealGoRustClipboardE2E(t *testing.T) {
	exe := os.Getenv("CALABI_WIN_REMOTE_E2E_EXE")
	if exe == "" {
		t.Skip("CALABI_WIN_REMOTE_E2E_EXE not set; skipping clipboard E2E")
	}

	_, addr := startTestManager(t, Deps{
		Agent: &NamedPipeAgentStarter{
			ExePath:           exe,
			UseConsoleSession: false,
			ExtraArgs:         []string{"--synthetic", "--width", "640", "--height", "360"},
		},
		UserHelper: &NamedPipeUserHelperStarter{
			ExePath:           exe,
			UseConsoleSession: false,
			ExtraArgs:         []string{"--synthetic"},
		},
		StartTimeout:   10 * time.Second,
		HeartbeatEvery: 100 * time.Millisecond,
	})

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	privacyOff := false
	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "e2e-clipboard",
		"privacy":        privacyOff,
		"video_protocol": []int{1, 2},
	}).Encode())

	readyF := readFrameTimeout(t, conn, controllerReadLimit)
	if readyF.Type != TypeReady {
		t.Fatalf("expected TypeReady, got %d", readyF.Type)
	}
	var ready map[string]any
	_ = json.Unmarshal(readyF.Payload, &ready)
	if ready["clipboard"] != true || ready["clipboard_image"] != true {
		t.Fatalf("expected clipboard & clipboard_image=true, got %v", ready)
	}

	waitUserReady(t, conn)
	pngBytes := sampleTestPNG(t)
	gotText, gotImg := false, false
	deadline := time.Now().Add(6 * time.Second)
	_, _ = conn.Write(Frame{Type: TypeClipboard, Payload: []byte("hello\r\nwindows")}.Encode())
	_, _ = conn.Write(Frame{Type: TypeClipboardImage, Payload: pngBytes}.Encode())
	for (!gotText || !gotImg) && time.Now().Before(deadline) {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		switch f.Type {
		case TypeHostClipboard:
			if string(f.Payload) != "host:hello\nwindows" {
				t.Fatalf("unexpected normalized clipboard reply: %q", string(f.Payload))
			}
			gotText = true
		case TypeHostClipboardImage:
			if !isValidPNG(f.Payload) {
				t.Fatalf("invalid PNG returned from user helper (%d bytes)", len(f.Payload))
			}
			gotImg = true
		case TypeError, TypeEnd:
			t.Fatalf("unexpected error/end during clipboard E2E: type=%d payload=%s", f.Type, string(f.Payload))
		}
	}
	if !gotText || !gotImg {
		t.Fatalf("clipboard E2E incomplete: gotText=%v gotImg=%v", gotText, gotImg)
	}
	t.Logf("E2E Clipboard (UTF-8 LF + PNG<->DIB roundtrip) OK")
	_, _ = conn.Write(Frame{Type: TypeBye}.Encode())
}

// TestRealGoRustBidirectionalFilesE2E verifies-3 bidirectional file copy end-to-end across
// real Named Pipe + ordinary-user `calabi-win-remote-host.exe --user-helper --files --synthetic`.
func TestRealGoRustBidirectionalFilesE2E(t *testing.T) {
	exe := os.Getenv("CALABI_WIN_REMOTE_E2E_EXE")
	if exe == "" {
		t.Skip("CALABI_WIN_REMOTE_E2E_EXE not set; skipping bidirectional files E2E")
	}

	tmpDir := t.TempDir()
	hostFilePath := tmpDir + `\host-report.txt`
	hostContent := []byte("calabi windows host file payload 12345")
	if err := os.WriteFile(hostFilePath, hostContent, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("CALABI_SYNTHETIC_HOST_FILE", hostFilePath)

	_, addr := startTestManager(t, Deps{
		Agent: &NamedPipeAgentStarter{
			ExePath:           exe,
			UseConsoleSession: false,
			ExtraArgs:         []string{"--synthetic", "--width", "640", "--height", "360"},
		},
		UserHelper: &NamedPipeUserHelperStarter{
			ExePath:           exe,
			UseConsoleSession: false,
			ExtraArgs:         []string{"--synthetic"},
		},
		StartTimeout:   10 * time.Second,
		HeartbeatEvery: 100 * time.Millisecond,
	})

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	privacyOff := false
	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "e2e-files",
		"privacy":        privacyOff,
		"files":          true,
		"video_protocol": []int{1, 2},
	}).Encode())

	readyF := readFrameTimeout(t, conn, controllerReadLimit)
	if readyF.Type != TypeReady {
		t.Fatalf("expected TypeReady, got %d", readyF.Type)
	}
	var ready map[string]any
	_ = json.Unmarshal(readyF.Payload, &ready)
	if ready["files"] != true {
		t.Fatalf("expected ready.files=true, got %v", ready)
	}

	// Direction A (Host -> Controller): wait for TypeHostFileOffer, then issue TypeHostFileRead.
	var hostOfferID string
	gotHostBytes := false
	// Direction B (Controller -> Host): send TypeFileOffer once helper is alive, answer TypeFileRead, wait for TypeFileState(done).
	ctlPayload := []byte("controller-to-windows-file")
	sentCtlOffer := false
	gotCtlDone := false

	deadline := time.Now().Add(8 * time.Second)
	for (!gotHostBytes || !gotCtlDone) && time.Now().Before(deadline) {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		switch f.Type {
		case TypeHostFileOffer:
			var o struct {
				Offer string `json:"offer"`
				Files []struct {
					Name string `json:"name"`
					Size int    `json:"size"`
				} `json:"files"`
			}
			if err := json.Unmarshal(f.Payload, &o); err != nil || o.Offer == "" || len(o.Files) != 1 {
				t.Fatalf("unexpected TypeHostFileOffer: %s", string(f.Payload))
			}
			if o.Files[0].Name != "host-report.txt" || o.Files[0].Size != len(hostContent) {
				t.Fatalf("host file offer leaked path or wrong size: %+v", o.Files[0])
			}
			hostOfferID = o.Offer
			_, _ = conn.Write(JSONFrame(TypeHostFileRead, map[string]any{
				"offer":  hostOfferID,
				"seq":    11,
				"index":  0,
				"offset": 0,
				"count":  len(hostContent),
			}).Encode())
			if !sentCtlOffer {
				sentCtlOffer = true
				_, _ = conn.Write(JSONFrame(TypeFileOffer, map[string]any{
					"offer": "ctl99",
					"files": []map[string]any{{"name": "from-ctl.txt", "size": len(ctlPayload)}},
				}).Encode())
			}
		case TypeHostFileData:
			if len(f.Payload) < 5 {
				t.Fatalf("short TypeHostFileData: %d", len(f.Payload))
			}
			seq := binary.BigEndian.Uint32(f.Payload[:4])
			status := f.Payload[4]
			if seq != 11 || status != 0 || string(f.Payload[5:]) != string(hostContent) {
				t.Fatalf("unexpected TypeHostFileData: seq=%d status=%d data=%q", seq, status, string(f.Payload[5:]))
			}
			gotHostBytes = true
		case TypeFileRead:
			var req struct {
				Offer  string `json:"offer"`
				Seq    uint32 `json:"seq"`
				Index  int    `json:"index"`
				Offset int    `json:"offset"`
				Count  int    `json:"count"`
			}
			if err := json.Unmarshal(f.Payload, &req); err != nil || req.Offer != "ctl99" {
				t.Fatalf("unexpected TypeFileRead: %s", string(f.Payload))
			}
			resp := make([]byte, 5+len(ctlPayload))
			binary.BigEndian.PutUint32(resp[:4], req.Seq)
			resp[4] = 0
			copy(resp[5:], ctlPayload)
			_, _ = conn.Write(Frame{Type: TypeFileData, Payload: resp}.Encode())
		case TypeFileState:
			var st struct {
				Offer string `json:"offer"`
				State string `json:"state"`
				Done  int    `json:"done"`
				Total int    `json:"total"`
			}
			if json.Unmarshal(f.Payload, &st) == nil && st.Offer == "ctl99" && st.State == "done" && st.Done == len(ctlPayload) {
				gotCtlDone = true
			}
		case TypeError, TypeEnd:
			t.Fatalf("unexpected error/end during files E2E: type=%d payload=%s", f.Type, string(f.Payload))
		}
	}
	if !gotHostBytes || !gotCtlDone {
		t.Fatalf("bidirectional files E2E incomplete: gotHostBytes=%v gotCtlDone=%v", gotHostBytes, gotCtlDone)
	}
	t.Logf("E2E Bidirectional Files (Host->Ctl %dB & Ctl->Host %dB) OK", len(hostContent), len(ctlPayload))
	_, _ = conn.Write(Frame{Type: TypeBye}.Encode())
}

// TestRealGoRustStaticDesktopSwitchAndKeyframe proves Fix #2 end-to-end on real Named Pipe + GPU:
// after the desktop becomes 100% static (CaptureStep::Idle forever), both TypeKeyframe and a hot
// codec fallback (HEVC -> H.264) recover immediately using the cached current-desktop frame!
func TestRealGoRustStaticDesktopSwitchAndKeyframe(t *testing.T) {
	exe := os.Getenv("CALABI_WIN_REMOTE_E2E_EXE")
	if exe == "" {
		t.Skip("CALABI_WIN_REMOTE_E2E_EXE not set; skipping static desktop recovery E2E")
	}

	starter := &NamedPipeAgentStarter{
		ExePath:           exe,
		UseConsoleSession: false,
		ExtraArgs:         []string{"--synthetic", "--static-after", "2", "--width", "1280", "--height", "720"},
	}

	_, addr := startTestManager(t, Deps{
		Agent:        starter,
		StartTimeout: 10 * time.Second,
	})

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	privacyOff := false
	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "e2e-static-desktop",
		"privacy":        privacyOff,
		"video_protocol": []int{1, 2},
	}).Encode())
	if f := readFrameTimeout(t, conn, controllerReadLimit); f.Type != TypeReady {
		t.Fatalf("expected TypeReady, got %d", f.Type)
	}

	_, _ = conn.Write(JSONFrame(TypeVideoCapabilities, testControllerCaps(video.PrefAuto)).Encode())

	// Receive the 2 initial frames, after which SyntheticCapturer returns Idle forever.
	var gen1Cfg video.Config
	gotFrames := 0
	for gotFrames < 2 {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		switch f.Type {
		case TypeVideoConfig:
			gen1Cfg, _ = video.ParseConfig(f.Payload)
		case TypeVideoV2:
			gotFrames++
		}
	}
	// Let capturer enter pure Idle state.
	time.Sleep(120 * time.Millisecond)

	// 1. On 100% static desktop, request TypeKeyframe -> MUST get a fresh keyframe promptly!
	_, _ = conn.Write(Frame{Type: TypeKeyframe}.Encode())
	gotStaticKey := false
	deadline := time.Now().Add(3 * time.Second)
	for !gotStaticKey && time.Now().Before(deadline) {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		if f.Type == TypeVideoV2 {
			hdr, data, err := video.DecodeV2Frame(f.Payload)
			if err == nil && hdr.Generation == gen1Cfg.Generation && hdr.Keyframe() && len(data) > 500 {
				gotStaticKey = true
				t.Logf("Static desktop TypeKeyframe recovered: seq=%d bytes=%d", hdr.Sequence, len(data))
			}
		}
	}
	if !gotStaticKey {
		t.Fatal("TypeKeyframe hung on static desktop")
	}

	// 1b. Re-selecting the already-active display on a 100% static desktop must NOT wipe last_frame or stall.
	_, _ = conn.Write(JSONFrame(TypeSelectDisplay, map[string]int{"id": 1, "request_id": 1}).Encode())
	gotSameDisplayKey := false
	deadline = time.Now().Add(3 * time.Second)
	for !gotSameDisplayKey && time.Now().Before(deadline) {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		switch f.Type {
		case TypeVideoConfig:
			t.Fatalf("same-display select on static desktop must not recreate encoder: %s", string(f.Payload))
		case TypeError:
			t.Fatalf("same-display select on static desktop emitted error: %s", string(f.Payload))
		case TypeVideoV2:
			hdr, data, err := video.DecodeV2Frame(f.Payload)
			if err == nil && hdr.Generation == gen1Cfg.Generation && hdr.Keyframe() && len(data) > 500 {
				gotSameDisplayKey = true
				t.Logf("Static desktop same-display select recovered: gen=%d seq=%d bytes=%d", hdr.Generation, hdr.Sequence, len(data))
			}
		}
	}
	if !gotSameDisplayKey {
		t.Fatal("same-display select hung on static desktop")
	}

	// 2. On 100% static desktop, trigger hot codec fallback -> MUST get gen=2 VideoConfig + keyframe promptly!
	if gen1Cfg.Codec == video.CodecHEVC {
		_, _ = conn.Write(JSONFrame(TypeVideoFallback, video.Fallback{
			Generation:  gen1Cfg.Generation,
			FailedCodec: video.CodecHEVC,
			Reason:      video.ReasonFirstFrameTimeout,
			Retryable:   true,
		}).Encode())

		gotGen2Cfg, gotGen2Key := false, false
		deadline = time.Now().Add(4 * time.Second)
		for !gotGen2Key && time.Now().Before(deadline) {
			f := readFrameTimeout(t, conn, controllerReadLimit)
			switch f.Type {
			case TypeVideoConfig:
				cfg, err := video.ParseConfig(f.Payload)
				if err == nil && cfg.Generation == 2 && cfg.Codec == video.CodecH264 {
					gotGen2Cfg = true
				}
			case TypeVideoV2:
				hdr, data, err := video.DecodeV2Frame(f.Payload)
				if err == nil && gotGen2Cfg && hdr.Generation == 2 && hdr.CodecID == video.CodecIDH264 && hdr.Keyframe() && len(data) > 500 {
					gotGen2Key = true
					t.Logf("Static desktop HEVC->H.264 hot switch recovered: gen=2 seq=%d bytes=%d", hdr.Sequence, len(data))
				}
			}
		}
		if !gotGen2Key {
			t.Fatal("hot codec switch hung on static desktop")
		}
	}
	_, _ = conn.Write(Frame{Type: TypeBye}.Encode())
}

// TestRealSession0ConsoleWinlogonE2E exercises the exact production Session 0 LocalSystem path:
// Go Manager (Session 0) -> LocalSystem-only Named Pipe (D:(A;;GA;;;SY)) ->
// CreateProcessAsUserW into Active Console Session (Session 1 Winlogon) ->
// Real DXGI Desktop Duplication on Winlogon + Real NVIDIA Quadro P400 HEVC/H.264 hardware encode!
// Set CALABI_WIN_REMOTE_CONSOLE_E2E_EXE (and run as SYSTEM in Session 0) to enable.
func TestRealSession0ConsoleWinlogonE2E(t *testing.T) {
	exe := os.Getenv("CALABI_WIN_REMOTE_CONSOLE_E2E_EXE")
	if exe == "" {
		t.Skip("CALABI_WIN_REMOTE_CONSOLE_E2E_EXE not set; skipping Session 0 -> Console E2E")
	}

	starter := &NamedPipeAgentStarter{
		ExePath:           exe,
		UseConsoleSession: true, // enforces D:(A;;GA;;;SY) pipe ACL + TokenSessionId console spawn
	}

	_, addr := startTestManager(t, Deps{
		Agent:        starter,
		StartTimeout: 12 * time.Second,
	})

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	// Disable privacy lock on end so test finishes cleanly without locking any active user session.
	privacyOff := false
	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "console-e2e-controller",
		"privacy":        privacyOff,
		"video_protocol": []int{1, 2},
	}).Encode())

	readyF := readFrameTimeout(t, conn, controllerReadLimit)
	if readyF.Type != TypeReady {
		t.Fatalf("expected TypeReady, got %d (%s)", readyF.Type, string(readyF.Payload))
	}
	t.Logf("Console E2E Ready: %s", string(readyF.Payload))

	_, _ = conn.Write(JSONFrame(TypeVideoCapabilities, testControllerCaps(video.PrefAuto)).Encode())

	var gotCfg bool
	var gotKey bool
	deadline := time.Now().Add(10 * time.Second)
	for !gotKey && time.Now().Before(deadline) {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		switch f.Type {
		case TypePing, TypeStats, TypeDisplays:
			continue
		case TypeVideoConfig:
			cfg, err := video.ParseConfig(f.Payload)
			if err != nil {
				t.Fatalf("ParseConfig: %v", err)
			}
			gotCfg = true
			t.Logf("Console Winlogon E2E VideoConfig: gen=%d codec=%s %dx%d@%d",
				cfg.Generation, cfg.Codec, cfg.Width, cfg.Height, cfg.FPS)
		case TypeVideoV2:
			hdr, data, err := video.DecodeV2Frame(f.Payload)
			if err != nil {
				t.Fatalf("DecodeV2Frame: %v", err)
			}
			if hdr.Keyframe() && len(data) > 500 {
				gotKey = true
				t.Logf("Console Winlogon E2E REAL DXGI+HW Keyframe OK: codec=%s gen=%d seq=%d bytes=%d",
					hdr.Codec(), hdr.Generation, hdr.Sequence, len(data))
			}
		case TypeError, TypeEnd:
			t.Fatalf("unexpected error/end: type=%d payload=%s", f.Type, string(f.Payload))
		}
	}
	if !gotCfg || !gotKey {
		t.Fatalf("did not receive real Winlogon config+keyframe: gotCfg=%v gotKey=%v", gotCfg, gotKey)
	}
	_, _ = conn.Write(Frame{Type: TypeBye}.Encode())
}

// Use an invalid journal in an isolated ProgramData tree. No display or lock
// operation is permitted in this test, even on a host with the driver installed.
func TestRealGoRustDisplayWatchdog(t *testing.T) {
	exe := os.Getenv("CALABI_WIN_REMOTE_E2E_EXE")
	if exe == "" {
		t.Skip("set CALABI_WIN_REMOTE_E2E_EXE to test the watchdog")
	}
	root := t.TempDir()
	marker := filepath.Join(root, "Calabi", "remote-display-restore.json")
	if err := os.Mkdir(filepath.Dir(marker), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--watch-vdd")
	cmd.Env = append(os.Environ(), "ProgramData="+root)
	pipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pipe.Close()
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		t.Fatalf("watchdog exited before EOF: %v", err)
	case <-time.After(250 * time.Millisecond):
	}
	if err = os.WriteFile(marker, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = pipe.Close(); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err == nil || cmd.ProcessState.ExitCode() != 1 {
		t.Fatalf("invalid journal not rejected: %v", err)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "{}" {
		t.Fatalf("journal lost: %v", err)
	}
}

// A phone in the background asks for the lowest bitrate, at which every frame is tiny. Coming back
// to a screen that does not move, it needs more than the one key frame: without the re-encodes that
// follow, the picture stayed blurred until someone touched it (2026-12-26).
func TestRealGoRustStillPictureSharpensAfterBackground(t *testing.T) {
	conn := openSyntheticAgent(t, "--static-after", "30")
	send := func(f Frame) {
		t.Helper()
		if _, err := conn.Write(f.Encode()); err != nil {
			t.Fatal(err)
		}
	}
	// count reads for d and reports the pictures that arrived, and how many were key frames.
	count := func(d time.Duration) (frames, keys int) {
		t.Helper()
		for end := time.Now().Add(d); time.Now().Before(end); {
			f := readFrameTimeout(t, conn, controllerReadLimit)
			switch f.Type {
			case TypePing:
				send(Frame{Type: TypePong})
			case TypeVideoV2:
				h, _, err := video.DecodeV2Frame(f.Payload)
				if err != nil {
					t.Fatal(err)
				}
				frames++
				if h.Keyframe() {
					keys++
				}
			case TypeError, TypeEnd:
				t.Fatalf("unexpected host response: %s", f.Payload)
			}
		}
		return frames, keys
	}
	send(JSONFrame(TypeConfig, map[string]int{"fps": 60, "bitrate": 200_000}))
	send(JSONFrame(TypeVideoCapabilities, testControllerCaps(video.PrefAuto)))
	if n, _ := count(4 * time.Second); n < 30 {
		t.Fatalf("only %d pictures before the screen went still", n)
	}
	if n, _ := count(time.Second); n > 5 {
		t.Fatalf("%d pictures a second from a still screen", n)
	}
	send(JSONFrame(TypeConfig, map[string]int{"fps": 60, "bitrate": 8_400_000}))
	send(Frame{Type: TypeKeyframe})
	n, keys := count(2 * time.Second)
	t.Logf("after coming back: %d pictures, %d key", n, keys)
	if keys == 0 || n < 25 {
		t.Fatalf("got %d pictures (%d key) after coming back, want a key frame and its re-encodes", n, keys)
	}
	if n, _ := count(time.Second); n > 5 {
		t.Fatalf("still sending %d pictures a second once sharpened", n)
	}
	send(Frame{Type: TypeBye})
}

// A counter or a spinner on an otherwise still screen must not hold the full frame rate, whatever
// the size of the frames the encoder makes of it.
func TestRealGoRustTinyChangesDoNotHoldTheFullRate(t *testing.T) {
	for _, c := range []struct {
		name, everyMS string
		most          int // pictures in 3 seconds
	}{
		{"counter once a second", "1000", 6},
		{"spinner at 60 fps", "16", 18},
	} {
		t.Run(c.name, func(t *testing.T) {
			conn := openSyntheticAgent(t, "--width", "1920", "--height", "1080",
				"--static-after", "30", "--tiny-every", c.everyMS)
			send := func(f Frame) {
				t.Helper()
				if _, err := conn.Write(f.Encode()); err != nil {
					t.Fatal(err)
				}
			}
			count := func(d time.Duration) (frames, bytes int) {
				t.Helper()
				for end := time.Now().Add(d); time.Now().Before(end); {
					f := readFrameTimeout(t, conn, controllerReadLimit)
					switch f.Type {
					case TypePing:
						send(Frame{Type: TypePong})
					case TypeVideoV2:
						frames++
						bytes += len(f.Payload)
					case TypeError, TypeEnd:
						t.Fatalf("unexpected host response: %s", f.Payload)
					}
				}
				return frames, bytes
			}
			send(JSONFrame(TypeConfig, map[string]int{"fps": 60, "bitrate": 6_000_000, "max_edge": 1920}))
			send(JSONFrame(TypeVideoCapabilities, testControllerCaps(video.PrefAuto)))
			if n, _ := count(8 * time.Second); n < 60 { // a debug build takes 6 to sharpen
				t.Fatalf("only %d pictures while the screen moved and sharpened", n)
			}
			n, bytes := count(3 * time.Second)
			t.Logf("3 seconds of tiny changes: %d pictures, %d bytes", n, bytes)
			if n < 2 || n > c.most {
				t.Fatalf("%d pictures in 3 seconds of tiny changes, want 2 to %d", n, c.most)
			}
			send(Frame{Type: TypeBye})
		})
	}
}
