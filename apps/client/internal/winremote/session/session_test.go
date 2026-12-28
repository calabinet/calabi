package session

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/remote/video"
)

type fakeAgentLink struct {
	in     chan Frame // agent -> daemon
	out    chan Frame // daemon -> agent
	closed atomic.Bool
	once   sync.Once
}

func newFakeAgentLink() *fakeAgentLink {
	return &fakeAgentLink{
		in:  make(chan Frame, 64),
		out: make(chan Frame, 64),
	}
}

func (f *fakeAgentLink) Frames() <-chan Frame { return f.in }
func (f *fakeAgentLink) Send(fr Frame) error {
	if f.closed.Load() {
		return net.ErrClosed
	}
	if len(fr.Payload) > 0 {
		cp := make([]byte, len(fr.Payload))
		copy(cp, fr.Payload)
		fr.Payload = cp
	}
	f.out <- fr
	return nil
}
func (f *fakeAgentLink) Close() error {
	f.once.Do(func() {
		f.closed.Store(true)
		close(f.in)
	})
	return nil
}

type fakeStarter struct {
	mu      sync.Mutex
	onStart func(ctx context.Context, opts AgentStartOptions) (AgentLink, error)
	starts  int
}

func (s *fakeStarter) Start(ctx context.Context, opts AgentStartOptions) (AgentLink, error) {
	s.mu.Lock()
	s.starts++
	fn := s.onStart
	s.mu.Unlock()
	return fn(ctx, opts)
}

type fakeLocker struct {
	calls atomic.Int32
}

func (l *fakeLocker) LockNow(context.Context) error {
	l.calls.Add(1)
	return nil
}

func testHostEncoders() []video.CodecCapability {
	mode1080 := video.Mode{Width: 1920, Height: 1080, FPS: 60}
	return []video.CodecCapability{
		{
			Codec:        video.CodecHEVC,
			Profiles:     []string{video.ProfileMain},
			BitDepths:    []int{8},
			Chroma:       []string{video.Chroma420},
			Acceleration: video.AccelHardware,
			LowLatency:   true,
			Modes:        []video.Mode{mode1080},
		},
		{
			Codec:        video.CodecH264,
			Profiles:     []string{video.ProfileMain, video.ProfileHigh},
			BitDepths:    []int{8},
			Chroma:       []string{video.Chroma420},
			Acceleration: video.AccelHardware,
			LowLatency:   true,
			Modes:        []video.Mode{mode1080},
		},
	}
}

func testControllerCaps(pref string) video.Capabilities {
	mode1080 := video.Mode{Width: 1920, Height: 1080, FPS: 60}
	return video.Capabilities{
		Version:       video.ProtocolV2,
		FrameVersions: []int{video.ProtocolV1, video.ProtocolV2},
		Preference:    pref,
		Decoders: []video.CodecCapability{
			{
				Codec:        video.CodecHEVC,
				Profiles:     []string{video.ProfileMain},
				BitDepths:    []int{8},
				Chroma:       []string{video.Chroma420},
				Acceleration: video.AccelHardware,
				LowLatency:   true,
				Modes:        []video.Mode{mode1080},
			},
			{
				Codec:        video.CodecH264,
				Profiles:     []string{video.ProfileMain, video.ProfileHigh},
				BitDepths:    []int{8},
				Chroma:       []string{video.Chroma420},
				Acceleration: video.AccelHardware,
				LowLatency:   true,
				Modes:        []video.Mode{mode1080},
			},
		},
	}
}

func startTestManager(t *testing.T, d Deps) (*Manager, string) {
	t.Helper()
	zero := 0
	d.Port = &zero
	if d.IsOwnDevice == nil {
		d.IsOwnDevice = func(netip.Addr) bool { return true }
	}
	if d.OverlayAddr == nil {
		d.OverlayAddr = func() (netip.Addr, bool) { return netip.MustParseAddr("127.0.0.1"), true }
	}
	d.HandshakeTimeout = 2 * time.Second
	d.StartTimeout = 2 * time.Second
	d.HeartbeatEvery = 200 * time.Millisecond
	d.SilenceTimeout = 5 * time.Second

	m := NewManager(d)
	if err := m.Enable(); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	t.Cleanup(m.Stop)
	addr := m.ListenAddr()
	if addr == "" {
		t.Fatal("manager did not bind listener")
	}
	return m, addr
}

func readFrameTimeout(t *testing.T, conn net.Conn, limit func(byte) int) Frame {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	f, err := ReadFrame(conn, limit)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	return f
}

func controllerReadLimit(t byte) int {
	switch t {
	case TypeReady, TypeBusy, TypeReject, TypeEnd, TypeDisplays, TypeError, TypeStats, TypeVideoConfig:
		return 64 << 10
	case TypeVideo, TypeVideoV2:
		return 16 << 20
	case TypePing, TypePong:
		return 0
	default:
		return 64 << 10
	}
}

