package session

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/calabinet/calabi/apps/client/internal/remote/video"
)

func sampleDualEncoders() []video.CodecCapability {
	modes := []video.Mode{{Width: 2560, Height: 1440, FPS: 60}, {Width: 3840, Height: 2160, FPS: 60}}
	return []video.CodecCapability{
		{Codec: video.CodecHEVC, Profiles: []string{video.ProfileMain}, BitDepths: []int{8}, Chroma: []string{video.Chroma420}, Acceleration: video.AccelHardware, LowLatency: true, Modes: modes},
		{Codec: video.CodecH264, Profiles: []string{video.ProfileMain, video.ProfileHigh}, BitDepths: []int{8}, Chroma: []string{video.Chroma420}, Acceleration: video.AccelHardware, LowLatency: true, Modes: modes},
	}
}

func sampleDualCaps(pref string) video.Capabilities {
	modes := []video.Mode{{Width: 2560, Height: 1440, FPS: 60}, {Width: 3840, Height: 2160, FPS: 60}}
	return video.Capabilities{
		Version:       video.ProtocolV2,
		FrameVersions: []int{video.ProtocolV1, video.ProtocolV2},
		Preference:    pref,
		Decoders: []video.CodecCapability{
			{Codec: video.CodecHEVC, Profiles: []string{video.ProfileMain}, BitDepths: []int{8}, Chroma: []string{video.Chroma420}, Acceleration: video.AccelHardware, LowLatency: true, Modes: modes},
			{Codec: video.CodecH264, Profiles: []string{video.ProfileMain, video.ProfileHigh}, BitDepths: []int{8}, Chroma: []string{video.Chroma420}, Acceleration: video.AccelHardware, LowLatency: true, Modes: modes},
		},
	}
}

func TestSupersededSelectionConsumesOnlyContiguousGenerations(t *testing.T) {
	for _, rapid := range []bool{false, true} {
		a := newFakeAgentLink()
		r := run{m: NewManager(Deps{}), link: a, out: newOutQueue(16),
			videoProto: video.ProtocolV2, agentEncoders: sampleDualEncoders(), displayW: 1920, displayH: 1080}
		request := func(codec string) {
			t.Helper()
			if why := r.fromController(JSONFrame(TypeVideoCapabilities, sampleDualCaps(codec))); why != "" {
				t.Fatal(why)
			}
		}
		config := func(id uint64, gen uint32, codec string) {
			t.Helper()
			cfg := video.Config{Generation: gen, Codec: codec, CodecID: video.CodecID(codec), Profile: video.ProfileMain,
				Width: 1280, Height: 720, FPS: 60, Bitrate: 6000000, BitDepth: 8, Chroma: video.Chroma420, LowLatency: true}
			r.fromAgent(JSONFrame(TypeVideoConfig, struct {
				video.Config
				SelectionID uint64 `json:"selection_id"`
			}{cfg, id}))
		}
		request(video.CodecHEVC)
		config(1, 1, video.CodecHEVC)
		request(video.CodecH264)
		want := video.CodecH264
		if rapid {
			want = video.CodecHEVC
			request(want)
		}
		if r.videoSelect.Codec != want || r.selectionID != map[bool]uint64{false: 2, true: 3}[rapid] {
			t.Fatalf("lost final request: %+v", r.videoSelect)
		}
		config(1, 9, video.CodecHEVC) // bogus jump must not advance either counter
		config(1, 2, video.CodecHEVC) // late resize, including same-codec A -> B -> A
		if r.lastObservedGen != 2 || r.lastForwardedGen != 1 {
			t.Fatalf("observed=%d forwarded=%d", r.lastObservedGen, r.lastForwardedGen)
		}
		gen := uint32(3)
		if rapid {
			config(2, gen, video.CodecH264)
			gen++
		}
		config(r.selectionID, gen, want)
		config(1, 1, video.CodecHEVC)
		if r.lastForwardedGen != gen || r.activeCodec != want || !r.needKey {
			t.Fatalf("failed to resume %s at generation %d: %d %s", want, gen, r.lastForwardedGen, r.activeCodec)
		}
	}
}

