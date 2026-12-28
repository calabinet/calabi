package session

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net"
	"sync"
	"testing"
	"time"
)

type fakeUserHelperStarter struct {
	mu      sync.Mutex
	starts  int
	links   []*fakeAgentLink
	started chan *fakeAgentLink
}

func newFakeUserHelperStarter() *fakeUserHelperStarter {
	return &fakeUserHelperStarter{started: make(chan *fakeAgentLink, 8)}
}

func (f *fakeUserHelperStarter) StartUserHelper(_ context.Context, _ UserHelperOptions) (AgentLink, error) {
	link := newFakeAgentLink()
	f.mu.Lock()
	f.starts++
	f.links = append(f.links, link)
	f.mu.Unlock()
	f.started <- link
	return link, nil
}

func sampleTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.SetRGBA(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	img.SetRGBA(1, 0, color.RGBA{R: 0, G: 255, B: 0, A: 255})
	img.SetRGBA(0, 1, color.RGBA{R: 0, G: 0, B: 255, A: 255})
	img.SetRGBA(1, 1, color.RGBA{R: 255, G: 255, B: 0, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

// TestUserHelperDesktopIsolationAndNeverTouchesSystemAgent verifies & #3:
// clipboard and file frames route strictly to the ordinary-user helper (never the SYSTEM capture
// agent), pause and tear down immediately on Winlogon/UAC, and recover on Default desktop.
func TestUserHelperDesktopIsolationAndNeverTouchesSystemAgent(t *testing.T) {
	sysAgent := newFakeAgentLink()
	helperStarter := newFakeUserHelperStarter()

	_, addr := startTestManager(t, Deps{
		Agent: &fakeStarter{onStart: func(_ context.Context, _ AgentStartOptions) (AgentLink, error) {
			go func() {
				sysAgent.in <- JSONFrame(TypeCaptureHello, map[string]any{
					"os":             "windows",
					"video_protocol": []int{1, 2},
					"video_encoders": sampleDualEncoders(),
					"privacy":        "none",
					"audio":          true,
				})
				sysAgent.in <- JSONFrame(TypeDisplays, map[string]any{
					"active_display_id": 1,
					"displays":          []map[string]any{{"id": 1, "w": 1920, "h": 1080, "scale": 1.0, "main": true}},
					"virtual":           false,
				})
			}()
			return sysAgent, nil
		}},
		UserHelper:     helperStarter,
		HeartbeatEvery: 50 * time.Millisecond,
	})

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	privacyOff := false
	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{
		"version":        ProtocolVersion,
		"name":           "p3-isolation",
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
	if ready["clipboard"] != true || ready["clipboard_image"] != true || ready["files"] != true {
		t.Fatalf("expected clipboard/clipboard_image/files=true, got %v", ready)
	}

	sysAgent.in <- JSONFrame(TypeStats, map[string]string{"desktop": "default"})
	// Wait for first ordinary-user helper to attach and receive TypeFilesOn.
	var helper1 *fakeAgentLink
	select {
	case helper1 = <-helperStarter.started:
	case <-time.After(2 * time.Second):
		t.Fatal("user helper did not start on default desktop")
	}
	select {
	case f := <-helper1.out:
		if f.Type != TypeFilesOn {
			t.Fatalf("expected TypeFilesOn to user helper, got %d", f.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("user helper did not receive TypeFilesOn")
	}

	helper1.in <- Frame{Type: TypeUserState}
	waitUserReady(t, conn)
	// Drain initial frames sent to SYSTEM agent so we can prove zero clipboard/file frames ever reach it.
	drainSystem := func() []Frame {
		var out []Frame
		for {
			select {
			case f := <-sysAgent.out:
				out = append(out, f)
			default:
				return out
			}
		}
	}
	drainSystem()

	// Controller sends text clipboard, PNG clipboard, and FileOffer -> ALL must go ONLY to helper1.
	pngBytes := sampleTestPNG(t)
	_, _ = conn.Write(Frame{Type: TypeClipboard, Payload: []byte("hello from controller")}.Encode())
	_, _ = conn.Write(Frame{Type: TypeClipboardImage, Payload: pngBytes}.Encode())
	_, _ = conn.Write(JSONFrame(TypeFileOffer, map[string]any{
		"offer": "abc123",
		"files": []map[string]any{{"name": "doc.txt", "size": 12}},
	}).Encode())

	wantTypes := []byte{TypeClipboard, TypeClipboardImage, TypeFileOffer}
	for _, wt := range wantTypes {
		select {
		case got := <-helper1.out:
			if got.Type != wt {
				t.Fatalf("expected helper frame %d, got %d", wt, got.Type)
			}
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for helper frame %d", wt)
		}
	}
	for _, sf := range drainSystem() {
		if sf.Type == TypeClipboard || sf.Type == TypeClipboardImage || sf.Type == TypeFileOffer {
			t.Fatalf("SECURITY VIOLATION: frame type %d leaked to SYSTEM capture agent!", sf.Type)
		}
	}

	// User helper sends host clipboard text -> forwarded to controller.
	helper1.in <- Frame{Type: TypeHostClipboard, Payload: []byte("from windows user")}
	gotClip := false
	for !gotClip {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		if f.Type == TypeHostClipboard {
			if string(f.Payload) != "from windows user" {
				t.Fatalf("unexpected host clipboard: %q", string(f.Payload))
			}
			gotClip = true
		}
	}

	// Transition to Winlogon (lock screen / UAC): helper1 MUST be closed immediately!
	sysAgent.in <- JSONFrame(TypeStats, map[string]any{"desktop": "winlogon", "privacy": "none"})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if helper1.closed.Load() {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !helper1.closed.Load() {
		t.Fatal("user helper was NOT terminated on Winlogon desktop switch")
	}

	// Transition back to Default desktop: a fresh helper2 MUST automatically spawn!
	sysAgent.in <- JSONFrame(TypeStats, map[string]any{"desktop": "default", "privacy": "none"})
	select {
	case helper2 := <-helperStarter.started:
		if helper2 == helper1 {
			t.Fatal("expected a fresh user helper after returning to default desktop")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("user helper did not re-attach after returning to default desktop")
	}

	_, _ = conn.Write(Frame{Type: TypeBye}.Encode())
}

func waitUserReady(t *testing.T, conn net.Conn) {
	t.Helper()
	for i := 0; i < 100; i++ {
		f := readFrameTimeout(t, conn, controllerReadLimit)
		var status struct {
			Ready bool `json:"user_ready"`
		}
		if f.Type == TypeUserState && json.Unmarshal(f.Payload, &status) == nil && status.Ready {
			return
		}
	}
	t.Fatal("no user helper ready event")
}

func TestUserStateFailClosed(t *testing.T) {
	r := run{m: NewManager(Deps{UserHelper: newFakeUserHelperStarter()}), out: newOutQueue(16), files: true, userLink: newFakeAgentLink()}
	clip := Frame{Type: TypeHostClipboard, Payload: []byte("synthetic")}
	r.fromUserHelper(Frame{Type: TypeUserState})
	if r.userReady || r.desktopAllowsUserHelper() {
		t.Fatal("unknown desktop allowed")
	}
	r.userDesktop = "default"
	r.fromUserHelper(clip)
	for _, typ := range []byte{TypeHostClipboard, TypeHostClipboardImage, TypeFileRead, TypeHostFileOffer, TypeHostFileData, TypeFileState} {
		r.fromAgent(Frame{Type: typ, Payload: []byte("test")})
	}
	if len(r.out.frames) != 0 {
		t.Fatal("accepted data before readiness or from capture agent")
	}
	r.fromUserHelper(Frame{Type: TypeUserState})
	r.fromUserHelper(clip)
	if len(r.out.frames) != 2 {
		t.Fatal("ready helper did not publish")
	}
	r.takeDesktop(JSONFrame(TypeUserState, map[string]string{"desktop": "winlogon"}))
	r.fromAgent(JSONFrame(TypeStats, map[string]string{"desktop": "default"}))
	if r.desktopAllowsUserHelper() {
		t.Fatal("stale stats reopened desktop")
	}
}

type lockedTestLink struct{ AgentLink }

func (lockedTestLink) consoleUnlocked() bool { return false }

func TestChangedConsoleInvalidatesLiveHelper(t *testing.T) {
	helper := newFakeAgentLink()
	r := run{m: NewManager(Deps{UserHelper: newFakeUserHelperStarter()}), out: newOutQueue(16), userDesktop: "default", userReady: true, userLink: lockedTestLink{helper}}
	r.fromController(Frame{Type: TypeClipboard, Payload: []byte("private")})
	if !helper.closed.Load() || r.userReady || r.userLink != nil {
		t.Fatal("helper retained after console switch")
	}
	for len(helper.out) > 0 {
		if f := <-helper.out; f.Type != TypeBye {
			t.Fatalf("unexpected frame %d", f.Type)
		}
	}
}

func TestHelperWatcherTimeoutAndExplicitLock(t *testing.T) {
	helper := newFakeAgentLink()
	r := run{m: NewManager(Deps{UserHelper: newFakeUserHelperStarter()}), out: newOutQueue(16), userDesktop: "default", userLink: helper, userHelperReady: make(chan userHelperResult), userReadyDeadline: time.Now().Add(-time.Second)}
	r.syncUserHelper(context.Background())
	if !helper.closed.Load() || r.userLink != nil || r.userHelperRetryAt.IsZero() {
		t.Fatal("unresponsive watcher was not retired")
	}
	r.fromAgent(JSONFrame(TypeStats, map[string]any{"desktop": "default", "locked": true}))
	if r.desktopAllowsUserHelper() {
		t.Fatal("desktop name overrode explicit lock")
	}
}
