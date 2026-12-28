package session

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/macremote"
)

// fakeShare stands in for the system's Screen Sharing: it greets like a remote framebuffer
// server and echoes what it receives, upper-cased, so the test can see both directions.
type fakeShare struct {
	ln   net.Listener
	got  chan string
	down atomic.Bool
}

func newFakeShare(t *testing.T) *fakeShare {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeShare{ln: ln, got: make(chan string, 8)}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = c.Write([]byte("RFB 003.889\n"))
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					f.got <- sc.Text()
					_, _ = c.Write([]byte("ACK:" + sc.Text() + "\n"))
				}
			}()
		}
	}()
	return f
}

func (f *fakeShare) dial() (net.Conn, error) {
	if f.down.Load() {
		return nil, errors.New("connection refused")
	}
	return net.Dial("tcp", f.ln.Addr().String())
}

type fakeWatcher struct{ ch chan LoginEvent }

func (w *fakeWatcher) Watch(ctx context.Context) <-chan LoginEvent { return w.ch }

type loginEnv struct {
	*env
	share *fakeShare
	watch *fakeWatcher
	uid   *atomic.Int64
}

func newLoginEnv(t *testing.T) *loginEnv {
	e := newEnv(t)
	le := &loginEnv{env: e, share: newFakeShare(t), watch: &fakeWatcher{ch: make(chan LoginEvent, 4)}, uid: &atomic.Int64{}}
	le.uid.Store(501)
	e.m.d.ConsoleUID = func() (int, error) {
		if le.uid.Load() == 0 {
			return 0, macremote.ErrNoConsoleUser
		}
		return int(le.uid.Load()), nil
	}
	e.m.d.DialScreenSharing = le.share.dial
	e.m.d.LoginWatcher = le.watch
	e.m.d.ConfirmLogin = func(context.Context) (bool, error) { return true, nil }
	e.m.d.SuppressEvery = 10 * time.Millisecond
	e.m.d.SuppressFor = 300 * time.Millisecond
	e.run()
	e.enable() // switched on by uid 501 with somebody at the console
	return le
}

// dialLogin connects while nobody is logged in and returns the connection after the ready
// frame, or the rejection.
func (le *loginEnv) dialLogin() (net.Conn, map[string]any, byte) {
	le.t.Helper()
	conn, err := net.Dial("tcp", le.m.ListenAddr())
	if err != nil {
		le.t.Fatal(err)
	}
	le.t.Cleanup(func() { conn.Close() })
	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{"version": ProtocolVersion, "name": "laptop"}).Encode())
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	f, err := ReadFrame(conn, func(byte) int { return 1 << 20 })
	if err != nil {
		le.t.Fatalf("no answer: %v", err)
	}
	var v map[string]any
	_ = json.Unmarshal(f.Payload, &v)
	return conn, v, f.Type
}

func TestNobodyLoggedInIsRefusedUnlessTheOptionIsOn(t *testing.T) {
	le := newLoginEnv(t)
	if err := le.m.DisableLogin(); err != nil {
		t.Fatal(err)
	}
	le.uid.Store(0)
	_, v, typ := le.dialLogin()
	if typ != TypeReject || v["code"] != CodeLoginWindowOff {
		t.Fatalf("expected a refusal with %q, got type %d %v", CodeLoginWindowOff, typ, v)
	}
	if le.rec.count("guard-start") != 0 {
		t.Fatalf("something was started with nobody logged in: %v", le.rec.all())
	}
}

func TestLoginOptionNeedsRemoteControlOn(t *testing.T) {
	e := newEnv(t)
	e.m.d.ConfirmLogin = func(context.Context) (bool, error) { return true, nil }
	e.m.d.DialScreenSharing = func() (net.Conn, error) { return nil, errors.New("x") }
	e.m.d.LoginWatcher = &fakeWatcher{ch: make(chan LoginEvent)}
	if err := e.m.EnableLogin(context.Background()); err == nil {
		t.Fatal("the login window option was switched on while remote control is off")
	}
}