func TestV2HandshakeFallbackAndGenerationMonotonicity(t *testing.T) {
	agent := newFakeAgentLink()
	var sasCalls atomic.Int32
	opened := make(chan AgentStartOptions, 1)
	starter := &fakeStarter{
		onStart: func(ctx context.Context, opts AgentStartOptions) (AgentLink, error) {
			agent.in <- JSONFrame(TypeCaptureHello, map[string]any{
				"video_protocol": []int{1, 2},
				"video_encoders": testHostEncoders(),
			})
			agent.in <- JSONFrame(TypeDisplays, map[string]any{
				"displays": []map[string]any{{"id": 1, "w": 1920, "h": 1080, "scale": 1.0, "main": true}},
				"virtual":  false,
			})
			opened <- opts
			return agent, nil
		},
	}

	_, addr := startTestManager(t, Deps{
		Agent: starter,
		SendSAS: func() error {
			sasCalls.Add(1)
			return nil
		},
	})

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	// Send Hello with privacy=false so finish doesn't require locking.
	privacyOff := false
	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "test-controller",
		"privacy":        privacyOff,
		"video_protocol": []int{1, 2},
		"display":        map[string]int{"w": 2248, "h": 1080, "hz": 120, "scale": 150},
	}).Encode())

	if opts := <-opened; opts.DisplayWidth != 2248 || opts.DisplayHeight != 1080 || opts.DisplayHz != 120 || opts.DisplayScale != 150 {
		t.Fatalf("agent started without the controller's display size: %+v", opts)
	}

	// Expect Ready(202) with os="windows", protocol_version=2, video_protocol=2, video_codecs=["hevc","h264"]
	readyF := readFrameTimeout(t, conn, controllerReadLimit)
	if readyF.Type != TypeReady {
		t.Fatalf("expected TypeReady, got %d (%s)", readyF.Type, string(readyF.Payload))
	}
	var ready map[string]any
	if err := json.Unmarshal(readyF.Payload, &ready); err != nil {
		t.Fatalf("unmarshal ready: %v", err)
	}
	if ready["os"] != "windows" || ready["protocol_version"] != float64(2) || ready["video_protocol"] != float64(2) {
		t.Fatalf("unexpected ready payload: %v", ready)
	}
	// Truthful capability reporting: CaptureHello did not advertise capabilities -> must be false.
	for _, capKey := range []string{"clipboard", "clipboard_image", "audio", "files"} {
		if ready[capKey] != false {
			t.Fatalf("expected ready[%q]=false when unadvertised, got %v", capKey, ready[capKey])
		}
	}

	// Verify agent received TypePrivacyControl ONLY (no premature legacy TypeConfig/TypeKeyframe race!).
	pCtrl := <-agent.out
	if pCtrl.Type != TypePrivacyControl {
		t.Fatalf("expected initial TypePrivacyControl, got %d", pCtrl.Type)
	}
	select {
	case unexpected := <-agent.out:
		t.Fatalf("V2 handshake raced ahead and sent frame %d before VideoCapabilities", unexpected.Type)
	case <-time.After(40 * time.Millisecond):
	}

	// Controller sends TypeVideoCapabilities(20) -> expect daemon sends TypeVideoSelect(24) choosing HEVC gen>=1.
	_, _ = conn.Write(JSONFrame(TypeVideoCapabilities, testControllerCaps(video.PrefAuto)).Encode())
	selF := <-agent.out
	if selF.Type != TypeVideoSelect {
		t.Fatalf("expected TypeVideoSelect, got %d", selF.Type)
	}
	sel, err := video.ParseSelect(selF.Payload)
	if err != nil {
		t.Fatalf("ParseSelect: %v", err)
	}
	if sel.Codec != video.CodecHEVC || sel.MinGeneration != 1 {
		t.Fatalf("expected hevc min_gen=1, got %+v", sel)
	}

	// Agent sends TypeVideoConfig(gen=1, hevc) + V2 keyframe(gen=1).
	agent.in <- JSONFrame(TypeVideoConfig, video.Config{
		Generation: 1, Codec: video.CodecHEVC, CodecID: video.CodecIDHEVC,
		Profile: video.ProfileMain, Width: 1920, Height: 1080, FPS: 60,
		Bitrate: 6_000_000, BitDepth: 8, Chroma: video.Chroma420, LowLatency: true,
	})
	v2Key1, _ := video.EncodeV2Frame(video.V2Header{
		DisplayID: 1, Sequence: 1, PTSUs: 1000, Flags: video.FlagKeyframe,
		CodecID: video.CodecIDHEVC, Generation: 1,
	}, []byte{0, 0, 0, 1, 0x40, 0x01})
	agent.in <- Frame{Type: TypeVideoV2, Payload: v2Key1}

	// Controller receives TypeVideoConfig(gen=1) then TypeVideoV2(gen=1).
	for {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		if f.Type == TypePing {
			continue
		}
		if f.Type != TypeVideoConfig {
			t.Fatalf("expected TypeVideoConfig, got %d", f.Type)
		}
		cfg, err := video.ParseConfig(f.Payload)
		if err != nil || cfg.Generation != 1 || cfg.Codec != video.CodecHEVC {
			t.Fatalf("unexpected config: %+v err=%v", cfg, err)
		}
		break
	}
	for {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		if f.Type == TypePing {
			continue
		}
		if f.Type != TypeVideoV2 {
			t.Fatalf("expected TypeVideoV2, got %d", f.Type)
		}
		hdr, _, err := video.DecodeV2Frame(f.Payload)
		if err != nil || hdr.Generation != 1 || hdr.CodecID != video.CodecIDHEVC || !hdr.Keyframe() {
			t.Fatalf("unexpected v2 header: %+v err=%v", hdr, err)
		}
		break
	}

	// Test key_hid input forwarding + TypeSystemAction("sas").
	keyHID := make([]byte, 8)
	keyHID[0] = InputKeyHID
	binary.BigEndian.PutUint16(keyHID[1:3], 0x04) // HID 'A'
	keyHID[3] = 1
	_, _ = conn.Write(Frame{Type: TypeInput, Payload: keyHID}.Encode())
	_, _ = conn.Write(JSONFrame(TypeSystemAction, SystemActionPayload{Action: "sas"}).Encode())

	// Drain agent.out until we see the forwarded TypeInput (ignoring heartbeats).
	gotInput := false
	deadline := time.After(2 * time.Second)
	for !gotInput {
		select {
		case f := <-agent.out:
			if f.Type == TypeInput && len(f.Payload) == 8 && f.Payload[0] == InputKeyHID {
				gotInput = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for forwarded key_hid input")
		}
	}

	// Wait briefly for SAS callback.
	for i := 0; i < 20 && sasCalls.Load() == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if sasCalls.Load() != 1 {
		t.Fatalf("expected SendSAS called once, got %d", sasCalls.Load())
	}

	// Future-generation or mismatched-codec fallback MUST be ignored without switching codecs!
	_, _ = conn.Write(JSONFrame(TypeVideoFallback, video.Fallback{
		Generation:  99,
		FailedCodec: video.CodecHEVC,
		Reason:      video.ReasonDecodeError,
		Retryable:   true,
	}).Encode())
	_, _ = conn.Write(JSONFrame(TypeVideoFallback, video.Fallback{
		Generation:  1,
		FailedCodec: video.CodecH264,
		Reason:      video.ReasonDecodeError,
		Retryable:   true,
	}).Encode())
	select {
	case unexpected := <-agent.out:
		if unexpected.Type == TypeVideoSelect {
			t.Fatalf("stale/future/mismatched fallback unexpectedly triggered TypeVideoSelect: %s", string(unexpected.Payload))
		}
	case <-time.After(60 * time.Millisecond):
	}

	// Hot fallback: controller reports HEVC first_frame_timeout on gen=1 -> daemon selects H.264 min_gen=2!
	_, _ = conn.Write(JSONFrame(TypeVideoFallback, video.Fallback{
		Generation:  1,
		FailedCodec: video.CodecHEVC,
		Reason:      video.ReasonFirstFrameTimeout,
		Retryable:   true,
	}).Encode())

	var sel2 video.Select
	gotSel2 := false
	deadline = time.After(2 * time.Second)
	for !gotSel2 {
		select {
		case f := <-agent.out:
			if f.Type == TypeVideoSelect {
				var perr error
				sel2, perr = video.ParseSelect(f.Payload)
				if perr != nil {
					t.Fatalf("ParseSelect(2): %v", perr)
				}
				gotSel2 = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for fallback TypeVideoSelect")
		}
	}
	if sel2.Codec != video.CodecH264 || sel2.MinGeneration != 2 {
		t.Fatalf("expected fallback to h264 min_gen=2, got %+v", sel2)
	}

	// Agent sends gen=2 config, plus a stale gen=1 frame (must be dropped!) followed by gen=2 frame.
	agent.in <- JSONFrame(TypeVideoConfig, video.Config{
		Generation: 2, Codec: video.CodecH264, CodecID: video.CodecIDH264,
		Profile: video.ProfileMain, Width: 1920, Height: 1080, FPS: 60,
		Bitrate: 6_000_000, BitDepth: 8, Chroma: video.Chroma420, LowLatency: true,
	})
	agent.in <- Frame{Type: TypeVideoV2, Payload: v2Key1} // stale gen=1 -> MUST BE DROPPED
	v2Key2, _ := video.EncodeV2Frame(video.V2Header{
		DisplayID: 1, Sequence: 2, PTSUs: 2000, Flags: video.FlagKeyframe,
		CodecID: video.CodecIDH264, Generation: 2,
	}, []byte{0, 0, 0, 1, 0x67, 0x42})
	agent.in <- Frame{Type: TypeVideoV2, Payload: v2Key2}

	for {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		if f.Type == TypePing || f.Type == TypeVideoConfig {
			continue
		}
		if f.Type == TypeVideoV2 {
			hdr, _, err := video.DecodeV2Frame(f.Payload)
			if err != nil {
				t.Fatalf("DecodeV2Frame: %v", err)
			}
			if hdr.Generation != 2 || hdr.CodecID != video.CodecIDH264 {
				t.Fatalf("stale gen=1 frame leaked past daemon filter: %+v", hdr)
			}
			break
		}
	}
}

func TestPrivacyCrashWatchdogLocksWorkstation(t *testing.T) {
	agent := newFakeAgentLink()
	locker := &fakeLocker{}
	starter := &fakeStarter{
		onStart: func(ctx context.Context, opts AgentStartOptions) (AgentLink, error) {
			if !opts.Privacy {
				t.Errorf("expected Privacy=true by default")
			}
			agent.in <- JSONFrame(TypeCaptureHello, map[string]any{
				"privacy":        "overlay",
				"video_protocol": []int{1, 2},
				"video_encoders": testHostEncoders(),
			})
			agent.in <- JSONFrame(TypeDisplays, map[string]any{
				"displays": []map[string]any{{"id": 1, "w": 1920, "h": 1080, "scale": 1.0, "main": true}},
				"virtual":  false,
			})
			return agent, nil
		},
	}

	_, addr := startTestManager(t, Deps{
		Agent:  starter,
		Locker: locker,
	})

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "watchdog-test",
		"video_protocol": []int{1, 2},
	}).Encode())

	f := readFrameTimeout(t, conn, controllerReadLimit)
	if f.Type != TypeReady {
		t.Fatalf("expected TypeReady, got %d", f.Type)
	}

	// Simulate unexpected host agent crash during privacy session!
	_ = agent.Close()

	// Controller must receive TypeEnd, and watchdog MUST have locked workstation!
	for {
		ef := readFrameTimeout(t, conn, controllerReadLimit)
		if ef.Type == TypePing {
			continue
		}
		if ef.Type == TypeEnd {
			break
		}
	}
	if locker.calls.Load() < 1 {
		t.Fatalf("expected watchdog LockNow to be called on agent crash, got %d", locker.calls.Load())
	}
}

