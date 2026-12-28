package session

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/macremote"
	"github.com/calabinet/calabi/apps/client/internal/remote/video"
)

type v2Capture struct {
	fakeCapture
	hello map[string]any
}

func (c *v2Capture) Start(ctx context.Context) (CaptureLink, error) {
	l := &fakeLink{rec: c.rec, frames: make(chan Frame, 128)}
	if c.hello != nil {
		l.frames <- JSONFrame(TypeCaptureHello, c.hello)
	}
	l.frames <- JSONFrame(TypeDisplays, map[string]any{
		"displays": []map[string]any{{"id": 1, "w": 1920, "h": 1080, "scale": 1, "main": true}},
	})
	c.mu.Lock()
	c.links = append(c.links, l)
	c.mu.Unlock()
	c.rec.add("capture-start")
	return l, nil
}

func sampleHostEncoders() []video.CodecCapability {
	modes := []video.Mode{
		{Width: 3840, Height: 2160, FPS: 30},
		{Width: 2560, Height: 1440, FPS: 60},
		{Width: 1920, Height: 1080, FPS: 120},
	}
	return []video.CodecCapability{
		{
			Codec: video.CodecHEVC, Profiles: []string{video.ProfileMain},
			BitDepths: []int{8}, Chroma: []string{video.Chroma420},
			Acceleration: video.AccelHardware, LowLatency: true, Modes: modes,
		},
		{
			Codec: video.CodecH264, Profiles: []string{video.ProfileMain},
			BitDepths: []int{8}, Chroma: []string{video.Chroma420},
			Acceleration: video.AccelHardware, LowLatency: true, Modes: modes,
		},
	}
}

func sampleCapabilities(pref string) video.Capabilities {
	modes := []video.Mode{
		{Width: 3840, Height: 2160, FPS: 30},
		{Width: 2560, Height: 1440, FPS: 60},
		{Width: 1920, Height: 1080, FPS: 120},
	}
	return video.Capabilities{
		Version:       video.ProtocolV2,
		FrameVersions: []int{video.ProtocolV1, video.ProtocolV2},
		Preference:    pref,
		Decoders: []video.CodecCapability{
			{
				Codec: video.CodecHEVC, Profiles: []string{video.ProfileMain},
				BitDepths: []int{8}, Chroma: []string{video.Chroma420},
				Acceleration: video.AccelHardware, LowLatency: true, Modes: modes,
			},
			{
				Codec: video.CodecH264, Profiles: []string{video.ProfileMain, video.ProfileHigh},
				BitDepths: []int{8}, Chroma: []string{video.Chroma420},
				Acceleration: video.AccelHardware, LowLatency: true, Modes: modes,
			},
		},
	}
}

func newV2Env(t *testing.T, policy *video.Policy) (*env, *v2Capture) {
	t.Helper()
	e := newEnv(t)
	vc := &v2Capture{
		fakeCapture: fakeCapture{rec: e.rec},
		hello: map[string]any{
			"pid":            999,
			"version":        1,
			"video_protocol": []int{1, 2},
			"video_encoders": sampleHostEncoders(),
		},
	}
	e.m.d.Capture = vc
	if policy != nil {
		e.m.d.VideoPolicy = policy
	}
	return e, vc
}