func TestOnlyConfirmedDisplayChangesGeometry(t *testing.T) {
	r := run{link: newFakeAgentLink(), out: newOutQueue(4)}
	displays := []map[string]any{
		{"id": 1, "w": 1920, "h": 1080, "main": true},
		{"id": 2, "w": 1080, "h": 1920},
	}
	announce := func(active int) {
		r.fromAgent(JSONFrame(TypeDisplays, map[string]any{"displays": displays, "active_display_id": active}))
	}
	announce(1)
	r.fromController(JSONFrame(TypeSelectDisplay, map[string]int{"id": 2}))
	if r.displayW != 1920 || r.displayH != 1080 {
		t.Fatal("unconfirmed request changed encoder limits")
	}
	announce(2)
	if r.displayW != 1080 || r.displayH != 1920 {
		t.Fatal("main display overrode actual capture target")
	}
}

func TestDetachedDisplayReturnsCorrelatedFailure(t *testing.T) {
	r := run{out: newOutQueue(4), displayIDs: map[uint32]bool{1: true}}
	r.fromController(JSONFrame(TypeSelectDisplay, map[string]int{"id": 2, "request_id": 17}))
	if len(r.out.frames) != 1 || r.out.frames[0].Type != TypeError {
		t.Fatal("missing display failure")
	}
	var e map[string]any
	if err := json.Unmarshal(r.out.frames[0].Payload, &e); err != nil || e["code"] != "display_switch_failed" ||
		e["display_id"] != float64(2) || e["request_id"] != float64(17) {
		t.Fatalf("wrong error: %s", r.out.frames[0].Payload)
	}
}

// T09: Runtime manual codec switch (HEVC -> H.264) works and preserves failed-codec exclusions.
func TestRuntimeManualCodecSwitchAndExclusionPersistence(t *testing.T) {
	a := newFakeAgentLink()
	r := run{
		m:             NewManager(Deps{}),
		link:          a,
		out:           newOutQueue(16),
		videoProto:    video.ProtocolV2,
		agentEncoders: sampleDualEncoders(),
		displayW:      1920,
		displayH:      1080,
	}

	// Initial auto negotiation picks HEVC gen>=1.
	if why := r.fromController(JSONFrame(TypeVideoCapabilities, sampleDualCaps(video.PrefAuto))); why != "" {
		t.Fatalf("initial caps failed: %s", why)
	}
	sel1Frame := <-a.out
	if sel1Frame.Type != TypeVideoSelect {
		t.Fatalf("want TypeVideoSelect, got %d", sel1Frame.Type)
	}
	var sel1 video.Select
	if err := json.Unmarshal(sel1Frame.Payload, &sel1); err != nil || sel1.Codec != video.CodecHEVC {
		t.Fatalf("expected initial HEVC, got %+v (%v)", sel1, err)
	}
	// Agent confirms gen=1 HEVC.
	r.fromAgent(JSONFrame(TypeVideoConfig, video.Config{
		Generation: 1, Codec: video.CodecHEVC, CodecID: video.CodecIDHEVC, Profile: video.ProfileMain,
		Width: 1920, Height: 1080, FPS: 60, Bitrate: 6000000, BitDepth: 8, Chroma: video.Chroma420, LowLatency: true,
	}))

	// Controller manually switches to H.264 via second TypeVideoCapabilities.
	if why := r.fromController(JSONFrame(TypeVideoCapabilities, sampleDualCaps(video.CodecH264))); why != "" {
		t.Fatalf("runtime switch failed: %s", why)
	}
	sel2Frame := <-a.out
	if sel2Frame.Type != TypeVideoSelect {
		t.Fatalf("want TypeVideoSelect for manual switch, got %d", sel2Frame.Type)
	}
	var sel2 video.Select
	if err := json.Unmarshal(sel2Frame.Payload, &sel2); err != nil || sel2.Codec != video.CodecH264 || sel2.MinGeneration != 2 {
		t.Fatalf("expected H.264 gen>=2, got %+v (%v)", sel2, err)
	}

	// Confirm gen=2 H.264, then simulate HEVC marked failed earlier so auto renegotiation won't loop back to HEVC.
	r.fromAgent(JSONFrame(TypeVideoConfig, video.Config{
		Generation: 2, Codec: video.CodecH264, CodecID: video.CodecIDH264, Profile: video.ProfileMain,
		Width: 1920, Height: 1080, FPS: 60, Bitrate: 6000000, BitDepth: 8, Chroma: video.Chroma420, LowLatency: true,
	}))
	r.noteFailedCodec(video.CodecHEVC)
	if why := r.fromController(JSONFrame(TypeVideoCapabilities, sampleDualCaps(video.PrefAuto))); why != "" {
		t.Fatalf("renegotiate auto failed: %s", why)
	}
	// Since HEVC is excluded and H.264 is already active with identical parameters, no switch back to HEVC occurs.
	if r.videoSelect.Codec != video.CodecH264 {
		t.Fatalf("failed codec HEVC was re-selected: %+v", r.videoSelect)
	}
}