func TestPolicyBlocksDisallowedCodec(t *testing.T) {
	agent := newFakeAgentLink()
	starter := &fakeStarter{
		onStart: func(ctx context.Context, opts AgentStartOptions) (AgentLink, error) {
			agent.in <- JSONFrame(TypeCaptureHello, map[string]any{
				"video_protocol": []int{1}, // legacy host only supports V1 H.264
			})
			agent.in <- JSONFrame(TypeDisplays, map[string]any{
				"displays": []map[string]any{{"id": 1, "w": 1920, "h": 1080, "scale": 1.0, "main": true}},
			})
			return agent, nil
		},
	}
	pol := video.PolicyFromAllowed(video.CodecHEVC) // H.264 disallowed!
	_, addr := startTestManager(t, Deps{
		Agent:       starter,
		VideoPolicy: &pol,
	})

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	privacyOff := false
	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "policy-test",
		"privacy":        privacyOff,
		"video_protocol": []int{2},
	}).Encode())

	f := readFrameTimeout(t, conn, controllerReadLimit)
	if f.Type != TypeReject {
		t.Fatalf("expected TypeReject when H.264 disallowed, got %d", f.Type)
	}
	var rej map[string]string
	_ = json.Unmarshal(f.Payload, &rej)
	if rej["code"] != video.CodeCodecPolicy {
		t.Fatalf("expected code=%q, got %v", video.CodeCodecPolicy, rej)
	}
	// Fix #1: rejected negotiation MUST cleanly close the already-started agent link!
	if !agent.closed.Load() {
		t.Fatal("agent link leaked after protocol rejection (must be closed)")
	}
}

