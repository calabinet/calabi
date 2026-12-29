package session

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/remote/video"
)

func TestCongestionBitrateUpdatePreservesNegotiatedLimits(t *testing.T) {
	a := newFakeAgentLink()
	r := run{m: NewManager(Deps{}), link: a, videoProto: video.ProtocolV2, negotiatedMaxEdge: 1920, videoSelect: &video.Select{FPS: 30}}
	if why := r.fromController(JSONFrame(TypeConfig, map[string]int{"fps": 120, "max_edge": 3840, "bitrate": 6000000})); why != "" {
		t.Fatal(why)
	}
	var cfg map[string]int
	if err := json.Unmarshal((<-a.out).Payload, &cfg); err != nil || cfg["fps"] != 30 || cfg["max_edge"] != 1920 {
		t.Fatalf("unbounded config: %v", cfg)
	}
	now := time.Now()
	r.onCongestion(now)
	r.maybeAdaptBitrate(now.Add(time.Minute))
	for _, want := range []int{3000000, 3750000} {
		select {
		case f := <-a.out:
			var patch map[string]int
			if json.Unmarshal(f.Payload, &patch) != nil || len(patch) != 1 || patch["bitrate"] != want {
				t.Fatalf("bad adaptive patch %s", f.Payload)
			}
		default:
			t.Fatal("missing bitrate patch")
		}
	}
}

func TestPendingSelectionRejectsStaleConfigAndDeltas(t *testing.T) {
	r := run{m: NewManager(Deps{}), out: newOutQueue(16), videoProto: video.ProtocolV2, negotiatedChoiceW: 1920, negotiatedChoiceH: 1080, negotiatedMaxEdge: 1920,
		videoSelect: &video.Select{MinGeneration: 3, Codec: video.CodecHEVC, Profile: video.ProfileMain, FPS: 30}, lastForwardedGen: 1}
	cfg := video.Config{Generation: 3, Codec: video.CodecHEVC, CodecID: video.CodecIDHEVC, Profile: video.ProfileMain, Width: 1920, Height: 1080, FPS: 30, Bitrate: 6000000, BitDepth: 8, Chroma: video.Chroma420, LowLatency: true}
	for _, change := range []func(*video.Config){
		func(c *video.Config) { c.Generation = 2 }, func(c *video.Config) { c.Generation = 4 },
		func(c *video.Config) { c.FPS = 60 }, func(c *video.Config) { c.Height = 1200 },
		func(c *video.Config) { c.Codec = video.CodecH264; c.CodecID = video.CodecIDH264 },
	} {
		bad := cfg
		change(&bad)
		r.fromAgent(JSONFrame(TypeVideoConfig, bad))
		if r.lastForwardedGen != 1 || len(r.out.frames) != 0 {
			t.Fatalf("accepted invalid configuration %+v", bad)
		}
	}
	r.fromAgent(JSONFrame(TypeVideoConfig, cfg))
	if !r.needKey || r.lastForwardedGen != 3 {
		t.Fatal("generation not waiting for a clean point")
	}
	for _, flag := range []uint8{0, video.FlagKeyframe} {
		data, err := video.EncodeV2Frame(video.V2Header{DisplayID: 1, Sequence: 2, PTSUs: 1, CodecID: video.CodecIDHEVC, Generation: 3, Flags: flag}, []byte{1})
		if err != nil {
			t.Fatal(err)
		}
		r.fromAgent(Frame{Type: TypeVideoV2, Payload: data})
		if flag == 0 && len(r.out.frames) != 1 {
			t.Fatal("delta preceded keyframe")
		}
	}
	if r.needKey || len(r.out.frames) != 2 {
		t.Fatal("keyframe missing")
	}
}

func TestPrivacyAdmissionAndStartupCrash(t *testing.T) {
	for _, state := range []string{"failed", "unknown", "none", "initializing", "crash"} {
		t.Run(state, func(t *testing.T) {
			a := newFakeAgentLink()
			locker := &fakeLocker{}
			r := run{m: NewManager(Deps{Locker: locker, StartTimeout: time.Second}), link: a, privacy: true}
			if state == "crash" {
				a.Close()
			} else {
				a.in <- JSONFrame(TypeCaptureHello, map[string]any{"privacy": state, "video_protocol": []int{1}})
				a.in <- JSONFrame(TypeDisplays, map[string]any{"displays": []any{}})
				if state == "initializing" {
					a.in <- JSONFrame(TypeStats, map[string]string{"privacy": "overlay"})
				}
			}
			reason := r.prepareAgent(context.Background())
			if (reason == "") != (state == "initializing") {
				t.Fatalf("unexpected admission %q", reason)
			}
			if r.teardownAgent() != lockConfirmed || locker.calls.Load() != 1 || !a.closed.Load() {
				t.Fatal("startup failure bypassed lock")
			}
		})
	}
}