// T10 & T14: Starting at 30 fps and small max_edge does not lock out upgrading to 60 fps and higher resolution later.
func TestUpgradeFPSAndResolutionAfterLowInitialConfig(t *testing.T) {
	a := newFakeAgentLink()
	r := run{
		m:             NewManager(Deps{}),
		link:          a,
		out:           newOutQueue(16),
		videoProto:    video.ProtocolV2,
		agentEncoders: sampleDualEncoders(),
		displayW:      2560,
		displayH:      1440,
	}

	// Controller sends initial low config (30 fps, 1280 max_edge) before capabilities.
	if why := r.fromController(JSONFrame(TypeConfig, map[string]int{"fps": 30, "max_edge": 1280, "bitrate": 3000000})); why != "" {
		t.Fatal(why)
	}
	if why := r.fromController(JSONFrame(TypeVideoCapabilities, sampleDualCaps(video.PrefAuto))); why != "" {
		t.Fatal(why)
	}
	selFrame := <-a.out
	var sel struct {
		video.Select
		CapFPS     int `json:"cap_fps"`
		CapMaxEdge int `json:"cap_max_edge"`
	}
	if err := json.Unmarshal(selFrame.Payload, &sel); err != nil {
		t.Fatal(err)
	}
	if sel.FPS != 30 || sel.MaxEdge != 1280 {
		t.Fatalf("initial target should respect user 30fps/1280, got fps=%d edge=%d", sel.FPS, sel.MaxEdge)
	}
	if sel.CapFPS != 60 || sel.CapMaxEdge < 2560 {
		t.Fatalf("capability ceiling should remain 60fps/2560, got cap_fps=%d cap_edge=%d", sel.CapFPS, sel.CapMaxEdge)
	}

	// Controller now upgrades to 60 fps and 2560 max_edge.
	if why := r.fromController(JSONFrame(TypeConfig, map[string]int{"fps": 60, "max_edge": 2560, "bitrate": 12000000})); why != "" {
		t.Fatal(why)
	}
	cfgFrame := <-a.out
	var forwarded map[string]int
	if err := json.Unmarshal(cfgFrame.Payload, &forwarded); err != nil || forwarded["fps"] != 60 || forwarded["max_edge"] != 2560 {
		t.Fatalf("upgrade was erroneously clamped: %v", forwarded)
	}
	// Agent emits VideoConfig at 2560x1440@60 -> must be accepted and forwarded!
	r.fromAgent(JSONFrame(TypeVideoConfig, video.Config{
		Generation: 1, Codec: video.CodecHEVC, CodecID: video.CodecIDHEVC, Profile: video.ProfileMain,
		Width: 2560, Height: 1440, FPS: 60, Bitrate: 12000000, BitDepth: 8, Chroma: video.Chroma420, LowLatency: true,
	}))
	if r.lastForwardedGen != 1 {
		t.Fatalf("upgraded 2560x1440@60 VideoConfig was rejected by fromAgent")
	}
}

// T08 & #8.3: Physical dimensions are not multiplied by DPI scale again.
func TestTakeDisplaysPreservesPhysicalPixelsWithoutDoubleDPI(t *testing.T) {
	r := run{m: NewManager(Deps{}), out: newOutQueue(8)}
	r.fromAgent(JSONFrame(TypeDisplays, map[string]any{
		"virtual": false,
		"displays": []map[string]any{
			{"id": 1, "w": 3840, "h": 2160, "scale": 1.5, "main": true, "x": 0, "y": 0},
			{"id": 2, "w": 1920, "h": 1080, "scale": 1.25, "main": false, "x": 3840, "y": 0},
		},
	}))
	if r.displayW != 3840 || r.displayH != 2160 {
		t.Fatalf("expected physical 3840x2160 (not scaled by 1.5), got %dx%d", r.displayW, r.displayH)
	}
	f, ok := r.out.pop()
	if !ok || f.Type != TypeDisplays {
		t.Fatalf("expected TypeDisplays forwarded to controller, got ok=%v type=%d", ok, f.Type)
	}
}