func TestOutQueueEvictsMediaPreservingControlOrder(t *testing.T) {
	q := newOutQueue(4)
	ok, _ := q.push(Frame{Type: TypeVideoV2, Payload: []byte{1}}, true)
	if !ok {
		t.Fatal("push video 1 failed")
	}
	ok, _ = q.push(Frame{Type: TypeStats, Payload: []byte("s1")}, false)
	if !ok {
		t.Fatal("push stats failed")
	}
	ok, _ = q.push(Frame{Type: TypeAudio, Payload: []byte{2}}, true)
	if !ok {
		t.Fatal("push audio failed")
	}
	ok, _ = q.push(Frame{Type: TypeVideoV2, Payload: []byte{3}}, true)
	if !ok {
		t.Fatal("push video 2 failed")
	}
	// Queue is now full (4/4). Non-droppable control frame must evict video/audio and keep stats in order.
	ok, evicted := q.push(Frame{Type: TypeError, Payload: []byte("e1")}, false)
	if !ok || !evicted {
		t.Fatalf("expected ok=true evicted=true, got ok=%v evicted=%v", ok, evicted)
	}
	f1, _ := q.pop()
	f2, _ := q.pop()
	if f1.Type != TypeStats || f2.Type != TypeError {
		t.Fatalf("control FIFO order violated: got %d then %d", f1.Type, f2.Type)
	}
}