func TestUnconfirmedPrivacyLockRetainsShieldUntilLocalTakeover(t *testing.T) {
	a := newFakeAgentLink()
	r := run{m: NewManager(Deps{Locker: &failingLocker{}}), link: a, privacy: true}
	if r.teardownAgent() != lockFailed || a.closed.Load() {
		t.Fatal("released unconfirmed privacy shield")
	}
	if f := <-a.out; f.Type != TypePrivacyControl {
		t.Fatal("agent was not stopped before locking")
	}
	if len(a.out) != 0 {
		t.Fatal("sent premature bye")
	}
	a.in <- JSONFrame(TypeError, map[string]string{"code": "local_emergency_exit"})
	r.recoverPrivacy()
	if !a.closed.Load() {
		t.Fatal("local takeover did not release the agent")
	}
}

type loggedOutLocker struct{}

func (loggedOutLocker) LockNow(context.Context) error { return errNoActiveUser }

func TestLoggedOutConsoleReleasesWithoutClaimingLock(t *testing.T) {
	a := newFakeAgentLink()
	conn, peer := net.Pipe()
	defer peer.Close()
	r := run{m: NewManager(Deps{Locker: loggedOutLocker{}}), conn: conn, link: a, privacy: true, out: newOutQueue(8)}
	reason := r.finish("host agent crashed during privacy session")
	if strings.Contains(reason, "locked") || strings.Contains(reason, "UNCONFIRMED") || !a.closed.Load() {
		t.Fatal(reason)
	}
	f, ok := r.out.pop()
	var end map[string]any
	if !ok || f.Type != TypeEnd || json.Unmarshal(f.Payload, &end) != nil || end["lock_state"] != "no_active_user" || end["lock_confirmed"] != nil {
		t.Fatalf("incorrect audit %d %s", f.Type, f.Payload)
	}
}

type recoveryAgent struct {
	*fakeAgentLink
	detached chan struct{}
}

func (a *recoveryAgent) detachPrivacy() bool { close(a.detached); return true }

func TestPrivacyStopHandoffAfterUnconfirmedLock(t *testing.T) {
	for _, stopFirst := range []bool{false, true} {
		name := "disconnected"
		if stopFirst {
			name = "stopping"
		}
		t.Run(name, func(t *testing.T) {
			a := &recoveryAgent{newFakeAgentLink(), make(chan struct{})}
			a.in <- JSONFrame(TypeCaptureHello, map[string]any{"privacy": "overlay", "local_privacy_recovery": true, "video_protocol": []int{1}})
			a.in <- JSONFrame(TypeDisplays, map[string]any{"displays": []any{}})
			starter := &fakeStarter{onStart: func(context.Context, AgentStartOptions) (AgentLink, error) { return a, nil }}
			m, addr := startTestManager(t, Deps{Agent: starter, Locker: &failingLocker{}})
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{"name": "handoff", "version": ProtocolVersion, "privacy": true}).Encode())
			if f := readFrameTimeout(t, conn, controllerReadLimit); f.Type != TypeReady {
				t.Fatalf("not ready: %d %s", f.Type, f.Payload)
			}
			if !stopFirst {
				_, _ = conn.Write(Frame{Type: TypeBye}.Encode())
				for readFrameTimeout(t, conn, controllerReadLimit).Type != TypeEnd {
				}
			}
			stopped := make(chan struct{})
			go func() { m.Stop(); close(stopped) }()
			select {
			case <-stopped:
			case <-time.After(2 * time.Second):
				t.Fatal("Stop stalled in recovery")
			}
			select {
			case <-a.detached:
			default:
				t.Fatal("missing local handoff")
			}
			m.mu.Lock()
			active := m.cur != nil
			m.mu.Unlock()
			if active || a.closed.Load() {
				t.Fatal("session retained or shield killed")
			}
			for len(a.out) > 0 {
				if (<-a.out).Type == TypeBye {
					t.Fatal("premature shield release")
				}
			}
		})
	}
}