// T13: System action lock failure emits lock_failed TypeError while keeping session alive.
func TestSystemActionLockFailureReportsError(t *testing.T) {
	r := run{m: NewManager(Deps{Locker: &failingLocker{}}), out: newOutQueue(8)}
	if why := r.handleSystemAction([]byte(`{"action":"lock"}`)); why != "" {
		t.Fatalf("lock action should not terminate session, got %q", why)
	}
	f, ok := r.out.pop()
	if !ok || f.Type != TypeError {
		t.Fatalf("expected TypeError, got ok=%v type=%d", ok, f.Type)
	}
	var ev map[string]string
	if err := json.Unmarshal(f.Payload, &ev); err != nil || ev["code"] != "lock_failed" {
		t.Fatalf("expected lock_failed error, got %s", f.Payload)
	}
}

// Regression: starting on a tiny VM/Winlogon console display (e.g. 638x370) with virtual=true
// must not lock negotiatedChoiceW/H or CapFPS to 638x370@30 when the display resizes to 2560x1440 / 2880x1800.
func TestSmallInitialDisplayDoesNotCapVirtualResize(t *testing.T) {
	a := newFakeAgentLink()
	r := run{
		m:             NewManager(Deps{}),
		link:          a,
		out:           newOutQueue(16),
		videoProto:    video.ProtocolV2,
		agentEncoders: sampleDualEncoders(),
		displayW:      638,
		displayH:      370,
		virtualOK:     true,
	}
	caps := testControllerCaps(video.PrefAuto)
	for i := range caps.Decoders {
		caps.Decoders[i].Modes = append(caps.Decoders[i].Modes, video.Mode{Width: 3840, Height: 2160, FPS: 60})
	}
	capsBytes, _ := json.Marshal(caps)
	if why := r.handleVideoCapabilities(capsBytes); why != "" {
		t.Fatalf("handleVideoCapabilities: %s", why)
	}
	if r.negotiatedChoiceW < 3840 || r.negotiatedChoiceH < 2160 || r.negotiatedCapFPS < 60 {
		t.Fatalf("tiny initial display capped virtual ceiling: %dx%d@%d",
			r.negotiatedChoiceW, r.negotiatedChoiceH, r.negotiatedCapFPS)
	}
}

func TestUnlockGateRejectsDefaultAndForwardsWithSASOnWinlogon(t *testing.T) {
	a := newFakeAgentLink()
	sasCalls := 0
	r := run{
		m: NewManager(Deps{
			SendSAS: func() error { sasCalls++; return nil },
		}),
		link:        a,
		out:         newOutQueue(8),
		userDesktop: "default",
	}

	// On default desktop, TypeUnlock must be rejected with not-locked and never reach the agent or trigger SAS.
	pwDefault := []byte("top-secret")
	if why := r.fromController(Frame{Type: TypeUnlock, Payload: pwDefault}); why != "" {
		t.Fatalf("unexpected disconnect on default desktop unlock: %s", why)
	}
	if sasCalls != 0 {
		t.Fatalf("expected 0 SAS calls on default desktop, got %d", sasCalls)
	}
	select {
	case f := <-a.out:
		t.Fatalf("unlock must not be forwarded on default desktop, got type=%d", f.Type)
	default:
	}
	resFrame, ok := r.out.pop()
	if !ok || resFrame.Type != TypeUnlockResult {
		t.Fatalf("expected TypeUnlockResult, got ok=%v type=%d", ok, resFrame.Type)
	}
	var res map[string]any
	if err := json.Unmarshal(resFrame.Payload, &res); err != nil || res["ok"] != false || res["reason"] != "not-locked" {
		t.Fatalf("expected not-locked result, got %s", resFrame.Payload)
	}

	// On winlogon desktop, TypeUnlock triggers SendSAS and forwards the password to the agent.
	r.userDesktop = "winlogon"
	pwWinlogon := []byte("P@ssw0rd!")
	if why := r.fromController(Frame{Type: TypeUnlock, Payload: pwWinlogon}); why != "" {
		t.Fatalf("unexpected disconnect on winlogon unlock: %s", why)
	}
	if sasCalls != 1 {
		t.Fatalf("expected 1 SAS call on winlogon desktop, got %d", sasCalls)
	}
	select {
	case f := <-a.out:
		if f.Type != TypeUnlock || string(f.Payload) != "P@ssw0rd!" {
			t.Fatalf("expected forwarded TypeUnlock with password, got type=%d len=%d", f.Type, len(f.Payload))
		}
	default:
		t.Fatalf("expected TypeUnlock forwarded to agent")
	}
	// Original controller payload slice should be zeroed after fromController returns.
	for i, b := range pwWinlogon {
		if b != 0 {
			t.Fatalf("pwWinlogon[%d] was not zeroed: %d", i, b)
		}
	}

	// Agent TypeUnlockResult is forwarded back to controller.
	r.fromAgent(JSONFrame(TypeUnlockResult, map[string]any{"ok": true}))
	fwd, ok := r.out.pop()
	if !ok || fwd.Type != TypeUnlockResult {
		t.Fatalf("expected forwarded TypeUnlockResult, got ok=%v type=%d", ok, fwd.Type)
	}
}