func TestLoginOptionNeedsTheConfirmation(t *testing.T) {
	le := newLoginEnv(t)
	if err := le.m.DisableLogin(); err != nil {
		t.Fatal(err)
	}
	le.m.d.ConfirmLogin = func(context.Context) (bool, error) { return false, nil }
	if err := le.m.EnableLogin(context.Background()); err == nil {
		t.Fatal("switched on without the person at the Mac agreeing")
	}
	if le.store.Load().LoginWindow {
		t.Fatal("the option was saved as on")
	}
}

func TestScreenSharingOffIsExplained(t *testing.T) {
	le := newLoginEnv(t)
	if err := le.m.EnableLogin(context.Background()); err != nil {
		t.Fatal(err)
	}
	le.uid.Store(0)
	le.share.down.Store(true)
	_, v, typ := le.dialLogin()
	if typ != TypeReject || v["code"] != CodeScreenSharing {
		t.Fatalf("expected %q, got type %d %v", CodeScreenSharing, typ, v)
	}
}

func TestLoginWindowPipesBytesBothWays(t *testing.T) {
	le := newLoginEnv(t)
	if err := le.m.EnableLogin(context.Background()); err != nil {
		t.Fatal(err)
	}
	le.uid.Store(0)
	conn, v, typ := le.dialLogin()
	if typ != TypeReady || v["mode"] != "login" {
		t.Fatalf("expected ready with mode login, got type %d %v", typ, v)
	}
	r := bufio.NewReader(conn)
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if line, _ := r.ReadString('\n'); line != "RFB 003.889\n" {
		t.Fatalf("the server greeting did not come through: %q", line)
	}
	_, _ = conn.Write([]byte("hello-server\n"))
	if line, _ := r.ReadString('\n'); line != "ACK:hello-server\n" {
		t.Fatalf("the answer did not come back: %q", line)
	}
	select {
	case got := <-le.share.got:
		if got != "hello-server" {
			t.Fatalf("the server received %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("the server received nothing")
	}
	// The pipe is opaque: nothing of it may be in the daemon's log.
	if bytesContain(le.logs.Bytes(), "hello-server") {
		t.Fatal("what went through the pipe was logged")
	}
}

func bytesContain(b []byte, s string) bool {
	return len(s) > 0 && string(b) != "" && contains(string(b), s)
}
func contains(a, b string) bool {
	for i := 0; i+len(b) <= len(a); i++ {
		if a[i:i+len(b)] == b {
			return true
		}
	}
	return false
}

// The password went in: the connection ends so the controller can reconnect, and the display is
// held asleep until a normal session has its guard up.
func TestLoginCommitEndsTheBridgeAndHoldsTheDisplayDown(t *testing.T) {
	le := newLoginEnv(t)
	if err := le.m.EnableLogin(context.Background()); err != nil {
		t.Fatal(err)
	}
	le.uid.Store(0)
	conn, _, _ := le.dialLogin()
	le.watch.ch <- LoginEvent{Kind: "commit"}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 64)
	for {
		if _, err := conn.Read(buf); err != nil {
			break
		}
	}
	waitFor(t, "end reason", func() bool { return le.m.Status().LastEnd == "logged in at the login window" })
	waitFor(t, "display held down", func() bool { return le.rec.count("lock") >= 3 })
	// It stops by itself after the limit.
	time.Sleep(450 * time.Millisecond)
	n := le.rec.count("lock")
	time.Sleep(100 * time.Millisecond)
	if le.rec.count("lock") != n {
		t.Fatal("the display kept being put to sleep after the time limit")
	}
}

// The first session after the hand-over covers the screen: the repeated sleep stops then.
// While the login is handing over to the desktop, a new connection is told to retry; it must not
// land in the login window bridge again.
func TestConnectionDuringHandoverIsToldToRetry(t *testing.T) {
	le := newLoginEnv(t)
	le.m.d.SuppressFor = 5 * time.Second
	if err := le.m.EnableLogin(context.Background()); err != nil {
		t.Fatal(err)
	}
	le.uid.Store(0)
	conn, _, _ := le.dialLogin()
	le.watch.ch <- LoginEvent{Kind: "commit"}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 8)
	for {
		if _, err := conn.Read(buf); err != nil {
			break
		}
	}
	waitFor(t, "held down", func() bool { return le.rec.count("lock") >= 2 })
	_, v, typ := le.dialLogin()
	if typ != TypeReject || v["code"] != CodeHandover {
		t.Fatalf("expected a retry refusal with %q, got type %d %v", CodeHandover, typ, v)
	}
}