func TestHostEncoderInitFailedFallbackLoop(t *testing.T) {
	agent := newFakeAgentLink()
	starter := &fakeStarter{
		onStart: func(ctx context.Context, opts AgentStartOptions) (AgentLink, error) {
			agent.in <- JSONFrame(TypeCaptureHello, map[string]any{
				"video_protocol": []int{1, 2},
				"video_encoders": testHostEncoders(),
			})
			agent.in <- JSONFrame(TypeDisplays, map[string]any{
				"displays": []map[string]any{{"id": 1, "w": 1920, "h": 1080, "scale": 1.0, "main": true}},
				"virtual":  false,
			})
			return agent, nil
		},
	}

	_, addr := startTestManager(t, Deps{Agent: starter})
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	privacyOff := false
	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "enc-fail-test",
		"privacy":        privacyOff,
		"video_protocol": []int{1, 2},
	}).Encode())
	if f := readFrameTimeout(t, conn, controllerReadLimit); f.Type != TypeReady {
		t.Fatalf("expected TypeReady, got %d", f.Type)
	}
	<-agent.out // TypePrivacyControl

	_, _ = conn.Write(JSONFrame(TypeVideoCapabilities, testControllerCaps(video.PrefAuto)).Encode())
	sel1F := <-agent.out
	sel1, err := video.ParseSelect(sel1F.Payload)
	if err != nil || sel1.Codec != video.CodecHEVC {
		t.Fatalf("expected initial HEVC select, got %+v err=%v", sel1, err)
	}

	// Host agent fails to initialize HEVC encoder -> daemon must switch to H.264 with min_generation=2!
	agent.in <- JSONFrame(TypeError, map[string]any{
		"code":       video.ReasonEncoderInitFailed,
		"codec":      video.CodecHEVC,
		"generation": 1,
		"detail":     "ActivateObject: 0x8000FFFF",
	})
	var sel2 video.Select
	deadline := time.After(2 * time.Second)
	for {
		select {
		case f := <-agent.out:
			if f.Type == TypeVideoSelect {
				sel2, err = video.ParseSelect(f.Payload)
				if err != nil {
					t.Fatalf("ParseSelect(2): %v", err)
				}
				goto gotSel2
			}
		case <-deadline:
			t.Fatal("timed out waiting for host-init-failure fallback TypeVideoSelect")
		}
	}
gotSel2:
	if sel2.Codec != video.CodecH264 || sel2.MinGeneration < 2 {
		t.Fatalf("expected fallback to h264 min_gen>=2, got %+v", sel2)
	}

	// If H.264 ALSO fails on host, daemon must emit terminal TypeError and TypeEnd.
	agent.in <- JSONFrame(TypeError, map[string]any{
		"code":       video.ReasonEncoderInitFailed,
		"codec":      video.CodecH264,
		"generation": 2,
		"detail":     "no H.264 MFT",
	})
	gotErr, gotEnd := false, false
	for !gotEnd {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		if f.Type == TypeError {
			gotErr = true
		}
		if f.Type == TypeEnd {
			gotEnd = true
		}
	}
	if !gotErr {
		t.Fatal("expected terminal TypeError when all host codecs failed")
	}
}

type failingLocker struct {
	calls atomic.Int32
}

func (l *failingLocker) LockNow(context.Context) error {
	l.calls.Add(1)
	return net.ErrClosed
}

func TestLocalEmergencyExitAndUnconfirmedLockAudit(t *testing.T) {
	agent := newFakeAgentLink()
	locker := &failingLocker{}
	starter := &fakeStarter{
		onStart: func(ctx context.Context, opts AgentStartOptions) (AgentLink, error) {
			agent.in <- JSONFrame(TypeCaptureHello, map[string]any{
				"privacy":        "overlay",
				"video_protocol": []int{1, 2},
				"video_encoders": testHostEncoders(),
			})
			agent.in <- JSONFrame(TypeDisplays, map[string]any{
				"displays": []map[string]any{{"id": 1, "w": 1920, "h": 1080, "scale": 1.0, "main": true}},
			})
			return agent, nil
		},
	}

	_, addr := startTestManager(t, Deps{
		Agent:  starter,
		Locker: locker,
	})
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "emergency-exit-test",
		"video_protocol": []int{1, 2},
	}).Encode())
	if f := readFrameTimeout(t, conn, controllerReadLimit); f.Type != TypeReady {
		t.Fatalf("expected TypeReady, got %d", f.Type)
	}

	// Simulate physical user pressing Ctrl+Alt+Shift+Esc in agent.
	agent.in <- JSONFrame(TypeError, map[string]any{
		"code":   "local_emergency_exit",
		"detail": "Ctrl+Alt+Shift+Esc",
	})

	var endPayload map[string]any
	for {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		if f.Type == TypeEnd {
			_ = json.Unmarshal(f.Payload, &endPayload)
			break
		}
	}
	if locker.calls.Load() < 2 {
		t.Fatalf("expected primary + retry LockNow calls when lock fails, got %d", locker.calls.Load())
	}
	if endPayload["lock_confirmed"] != false {
		t.Fatalf("expected lock_confirmed=false audit marker in TypeEnd, got %v", endPayload)
	}
}