type handoffTestLocker struct {
	changed bool
	bound   int
}

func (l *handoffTestLocker) LockNow(context.Context) error { return nil }
func (l *handoffTestLocker) consoleSessionChanged() bool   { return l.changed }
func (l *handoffTestLocker) bindConsole() (Locker, error) {
	l.bound++
	return &handoffTestLocker{changed: false, bound: l.bound}, nil
}

func TestPrivacyAgentLostRestartsOnlyOnConsoleSessionHandoff(t *testing.T) {
	// Case 1: Real crash during privacy (console did not change) must NOT restart.
	crashLocker := &handoffTestLocker{changed: false}
	rCrash := run{
		m:             NewManager(Deps{Locker: crashLocker}),
		privacy:       true,
		privacyLocker: crashLocker,
		out:           newOutQueue(8),
	}
	if reason := rCrash.agentLost(t.Context()); reason != "host agent crashed during privacy session" {
		t.Fatalf("expected privacy crash termination, got %q", reason)
	}

	// Case 2: Console session handoff during privacy (e.g. Winlogon session destroyed on login)
	// must rebind the privacy locker and seamlessly restart the agent in the new console session.
	handoffLocker := &handoffTestLocker{changed: true}
	oldAgent := newFakeAgentLink()
	newAgent := newFakeAgentLink()
	newAgent.in <- JSONFrame(TypeCaptureHello, map[string]any{
		"os":             "windows",
		"video_protocol": []int{1, 2},
		"privacy":        "idd_off",
		"video_encoders": sampleDualEncoders(),
	})
	newAgent.in <- JSONFrame(TypeDisplays, map[string]any{
		"virtual":           true,
		"active_display_id": 1,
		"displays":          []map[string]any{{"id": 1, "w": 1920, "h": 1080, "scale": 1, "main": true}},
	})
	starter := &fakeStarter{
		onStart: func(ctx context.Context, opts AgentStartOptions) (AgentLink, error) {
			if !opts.Privacy {
				t.Fatalf("expected Privacy=true on handoff restart")
			}
			return newAgent, nil
		},
	}
	rHandoff := run{
		m:              NewManager(Deps{Locker: handoffLocker, Agent: starter}),
		link:           oldAgent,
		privacy:        true,
		privacyLocker:  handoffLocker,
		out:            newOutQueue(16),
		ctlVideoProtos: []int{1, 2},
	}
	if reason := rHandoff.agentLost(t.Context()); reason != "" {
		t.Fatalf("expected seamless console handoff restart, got %q", reason)
	}
	if handoffLocker.bound != 1 {
		t.Fatalf("expected privacy locker rebind on handoff, got %d", handoffLocker.bound)
	}
	if rHandoff.link != newAgent {
		t.Fatalf("expected run.link updated to new agent")
	}
	if rHandoff.handoffs != 1 {
		t.Fatalf("expected handoffs=1, got %d", rHandoff.handoffs)
	}
	if rHandoff.lastCtl.IsZero() {
		t.Fatalf("expected lastCtl refreshed after handoff restart to avoid false silence timeout")
	}
}