// A wrong password: the login window rejects it, the display is let go and the controller can
// connect to the login window again to retry.
func TestWrongPasswordReleasesTheDisplayAndAllowsARetry(t *testing.T) {
	le := newLoginEnv(t)
	le.m.d.SuppressFor = 10 * time.Second
	if err := le.m.EnableLogin(context.Background()); err != nil {
		t.Fatal(err)
	}
	le.uid.Store(0)
	conn, _, _ := le.dialLogin()
	le.watch.ch <- LoginEvent{Kind: "commit"}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 8)
	for {
		if _, err := conn.Read(buf); err != nil {
			break
		}
	}
	waitFor(t, "held down", func() bool { return le.rec.count("lock") >= 2 })
	_, _, typ := le.dialLogin()
	if typ != TypeReject {
		t.Fatalf("a connection during the hand-over was let in (type %d)", typ)
	}
	le.watch.ch <- LoginEvent{Kind: "failed"}
	waitFor(t, "released", func() bool { le.m.mu.Lock(); defer le.m.mu.Unlock(); return le.m.suppressStop == nil })
	n := le.rec.count("lock")
	time.Sleep(100 * time.Millisecond)
	if d := le.rec.count("lock") - n; d > 1 {
		t.Fatalf("the display kept being put to sleep after the login failed (%d more)", d)
	}
	_, v, typ := le.dialLogin()
	if typ != TypeReady || v["mode"] != "login" {
		t.Fatalf("could not retry at the login window: type %d %v", typ, v)
	}
}

func TestSuppressionStopsWhenTheGuardIsUp(t *testing.T) {
	le := newLoginEnv(t)
	le.m.d.SuppressFor = 5 * time.Second
	if err := le.m.EnableLogin(context.Background()); err != nil {
		t.Fatal(err)
	}
	le.uid.Store(0)
	conn, _, _ := le.dialLogin()
	le.watch.ch <- LoginEvent{Kind: "commit"}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 8)
	for {
		if _, err := conn.Read(buf); err != nil {
			break
		}
	}
	waitFor(t, "held down", func() bool { return le.rec.count("lock") >= 2 })
	le.uid.Store(501) // the owner is at the console now
	c := le.dial()
	c.hello()
	c.next(TypeReady)
	n := le.rec.count("lock")
	time.Sleep(100 * time.Millisecond)
	if d := le.rec.count("lock") - n; d > 1 {
		t.Fatalf("the display kept being put to sleep after the guard was up (%d more)", d)
	}
}

// Somebody else logged in: the Mac stays locked and no session comes up for them.
func TestAnotherUsersLoginIsLockedAndRefused(t *testing.T) {
	le := newLoginEnv(t)
	if err := le.m.EnableLogin(context.Background()); err != nil {
		t.Fatal(err)
	}
	le.uid.Store(0)
	conn, _, _ := le.dialLogin()
	le.uid.Store(502)
	le.watch.ch <- LoginEvent{Kind: "user", UID: 502}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 8)
	for {
		if _, err := conn.Read(buf); err != nil {
			break
		}
	}
	waitFor(t, "end reason", func() bool { return le.m.Status().LastEnd == "another user logged in" })
	before := le.rec.count("lock")
	waitFor(t, "locked again at the end", func() bool { return le.rec.count("lock") > before+2 })
	c := le.dial()
	c.hello()
	if why := c.closed(); why != "another user is using this Mac" {
		t.Fatalf("the other user's session was not refused: %q", why)
	}
	if le.rec.count("guard-start") != 0 {
		t.Fatal("a session was started for another user")
	}
}