func TestPolicyRejectionWithPrivacyLocksClosesAgentAndAllowsReconnect(t *testing.T) {
	var agents []*fakeAgentLink
	var mu sync.Mutex
	locker := &fakeLocker{}
	starter := &fakeStarter{
		onStart: func(ctx context.Context, opts AgentStartOptions) (AgentLink, error) {
			a := newFakeAgentLink()
			mu.Lock()
			idx := len(agents)
			agents = append(agents, a)
			mu.Unlock()
			if idx == 0 {
				// First attempt: legacy V1 host rejected by policy while privacy=true.
				a.in <- JSONFrame(TypeCaptureHello, map[string]any{
					"video_protocol": []int{1},
					"privacy":        "overlay",
				})
			} else {
				// Second attempt: V2 HEVC host succeeds immediately after first cleanup.
				a.in <- JSONFrame(TypeCaptureHello, map[string]any{
					"video_protocol": []int{2},
					"video_encoders": testHostEncoders(),
					"privacy":        "overlay",
				})
			}
			a.in <- JSONFrame(TypeDisplays, map[string]any{
				"displays": []map[string]any{{"id": 1, "w": 1920, "h": 1080, "scale": 1.0, "main": true}},
			})
			return a, nil
		},
	}

	pol := video.PolicyFromAllowed(video.CodecHEVC)
	_, addr := startTestManager(t, Deps{
		Agent:       starter,
		Locker:      locker,
		VideoPolicy: &pol,
	})

	// 1. First connection rejected by policy -> must lock & close agent 0.
	c1, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial 1: %v", err)
	}
	_, _ = c1.Write(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "reject-privacy-1",
		"video_protocol": []int{2},
	}).Encode())
	f1 := readFrameTimeout(t, c1, controllerReadLimit)
	_ = c1.Close()
	if f1.Type != TypeReject {
		t.Fatalf("expected TypeReject, got %d", f1.Type)
	}
	if !agents[0].closed.Load() {
		t.Fatal("agent 0 was not closed on policy rejection")
	}
	if locker.calls.Load() < 1 {
		t.Fatal("expected workstation lock before releasing privacy shield on policy rejection")
	}

	// 2. Immediate reconnect MUST succeed (no stuck session or busy lock).
	time.Sleep(20 * time.Millisecond)
	c2, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial 2: %v", err)
	}
	defer c2.Close()
	_, _ = c2.Write(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "reconnect-ok",
		"video_protocol": []int{2},
	}).Encode())
	f2 := readFrameTimeout(t, c2, controllerReadLimit)
	if f2.Type != TypeReady {
		t.Fatalf("expected TypeReady on reconnect, got %d", f2.Type)
	}
	var ready map[string]any
	_ = json.Unmarshal(f2.Payload, &ready)
	if ready["privacy"] != "overlay" {
		t.Fatalf("expected truthful ready.privacy='overlay', got %v", ready["privacy"])
	}
}

func TestComputeNegotiatedMaxEdgeAndConfigClamp(t *testing.T) {
	// 1. 4K display with 1080p controller choice -> clamped to 1920 (not default 2560!).
	if got := computeNegotiatedMaxEdge(3840, 2160, 2560, 1920, 1080); got != 1920 {
		t.Fatalf("4K->1080p got %d, want 1920", got)
	}
	// 2. Portrait 2160x3840 display with 1920x1080 choice -> height cap binds -> long edge 1080!
	if got := computeNegotiatedMaxEdge(2160, 3840, 2560, 1920, 1080); got != 1080 {
		t.Fatalf("portrait 2160x3840->1920x1080 got %d, want 1080", got)
	}
	// 3. Ultrawide 3440x1440 with 1920x1080 choice -> width cap binds -> long edge 1920.
	if got := computeNegotiatedMaxEdge(3440, 1440, 2560, 1920, 1080); got != 1920 {
		t.Fatalf("ultrawide 3440x1440->1920x1080 got %d, want 1920", got)
	}
	// 4. User lower max_edge=1280 still wins over 1920 negotiated ceiling.
	if got := computeNegotiatedMaxEdge(3840, 2160, 1280, 1920, 1080); got != 1280 {
		t.Fatalf("user cap 1280 got %d, want 1280", got)
	}
	// 5. clampConfigMaxEdge clamps over-ceiling TypeConfig max_edge.
	clamped := clampConfigMaxEdge([]byte(`{"bitrate":4000000,"max_edge":3840}`), 1920)
	var m map[string]int
	if err := json.Unmarshal(clamped, &m); err != nil || m["max_edge"] != 1920 || m["bitrate"] != 4000000 {
		t.Fatalf("unexpected clamped config: %s", string(clamped))
	}
}

func TestPrivacyCrashWatchdogReportsUnconfirmedLock(t *testing.T) {
	agent := newFakeAgentLink()
	locker := &failingLocker{}
	starter := &fakeStarter{
		onStart: func(ctx context.Context, opts AgentStartOptions) (AgentLink, error) {
			agent.in <- JSONFrame(TypeCaptureHello, map[string]any{
				"video_protocol": []int{1, 2},
				"video_encoders": testHostEncoders(),
				"privacy":        "overlay",
			})
			agent.in <- JSONFrame(TypeDisplays, map[string]any{
				"displays": []map[string]any{{"id": 1, "w": 1920, "h": 1080, "scale": 1.0, "main": true}},
			})
			return agent, nil
		},
	}

	_, addr := startTestManager(t, Deps{
		Agent:  starter,
		Locker: locker,
	})
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "crash-unconfirmed-test",
		"video_protocol": []int{1, 2},
	}).Encode())
	readyF := readFrameTimeout(t, conn, controllerReadLimit)
	var ready map[string]any
	_ = json.Unmarshal(readyF.Payload, &ready)
	if ready["privacy"] != "overlay" {
		t.Fatalf("expected truthful ready.privacy='overlay', got %v", ready["privacy"])
	}

	_ = agent.Close()
	for {
		ef := readFrameTimeout(t, conn, controllerReadLimit)
		if ef.Type == TypeEnd {
			var end map[string]any
			_ = json.Unmarshal(ef.Payload, &end)
			reason, _ := end["reason"].(string)
			if !strings.Contains(reason, "UNCONFIRMED") || strings.Contains(reason, "(workstation locked)") {
				t.Fatalf("crash with failed locker must NOT claim locked, got reason=%q", reason)
			}
			break
		}
	}
}