func waitForSent(t *testing.T, l *fakeLink, typ byte, count int) []Frame {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := l.sentOfType(typ); len(got) >= count {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d frame(s) of type %d; got %d", count, typ, len(l.sentOfType(typ)))
	return nil
}

func TestVideoV2HandshakeNoEarlyStartAndDataFlow(t *testing.T) {
	e, vc := newV2Env(t, nil)
	e.run()
	e.enable()

	c := e.dial()
	c.send(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "v2-ctl",
		"video_protocol": []int{1, 2},
	}))
	readyFrame := c.next(TypeReady)
	var ready map[string]any
	if err := json.Unmarshal(readyFrame.Payload, &ready); err != nil {
		t.Fatalf("unmarshal ready: %v", err)
	}
	if got, _ := ready["video_protocol"].(float64); int(got) != video.ProtocolV2 {
		t.Fatalf("ready video_protocol = %v, want 2", ready["video_protocol"])
	}

	link := vc.last()
	// Constraint 3: prepareCapture MUST NOT send legacy TypeConfig or TypeKeyframe before VideoCapabilities/VideoSelect.
	if got := link.sentOfType(TypeConfig); len(got) != 0 {
		t.Fatalf("V2 prepareCapture sent legacy TypeConfig prematurely: %d", len(got))
	}
	if got := link.sentOfType(TypeKeyframe); len(got) != 0 {
		t.Fatalf("V2 prepareCapture sent TypeKeyframe prematurely: %d", len(got))
	}

	// Controller sends TypeVideoCapabilities -> daemon sends TypeVideoSelect(hevc, min_generation=1).
	c.send(JSONFrame(TypeVideoCapabilities, sampleCapabilities(video.PrefAuto)))
	sels := waitForSent(t, link, TypeVideoSelect, 1)
	sel, err := video.ParseSelect(sels[0].Payload)
	if err != nil {
		t.Fatalf("ParseSelect: %v", err)
	}
	if sel.Codec != video.CodecHEVC || sel.MinGeneration != 1 {
		t.Fatalf("unexpected first select: %+v", sel)
	}

	// Capture emits TypeVideoConfig(gen=1) and TypeVideoV2(gen=1, hevc).
	cfg1 := video.Config{
		Generation: 1, Codec: video.CodecHEVC, CodecID: video.CodecIDHEVC, Profile: video.ProfileMain,
		Width: 1920, Height: 1080, FPS: 60, Bitrate: 5_000_000, BitDepth: 8, Chroma: video.Chroma420, LowLatency: true,
	}
	link.frames <- JSONFrame(TypeVideoConfig, cfg1)

	// Stray V1 TypeVideo and wrong-generation V2 frame must be dropped; matching gen=1 passes.
	v1Raw, _ := video.EncodeV1Frame(video.V1Header{DisplayID: 1, Sequence: 1, PTSUs: 10, Flags: video.FlagKeyframe}, []byte{0x00, 0x00, 0x00, 0x01, 0x65})
	link.frames <- Frame{Type: TypeVideo, Payload: v1Raw}
	staleV2, _ := video.EncodeV2Frame(video.V2Header{DisplayID: 1, Sequence: 2, PTSUs: 20, Flags: video.FlagKeyframe, CodecID: video.CodecIDHEVC, Generation: 99}, []byte{1, 2})
	link.frames <- Frame{Type: TypeVideoV2, Payload: staleV2}
	goodV2, _ := video.EncodeV2Frame(video.V2Header{DisplayID: 1, Sequence: 3, PTSUs: 30, Flags: video.FlagKeyframe, CodecID: video.CodecIDHEVC, Generation: 1}, []byte{0x00, 0x00, 0x00, 0x01, 0x26})
	link.frames <- Frame{Type: TypeVideoV2, Payload: goodV2}

	gotCfg := c.next(TypeVideoConfig)
	parsedCfg, err := video.ParseConfig(gotCfg.Payload)
	if err != nil || parsedCfg.Generation != 1 || parsedCfg.Codec != video.CodecHEVC {
		t.Fatalf("unexpected forwarded video_config: %+v err=%v", parsedCfg, err)
	}
	gotVid := c.next(TypeVideoV2)
	hdr, _, err := video.DecodeV2Frame(gotVid.Payload)
	if err != nil || hdr.Generation != 1 || hdr.Sequence != 3 || hdr.CodecID != video.CodecIDHEVC {
		t.Fatalf("unexpected forwarded video_v2: %+v err=%v", hdr, err)
	}

	// Controller sends TypeVideoReady and TypeVideoFeedback (Phase 1: log-only, must NOT send another TypeVideoSelect).
	c.send(JSONFrame(TypeVideoReady, video.Ready{Generation: 1, Codec: video.CodecHEVC, Acceleration: video.AccelHardware, FirstFrameMs: 80}))
	c.send(JSONFrame(TypeVideoFeedback, video.Feedback{Generation: 1, IntervalMs: 1000, ReceivedFrames: 60, DecodedFrames: 60, RenderedFrames: 60, DecodeP95Us: 3000, QueueDepth: 1, DroppedFrames: 0}))
	c.send(Frame{Type: TypePing})
	c.next(TypePong)
	if len(link.sentOfType(TypeVideoSelect)) != 1 {
		t.Fatalf("feedback must not trigger codec switch; selects=%d", len(link.sentOfType(TypeVideoSelect)))
	}
	_ = c.conn.Close()
}