// Neither side does 4K@60: a stream at 2560 or less must run at 60 fps, and asking
// for more falls back to 4K@30.
func TestPrefers60FPSUntilAStreamAbove2560IsRequested(t *testing.T) {
	mode := func(w, h, fps int) video.Mode { return video.Mode{Width: w, Height: h, FPS: fps} }
	encoders := sampleDualEncoders()
	for i := range encoders {
		encoders[i].Modes = []video.Mode{mode(1920, 1080, 60), mode(2560, 1440, 60), mode(3840, 2160, 30)}
	}
	caps := testControllerCaps(video.PrefAuto)
	for i := range caps.Decoders {
		caps.Decoders[i].Modes = []video.Mode{mode(3840, 2160, 30), mode(2560, 1440, 60), mode(1920, 1080, 60)}
	}
	capsBytes, _ := json.Marshal(caps)
	a := newFakeAgentLink()
	r := run{
		m: NewManager(Deps{}), link: a, out: newOutQueue(16), videoProto: video.ProtocolV2,
		agentEncoders: encoders, displayW: 3840, displayH: 2160, virtualOK: true,
	}
	if why := r.fromController(Frame{Type: TypeVideoCapabilities, Payload: capsBytes}); why != "" {
		t.Fatal(why)
	}
	for len(a.out) > 0 {
		<-a.out
	}
	if r.negotiatedCapFPS != 60 || r.videoSelect.FPS != 60 || r.videoSelect.MaxEdge != 2560 {
		t.Fatalf("want 2560@60, got cap %d fps %d edge %d", r.negotiatedCapFPS, r.videoSelect.FPS, r.videoSelect.MaxEdge)
	}

	for _, step := range []struct{ edge, capFPS int }{{3840, 30}, {1920, 60}} {
		if why := r.fromController(JSONFrame(TypeConfig, map[string]int{"fps": 60, "max_edge": step.edge})); why != "" {
			t.Fatal(why)
		}
		f := <-a.out
		if f.Type != TypeVideoSelect || r.negotiatedCapFPS != step.capFPS || r.videoSelect.MaxEdge != step.edge {
			t.Fatalf("edge %d: frame %d cap %d edge %d", step.edge, f.Type, r.negotiatedCapFPS, r.videoSelect.MaxEdge)
		}
	}
}

// 4K at 120 fps is part of the range: it is used when both ends offer it, and a
// controller that cannot decode it gets the fastest mode they share.
func TestSelects4K120WhenBothEndsOfferIt(t *testing.T) {
	mode := func(w, h, fps int) video.Mode { return video.Mode{Width: w, Height: h, FPS: fps} }
	for _, c := range []struct {
		decoder []video.Mode
		edge    int
		capFPS  int
	}{
		{[]video.Mode{mode(3840, 2160, 120)}, 3840, 120},
		{[]video.Mode{mode(3840, 2160, 60), mode(2560, 1440, 120)}, 2560, 120},
		{[]video.Mode{mode(3840, 2160, 60), mode(2560, 1440, 120)}, 3840, 60},
	} {
		encoders := sampleDualEncoders()
		for i := range encoders {
			encoders[i].Modes = []video.Mode{mode(3840, 2160, 120)}
		}
		caps := testControllerCaps(video.PrefAuto)
		for i := range caps.Decoders {
			caps.Decoders[i].Modes = c.decoder
		}
		capsBytes, _ := json.Marshal(caps)
		a := newFakeAgentLink()
		r := run{
			m: NewManager(Deps{}), link: a, out: newOutQueue(16), videoProto: video.ProtocolV2,
			agentEncoders: encoders, displayW: 3840, displayH: 2160, virtualOK: true,
		}
		if why := r.fromController(JSONFrame(TypeConfig, map[string]int{"fps": 120, "max_edge": c.edge})); why != "" {
			t.Fatal(why)
		}
		for len(a.out) > 0 {
			<-a.out
		}
		if why := r.handleVideoCapabilities(capsBytes); why != "" {
			t.Fatal(why)
		}
		if r.negotiatedCapFPS != c.capFPS || r.videoSelect.FPS != c.capFPS || r.videoSelect.MaxEdge != c.edge {
			t.Fatalf("edge %d: want %d fps, got cap %d fps %d edge %d",
				c.edge, c.capFPS, r.negotiatedCapFPS, r.videoSelect.FPS, r.videoSelect.MaxEdge)
		}
	}
}