// Somebody logs in at the Mac itself after the hand-over began: their screen is not held down.
func TestAnotherUsersScreenIsNotHeldDownAfterTheCommit(t *testing.T) {
	le := newLoginEnv(t)
	le.m.d.SuppressFor = 10 * time.Second
	if err := le.m.EnableLogin(context.Background()); err != nil {
		t.Fatal(err)
	}
	le.uid.Store(0)
	conn, _, _ := le.dialLogin()
	le.watch.ch <- LoginEvent{Kind: "commit"}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 8)
	for {
		if _, err := conn.Read(buf); err != nil {
			break
		}
	}
	waitFor(t, "held down", func() bool { return le.rec.count("lock") >= 2 })
	le.uid.Store(502)
	le.watch.ch <- LoginEvent{Kind: "user", UID: 502}
	waitFor(t, "released", func() bool { le.m.mu.Lock(); defer le.m.mu.Unlock(); return le.m.suppressStop == nil })
	n := le.rec.count("lock")
	time.Sleep(100 * time.Millisecond)
	if d := le.rec.count("lock") - n; d > 1 {
		t.Fatalf("the other user's screen kept being put to sleep (%d more)", d)
	}
}

func TestDisablingTheLoginOptionEndsTheBridge(t *testing.T) {
	le := newLoginEnv(t)
	if err := le.m.EnableLogin(context.Background()); err != nil {
		t.Fatal(err)
	}
	le.uid.Store(0)
	conn, _, _ := le.dialLogin()
	if err := le.m.DisableLogin(); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 8)
	for {
		if _, err := conn.Read(buf); err != nil {
			break
		}
	}
	waitFor(t, "end reason", func() bool {
		return le.m.Status().LastEnd == "remote login at the login window was switched off"
	})
	if le.store.Load().LoginWindow {
		t.Fatal("the option is still saved as on")
	}
}

func TestSwitchingRemoteControlOffAlsoSwitchesTheLoginOptionOff(t *testing.T) {
	le := newLoginEnv(t)
	if err := le.m.EnableLogin(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := le.m.Disable(); err != nil {
		t.Fatal(err)
	}
	if le.store.Load().LoginWindow {
		t.Fatal("the login option outlived remote control")
	}
}

// The signature warm-up runs beside the login window session and ends with it.
func TestLoginWindowWarmsTheAgents(t *testing.T) {
	le := newLoginEnv(t)
	// The manager's own loop warms them too, with a context that outlives the session: only the
	// session's call can end before the test does.
	ended := make(chan struct{}, 8)
	le.m.d.WarmAgents = func(ctx context.Context) { <-ctx.Done(); ended <- struct{}{} }
	le.uid.Store(0)
	conn, _, typ := le.dialLogin()
	if typ != TypeReady {
		t.Fatalf("the warm-up held the login window up: type %d", typ)
	}
	conn.Close()
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("not started, or left running")
	}
}

// The signatures are checked ahead of time while remote control is on, and only then.
func TestAgentsAreCheckedAheadOnlyWhileSwitchedOn(t *testing.T) {
	for _, on := range []bool{false, true} {
		var calls atomic.Int32
		store := &Store{Path: filepath.Join(t.TempDir(), "s.json")}
		if err := store.Save(Settings{Enabled: on}); err != nil {
			t.Fatal(err)
		}
		m := NewManager(Deps{Store: store, WarmEvery: time.Millisecond, WarmAgents: func(context.Context) { calls.Add(1) }})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { m.Run(ctx); close(done) }()
		time.Sleep(2300 * time.Millisecond) // the start and one round of the loop
		cancel()
		<-done
		if n := calls.Load(); (on && n != 2) || (!on && n != 0) {
			t.Errorf("switched on %v: checked %d times", on, n)
		}
	}
}