func TestVideoV2FallbackAndCaptureLostMinGeneration(t *testing.T) {
	e, vc := newV2Env(t, nil)
	e.run()
	e.enable()

	c := e.dial()
	c.send(JSONFrame(TypeHello, map[string]any{"version": ProtocolVersion, "name": "v2-fb", "video_protocol": []int{1, 2}}))
	c.next(TypeReady)
	link1 := vc.last()

	c.send(JSONFrame(TypeVideoCapabilities, sampleCapabilities(video.PrefAuto)))
	waitForSent(t, link1, TypeVideoSelect, 1)

	// Capture emits gen=2 directly (capture owns generation increment).
	link1.frames <- JSONFrame(TypeVideoConfig, video.Config{
		Generation: 2, Codec: video.CodecHEVC, CodecID: video.CodecIDHEVC, Profile: video.ProfileMain,
		Width: 1920, Height: 1080, FPS: 60, Bitrate: 5_000_000, BitDepth: 8, Chroma: video.Chroma420, LowLatency: true,
	})
	c.next(TypeVideoConfig)

	// Stale fallback (gen=1 < lastForwardedGen=2) MUST be ignored.
	c.send(JSONFrame(TypeVideoFallback, video.Fallback{
		Generation: 1, FailedCodec: video.CodecHEVC, Reason: video.ReasonFirstFrameTimeout, Retryable: true,
	}))
	c.send(Frame{Type: TypePing})
	c.next(TypePong)
	if len(link1.sentOfType(TypeVideoSelect)) != 1 {
		t.Fatalf("stale fallback triggered select")
	}

	// Active fallback (gen=2) MUST switch to H.264 with min_generation = lastForwardedGen + 1 = 3.
	c.send(JSONFrame(TypeVideoFallback, video.Fallback{
		Generation: 2, FailedCodec: video.CodecHEVC, Reason: video.ReasonFirstFrameTimeout, Retryable: true,
	}))
	sels := waitForSent(t, link1, TypeVideoSelect, 2)
	sel2, err := video.ParseSelect(sels[1].Payload)
	if err != nil {
		t.Fatalf("ParseSelect #2: %v", err)
	}
	if sel2.Codec != video.CodecH264 || sel2.MinGeneration != 3 {
		t.Fatalf("fallback select = %+v, want h264 min_generation=3", sel2)
	}

	// Capture emits gen=3 H.264.
	link1.frames <- JSONFrame(TypeVideoConfig, video.Config{
		Generation: 3, Codec: video.CodecH264, CodecID: video.CodecIDH264, Profile: video.ProfileMain,
		Width: 1920, Height: 1080, FPS: 60, Bitrate: 5_000_000, BitDepth: 8, Chroma: video.Chroma420, LowLatency: true,
	})
	c.next(TypeVideoConfig)

	// Simulate captureLost: kill link1, verify restarted capture receives TypeVideoSelect with min_generation = 4!
	link1.kill()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if vc.last() != link1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	link2 := vc.last()
	if link2 == link1 {
		t.Fatal("capture did not restart")
	}
	selsRestart := waitForSent(t, link2, TypeVideoSelect, 1)
	sel3, err := video.ParseSelect(selsRestart[0].Payload)
	if err != nil {
		t.Fatalf("ParseSelect after restart: %v", err)
	}
	if sel3.Codec != video.CodecH264 || sel3.MinGeneration != 4 {
		t.Fatalf("restart select = %+v, want h264 min_generation=4", sel3)
	}
	if len(link2.sentOfType(TypeConfig)) != 0 {
		t.Fatalf("restart in V2 mode sent legacy TypeConfig")
	}
	_ = c.conn.Close()
}

func TestVideoV2PolicyRejectsLegacyControllerWithoutStartingCapture(t *testing.T) {
	onlyHEVC := video.PolicyFromAllowed(video.CodecHEVC)
	e, _ := newV2Env(t, &onlyHEVC)
	e.run()
	e.enable()

	c := e.dial()
	// Legacy V1 controller omits video_protocol.
	c.send(JSONFrame(TypeHello, map[string]any{"version": ProtocolVersion, "name": "legacy-ctl"}))
	rej := c.next(TypeReject)
	var body map[string]any
	_ = json.Unmarshal(rej.Payload, &body)
	if body["code"] != video.CodeCodecPolicy {
		t.Fatalf("reject code = %v, want %s", body["code"], video.CodeCodecPolicy)
	}
	if e.rec.count("guard-start") != 0 || e.rec.count("capture-start") != 0 {
		t.Fatalf("policy rejection must happen before guard/capture start: %v", e.rec.all())
	}
	_ = c.conn.Close()
}