func TestEncoderResourceExhaustionIsTerminalAndGenerationBound(t *testing.T) {
	r := run{m: NewManager(Deps{}), videoProto: video.ProtocolV2, videoSelect: &video.Select{MinGeneration: 3, Codec: video.CodecHEVC}, out: newOutQueue(8)}
	event := func(g int) Frame {
		return JSONFrame(TypeError, map[string]any{"code": "encoder_resource_exhausted", "codec": "hevc", "generation": g})
	}
	if r.fromAgent(event(2)) != "" || len(r.out.frames) != 0 {
		t.Fatal("stale exhaustion interrupted selection")
	}
	if r.fromAgent(event(3)) == "" || len(r.out.frames) != 1 || r.out.frames[0].Type != TypeError {
		t.Fatal("worker limit treated as a codec fallback")
	}
}

func TestDetachClosesIPCWithoutKillingHost(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	killed, released := false, false
	l := NewStreamAgentLink(a, func() { killed = true })
	l.onDetach = func() { released = true }
	if !l.detachPrivacy() {
		t.Fatal("detach failed")
	}
	_ = l.Close()
	if killed || !released {
		t.Fatal("incorrect process lifetime")
	}
	select {
	case _, ok := <-l.Frames():
		if ok {
			t.Fatal("unexpected frame")
		}
	case <-time.After(time.Second):
		t.Fatal("reader leaked")
	}
}

func TestDisableRetainsGuardAndStopHandsItOff(t *testing.T) {
	a := &recoveryAgent{newFakeAgentLink(), make(chan struct{})}
	m := NewManager(Deps{Locker: &failingLocker{}})
	stopping := make(chan struct{})
	close(stopping)
	r := &run{m: m, link: a, privacy: true, localRecovery: true, stopping: stopping}
	r.recoverPrivacy()
	m.mu.Lock()
	guarding := m.guarding
	m.mu.Unlock()
	if !guarding || r.link != nil || a.closed.Load() {
		t.Fatal("temporary disable did not isolate the unresolved shield")
	}
	m.Stop()
	select {
	case <-a.detached:
	case <-time.After(time.Second):
		t.Fatal("shutdown missed the detached guard")
	}
	if a.closed.Load() {
		t.Fatal("killed guarded agent")
	}
}

func TestCaptureProcessAllowsDisplayRecovery(t *testing.T) {
	for _, tc := range []struct {
		name            string
		privacy, exited bool
		want            string
	}{
		{"normal", false, true, "wait release"},
		{"hung", false, false, "wait kill"},
		{"locked", true, true, "wait release"},
		{"guard still waiting", true, false, "wait release"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var trace string
			finishCaptureProcess(tc.privacy, func() bool { trace += "wait"; return tc.exited },
				func() { trace += " release" }, func() { trace += " kill" })
			if trace != tc.want {
				t.Fatalf("got %q, want %q", trace, tc.want)
			}
		})
	}
}

func TestReturningFromBackgroundRestoresBitrate(t *testing.T) {
	now := time.Now()
	r := &run{wantBitrate: 8_400_000, curBitrate: 8_400_000}
	r.setWantedBitrate(200_000, now) // the phone goes to the background
	r.lastCongestion = now           // and is slow to read while it sleeps
	r.setWantedBitrate(8_400_000, now.Add(time.Second))
	if r.curBitrate != 8_400_000 {
		t.Fatalf("bitrate after coming back = %d, want 8400000 at once", r.curBitrate)
	}
	// A rate brought down by congestion still climbs in steps.
	r.curBitrate = 2_000_000
	r.setWantedBitrate(8_000_000, now.Add(2*time.Second))
	if r.curBitrate != 2_000_000 {
		t.Fatalf("bitrate on a congested link = %d, want it kept at 2000000", r.curBitrate)
	}
}

// lateLocker cannot lock at first, as while the computer is waking up.
type lateLocker struct {
	fakeLocker
	failures int32
}

func (l *lateLocker) LockNow(ctx context.Context) error {
	_ = l.fakeLocker.LockNow(ctx)
	if l.calls.Load() <= l.failures {
		return context.DeadlineExceeded
	}
	return nil
}

func TestUnconfirmedLockIsTriedAgain(t *testing.T) {
	a := newFakeAgentLink()
	locker := &lateLocker{failures: 3}
	r := run{m: NewManager(Deps{Locker: locker}), link: a, privacy: true}
	if r.teardownAgent() != lockFailed || a.closed.Load() {
		t.Fatal("the first tries were to fail")
	}
	done := make(chan struct{})
	go func() { r.recoverPrivacy(); close(done) }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("the screen stays black for good")
	}
	if !a.closed.Load() || locker.calls.Load() != 4 {
		t.Fatalf("closed=%v after %d tries", a.closed.Load(), locker.calls.Load())
	}
}