func TestHostRuntimeEncodeFailureFallbackAndStaleRejection(t *testing.T) {
	agent := newFakeAgentLink()
	starter := &fakeStarter{
		onStart: func(ctx context.Context, opts AgentStartOptions) (AgentLink, error) {
			agent.in <- JSONFrame(TypeCaptureHello, map[string]any{
				"video_protocol": []int{1, 2},
				"video_encoders": testHostEncoders(),
				"privacy":        "none",
			})
			agent.in <- JSONFrame(TypeDisplays, map[string]any{
				"displays": []map[string]any{{"id": 1, "w": 1920, "h": 1080, "scale": 1.0, "main": true}},
			})
			return agent, nil
		},
	}

	_, addr := startTestManager(t, Deps{Agent: starter})
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	privacyOff := false
	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "runtime-fail-test",
		"privacy":        privacyOff,
		"video_protocol": []int{1, 2},
	}).Encode())
	_ = readFrameTimeout(t, conn, controllerReadLimit) // Ready
	<-agent.out                                        // PrivacyControl

	_, _ = conn.Write(JSONFrame(TypeVideoCapabilities, testControllerCaps(video.PrefAuto)).Encode())
	<-agent.out // TypeVideoSelect(hevc, min_gen=1)

	// Establish active gen=1 HEVC stream.
	agent.in <- JSONFrame(TypeVideoConfig, video.Config{
		Generation: 1, Codec: video.CodecHEVC, CodecID: video.CodecIDHEVC,
		Profile: video.ProfileMain, Width: 1920, Height: 1080, FPS: 60,
		Bitrate: 6_000_000, BitDepth: 8, Chroma: video.Chroma420, LowLatency: true,
	})
	_ = readFrameTimeout(t, conn, controllerReadLimit) // TypeVideoConfig(1)

	// Stale wrong-codec and wrong-generation runtime failures MUST be ignored!
	agent.in <- JSONFrame(TypeError, map[string]any{
		"code":       "encoder_runtime_failed",
		"codec":      video.CodecH264,
		"generation": 1,
		"detail":     "stale codec",
	})
	agent.in <- JSONFrame(TypeError, map[string]any{
		"code":       "encoder_runtime_failed",
		"codec":      video.CodecHEVC,
		"generation": 99,
		"detail":     "future gen",
	})
	select {
	case f := <-agent.out:
		if f.Type == TypeVideoSelect {
			t.Fatalf("stale runtime failure unexpectedly triggered TypeVideoSelect: %s", string(f.Payload))
		}
	case <-time.After(60 * time.Millisecond):
	}

	// Matching active gen=1 HEVC runtime failure MUST trigger fallback to H.264 min_gen=2!
	agent.in <- JSONFrame(TypeError, map[string]any{
		"code":       "encoder_runtime_failed",
		"codec":      video.CodecHEVC,
		"generation": 1,
		"detail":     "ProcessInput GPU reset",
	})
	deadline := time.After(2 * time.Second)
	for {
		select {
		case f := <-agent.out:
			if f.Type == TypeVideoSelect {
				sel, err := video.ParseSelect(f.Payload)
				if err != nil {
					t.Fatalf("ParseSelect: %v", err)
				}
				if sel.Codec != video.CodecH264 || sel.MinGeneration != 2 {
					t.Fatalf("expected fallback to h264 min_gen=2, got %+v", sel)
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for runtime-failure fallback TypeVideoSelect")
		}
	}
}

type fakeConsole struct {
	fakeLocker
	sid     uint32
	current *atomic.Uint32
}

func (c *fakeConsole) consoleSession() uint32      { return c.sid }
func (c *fakeConsole) consoleSessionChanged() bool { return c.current.Load() != c.sid }

type fakeConsoleBinder struct {
	fakeLocker
	current atomic.Uint32
}

func (b *fakeConsoleBinder) bindConsole() (Locker, error) {
	return &fakeConsole{sid: b.current.Load(), current: &b.current}, nil
}

type fakeCover struct {
	session uint32
	closed  chan bool
}

func (c *fakeCover) Session() uint32 { return c.session }
func (c *fakeCover) Close(lock bool) { c.closed <- lock }

type coveringStarter struct {
	fakeStarter
	covers []*fakeCover
}

func (s *coveringStarter) CoverDisconnected(_ context.Context, skip map[uint32]SessionCover) []SessionCover {
	var out []SessionCover
	for _, c := range s.covers {
		if skip[c.session] == nil && len(c.closed) == 0 {
			out = append(out, c)
		}
	}
	return out
}

func TestSignInToCoveredSessionKeepsItUnlocked(t *testing.T) {
	for _, covered := range []bool{true, false} {
		binder := &fakeConsoleBinder{}
		binder.current.Store(5)
		cover := &fakeCover{session: 1, closed: make(chan bool, 4)}
		starter := &coveringStarter{}
		if covered {
			starter.covers = []*fakeCover{cover}
		}
		links := make(chan *fakeAgentLink, 2)
		signedIn := make(chan bool, 2)
		starter.onStart = func(_ context.Context, opts AgentStartOptions) (AgentLink, error) {
			agent := newFakeAgentLink()
			agent.in <- JSONFrame(TypeCaptureHello, map[string]any{
				"privacy":        "overlay",
				"video_protocol": []int{1, 2},
				"video_encoders": testHostEncoders(),
			})
			agent.in <- JSONFrame(TypeDisplays, map[string]any{
				"displays": []map[string]any{{"id": 1, "w": 1920, "h": 1080, "scale": 1.0, "main": true}},
				"virtual":  false,
			})
			signedIn <- opts.SignedIn
			links <- agent
			return agent, nil
		}
		_, addr := startTestManager(t, Deps{Agent: starter, Locker: binder})
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{
			"version": ProtocolVersion, "name": "sign-in", "video_protocol": []int{1, 2},
		}).Encode())
		if f := readFrameTimeout(t, conn, controllerReadLimit); f.Type != TypeReady {
			t.Fatalf("expected TypeReady, got %d", f.Type)
		}
		<-signedIn
		first := <-links

		// The password goes in: the console moves to session 1 and the agent dies.
		binder.current.Store(1)
		_ = first.Close()
		select {
		case got := <-signedIn:
			if got != covered {
				t.Fatalf("covered=%v: restarted agent has SignedIn=%v", covered, got)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("agent was not restarted")
		}
		if covered {
			select {
			case lock := <-cover.closed:
				if lock {
					t.Fatal("releasing the cover must not lock the signed-in session")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("cover was not released once privacy was engaged")
			}
		}
		_ = conn.Close()
	}
}

type unusedHelper struct{}

func (unusedHelper) StartUserHelper(context.Context, UserHelperOptions) (AgentLink, error) {
	return nil, net.ErrClosed
}

func TestLockScreenFirstPageIsReportedAndCanBeUnlocked(t *testing.T) {
	agent := newFakeAgentLink()
	starter := &fakeStarter{onStart: func(context.Context, AgentStartOptions) (AgentLink, error) {
		agent.in <- JSONFrame(TypeUserState, map[string]any{"desktop": "default", "locked": true})
		agent.in <- JSONFrame(TypeCaptureHello, map[string]any{
			"privacy": "overlay", "video_protocol": []int{1, 2}, "video_encoders": testHostEncoders(),
		})
		agent.in <- JSONFrame(TypeDisplays, map[string]any{
			"displays": []map[string]any{{"id": 1, "w": 1920, "h": 1080, "scale": 1.0, "main": true}},
		})
		return agent, nil
	}}
	var sas atomic.Int32
	_, addr := startTestManager(t, Deps{Agent: starter, UserHelper: unusedHelper{}, Locker: &fakeLocker{},
		SendSAS: func() error { sas.Add(1); return nil }})
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()
	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{
		"version": ProtocolVersion, "name": "curtain", "video_protocol": []int{1, 2},
	}).Encode())
	if f := readFrameTimeout(t, conn, controllerReadLimit); f.Type != TypeReady {
		t.Fatalf("expected TypeReady, got %d", f.Type)
	}
	for {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		if f.Type != TypeUserState {
			continue
		}
		var st struct {
			Desktop string `json:"desktop"`
			Locked  bool   `json:"locked"`
		}
		if json.Unmarshal(f.Payload, &st) != nil || !st.Locked || st.Desktop != "" {
			t.Fatalf("lock screen reported as %s", f.Payload)
		}
		break
	}
	_, _ = conn.Write((Frame{Type: TypeUnlock, Payload: []byte("pw")}).Encode())
	for {
		select {
		case f := <-agent.out:
			if f.Type != TypeUnlock {
				continue
			}
			// The first page ignores it: Ctrl+Alt+Del comes again.
			for deadline := time.Now().Add(3 * time.Second); sas.Load() < 2; {
				if time.Now().After(deadline) {
					t.Fatalf("Ctrl+Alt+Del sent %d times", sas.Load())
				}
				time.Sleep(50 * time.Millisecond)
			}
			return
		case <-time.After(3 * time.Second):
			t.Fatal("the password did not reach the agent")
		}
	}
}

func TestDisplayHelloSeedsVideoRateUntilConfig(t *testing.T) {
	r := &run{askedHz: 120, curBitrate: 4000000}
	choice := video.Choice{Width: 1920, Height: 1080, FPS: 120}
	if r.requestedFPS() != 120 || r.buildVideoSelect(choice).FPS != 120 {
		t.Fatal("first selection ignored 120 Hz hello")
	}
	choice.FPS = 60
	if r.buildVideoSelect(choice).FPS != 60 {
		t.Fatal("hello exceeded codec limit")
	}
	r.askedHz = 30
	if r.buildVideoSelect(choice).FPS != 30 {
		t.Fatal("30 Hz hello overridden")
	}
	r.config = []byte(`{"fps":60}`)
	if r.requestedFPS() != 60 || r.buildVideoSelect(choice).FPS != 60 {
		t.Fatal("config must override hello")
	}
}