func TestVideoV2RejectsControllerSendingTypeVideoSelect(t *testing.T) {
	e, _ := newV2Env(t, nil)
	e.run()
	e.enable()

	c := e.dial()
	c.send(JSONFrame(TypeHello, map[string]any{"version": ProtocolVersion, "name": "bad-ctl", "video_protocol": []int{1, 2}}))
	c.next(TypeReady)
	// Controller MUST NOT send TypeVideoSelect (24).
	c.send(JSONFrame(TypeVideoSelect, video.Select{
		Codec: video.CodecH264, Profile: video.ProfileMain, MinGeneration: 1, FPS: 60, Bitrate: 5_000_000, MaxEdge: 1920, KeyframeSeconds: 10,
	}))
	end := c.next(TypeEnd)
	if !json.Valid(end.Payload) {
		t.Fatalf("expected valid end frame")
	}
	_ = c.conn.Close()
}

func TestVideoV2LoginWindowNeverReturnsVideoProtocol2(t *testing.T) {
	e, _ := newV2Env(t, nil)
	e.m.d.ConsoleUID = func() (int, error) { return 0, macremote.ErrNoConsoleUser }
	ss1, ss2 := net.Pipe()
	t.Cleanup(func() { ss1.Close(); ss2.Close() })
	e.m.d.DialScreenSharing = func() (net.Conn, error) { return ss1, nil }
	_ = e.store.Save(Settings{Enabled: true, EnabledUID: 501, LoginWindow: true})
	e.m.mu.Lock()
	e.m.enabled = true
	e.m.mu.Unlock()
	e.run()
	waitFor(t, "listening", func() bool { return e.m.ListenAddr() != "" })

	c := e.dial()
	c.send(JSONFrame(TypeHello, map[string]any{"version": ProtocolVersion, "name": "v2-login", "video_protocol": []int{1, 2}}))
	readyFrame := c.next(TypeReady)
	var ready map[string]any
	if err := json.Unmarshal(readyFrame.Payload, &ready); err != nil {
		t.Fatalf("unmarshal login ready: %v", err)
	}
	if ready["mode"] != "login" {
		t.Fatalf("mode = %v, want login", ready["mode"])
	}
	if _, has := ready["video_protocol"]; has {
		t.Fatalf("login window mode MUST NOT return video_protocol: %v", ready)
	}
	_ = c.conn.Close()
}

func TestOutQueueVideoV2DroppableAndConfigEvictsOldVideo(t *testing.T) {
	q := newOutQueue(4)
	if ok, ev := q.push(Frame{Type: TypeVideoV2, Payload: make([]byte, 24)}, true); !ok || ev {
		t.Fatalf("push v2 #1 failed")
	}
	if ok, ev := q.push(Frame{Type: TypePing}, false); !ok || ev {
		t.Fatalf("push ping failed")
	}
	if ok, ev := q.push(Frame{Type: TypeVideoV2, Payload: make([]byte, 24)}, true); !ok || ev {
		t.Fatalf("push v2 #2 failed")
	}
	// Push TypeVideoConfig while NOT full -> MUST proactively evict both V2 video frames, keep TypePing, and NOT flag congestion eviction!
	if ok, ev := q.push(Frame{Type: TypeVideoConfig, Payload: []byte("{}")}, false); !ok || ev {
		t.Fatalf("push TypeVideoConfig: ok=%v evictedVideo=%v, want (true, false)", ok, ev)
	}
	f1, _ := q.pop()
	f2, _ := q.pop()
	if f1.Type != TypePing || f2.Type != TypeVideoConfig {
		t.Fatalf("expected [TypePing, TypeVideoConfig] after config eviction, got [%d, %d]", f1.Type, f2.Type)
	}

	// Fill queue to capacity with TypeVideoV2 -> extra droppable V2 refused; non-droppable control frame evicts V2 and reports evictedVideo=true.
	for i := 0; i < 4; i++ {
		if ok, _ := q.push(Frame{Type: TypeVideoV2, Payload: make([]byte, 24)}, true); !ok {
			t.Fatalf("fill %d failed", i)
		}
	}
	if ok, _ := q.push(Frame{Type: TypeVideoV2, Payload: make([]byte, 24)}, true); ok {
		t.Fatalf("droppable TypeVideoV2 should be refused when full")
	}
	if ok, ev := q.push(Frame{Type: TypePong}, false); !ok || !ev {
		t.Fatalf("control frame on full V2 queue: ok=%v ev=%v, want (true, true)", ok, ev)
	}
}
