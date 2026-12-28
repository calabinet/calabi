package macremote

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestEndingDoesNotBlockOnUnresponsiveGuard(t *testing.T) {
	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()
	c := New(Config{DisarmTimeout: 30 * time.Millisecond})
	c.conn, c.state = local, StateArmed
	done := make(chan struct{})
	go func() { c.Ending(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stalled guard prevented cleanup")
	}
}

// pipeListener hands out in-memory connections, so the tests need no sockets.
type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn, 4), closed: make(chan struct{})}
}
func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, errors.New("closed")
	}
}
func (l *pipeListener) Close() error   { l.once.Do(func() { close(l.closed) }); return nil }
func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

// dial returns the guard's end of a new connection.
func (l *pipeListener) dial() net.Conn {
	daemonSide, guardSide := net.Pipe()
	l.conns <- daemonSide
	return guardSide
}

type fakeLocker struct {
	calls   atomic.Int32
	failFor int32 // number of initial failures
	last    atomic.Int64
}

func (f *fakeLocker) LockNow() error {
	n := f.calls.Add(1)
	f.last.Store(time.Now().UnixNano())
	if n <= f.failFor {
		return errors.New("pmset failed")
	}
	return nil
}
func (f *fakeLocker) Preflight() error { return nil }

type fakePeer struct{ reject atomic.Int32 }

func (p *fakePeer) Check(net.Conn) error {
	if p.reject.Add(-1) >= 0 {
		return errors.New("wrong peer")
	}
	return nil
}

// guardBehaviour describes how the simulated guard acts.
type guardBehaviour struct {
	noHello     bool
	noArmed     bool
	noPong      bool
	noDisarm    bool
	closeAfter  string // close the connection after seeing this command
	sendOnArm   []string
	junkFirst   []string
	closeBefore bool        // close right after hello
	seen        chan string // every command the guard reads, when set
}

func runGuard(conn net.Conn, b guardBehaviour) {
	go func() {
		defer conn.Close()
		for _, j := range b.junkFirst {
			io.WriteString(conn, j+"\n")
		}
		if !b.noHello {
			io.WriteString(conn, "hello pid=1\n")
		}
		if b.closeBefore {
			return
		}
		sc := bufio.NewScanner(conn)
		for sc.Scan() {
			cmd := strings.TrimSpace(sc.Text())
			if b.seen != nil {
				b.seen <- cmd
			}
			switch cmd {
			case CmdArm:
				for _, m := range b.sendOnArm {
					io.WriteString(conn, m+"\n")
				}
				if !b.noArmed {
					io.WriteString(conn, "armed displays=1\n")
				}
			case CmdPing:
				if !b.noPong {
					io.WriteString(conn, "pong\n")
				}
			case CmdDisarm:
				if b.noDisarm {
					continue
				}
				io.WriteString(conn, "disarmed dropped=0\n")
				return
			}
			if b.closeAfter != "" && cmd == b.closeAfter {
				return
			}
		}
	}()
}

type harness struct {
	t      *testing.T
	ln     *pipeListener
	locker *fakeLocker
	peer   *fakePeer
	ctl    *Controller
	launch func(*pipeListener)
}

func newHarness(t *testing.T, b guardBehaviour) *harness {
	t.Helper()
	h := &harness{t: t, ln: newPipeListener(), locker: &fakeLocker{}, peer: &fakePeer{}}
	h.launch = func(l *pipeListener) { runGuard(l.dial(), b) }
	h.ctl = New(Config{
		Listen:            func() (net.Listener, error) { return h.ln, nil },
		Launcher:          launcherFunc(func(context.Context) error { h.launch(h.ln); return nil }),
		Locker:            h.locker,
		Peer:              h.peer,
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		HelloTimeout:      300 * time.Millisecond,
		ArmTimeout:        300 * time.Millisecond,
		HeartbeatInterval: 30 * time.Millisecond,
		HeartbeatTimeout:  150 * time.Millisecond,
		DisarmTimeout:     200 * time.Millisecond,
	})
	return h
}

type launcherFunc func(context.Context) error

func (f launcherFunc) Start(ctx context.Context) error { return f(ctx) }

func (h *harness) waitState(want State, within time.Duration) {
	h.t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if h.ctl.State() == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.t.Fatalf("state = %s, want %s", h.ctl.State(), want)
}

func (h *harness) waitEvent(kind string, within time.Duration) Event {
	h.t.Helper()
	deadline := time.After(within)
	for {
		select {
		case e := <-h.ctl.Events():
			if e.Kind == kind {
				return e
			}
		case <-deadline:
			h.t.Fatalf("no %q event within %s", kind, within)
		}
	}
}

func TestNormalSession(t *testing.T) {
	h := newHarness(t, guardBehaviour{})
	if err := h.ctl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.ctl.State() != StateArmed {
		t.Fatalf("state = %s", h.ctl.State())
	}
	time.Sleep(120 * time.Millisecond) // several heartbeats go by without trouble
	if h.ctl.State() != StateArmed {
		t.Fatalf("heartbeat killed a healthy session: %s", h.ctl.State())
	}
	if err := h.ctl.Stop(); err != nil {
		t.Fatal(err)
	}
	h.waitState(StateClosed, time.Second)
	if n := h.locker.calls.Load(); n != 0 {
		t.Fatalf("a deliberate stop locked the screen %d time(s)", n)
	}
}

func TestStartTwiceIsRefused(t *testing.T) {
	h := newHarness(t, guardBehaviour{})
	if err := h.ctl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := h.ctl.Start(context.Background()); err == nil {
		t.Fatal("second start was accepted")
	}
	_ = h.ctl.Stop()
}

func TestGuardNeverConnects(t *testing.T) {
	h := newHarness(t, guardBehaviour{})
	h.launch = func(*pipeListener) {}
	if err := h.ctl.Start(context.Background()); err == nil {
		t.Fatal("expected a timeout")
	}
	if h.ctl.State() != StateIdle || h.locker.calls.Load() != 0 {
		t.Fatalf("state %s, locks %d: nothing was shielded, so nothing to lock", h.ctl.State(), h.locker.calls.Load())
	}
}

func TestSilentGuardTimesOutWithoutLocking(t *testing.T) {
	h := newHarness(t, guardBehaviour{noHello: true})
	if err := h.ctl.Start(context.Background()); err == nil {
		t.Fatal("expected a handshake failure")
	}
	if h.locker.calls.Load() != 0 {
		t.Fatal("locked before arm was ever sent")
	}
}

func TestGuardLeavesBeforeArm(t *testing.T) {
	h := newHarness(t, guardBehaviour{closeBefore: true})
	if err := h.ctl.Start(context.Background()); err == nil {
		t.Fatal("expected a failure")
	}
	time.Sleep(50 * time.Millisecond)
	if h.locker.calls.Load() != 0 {
		t.Fatal("locked although the guard never armed")
	}
}

// leavingConn is a connection whose guard goes away while arm is being written.
type leavingConn struct {
	net.Conn
	guard net.Conn
}

func (c leavingConn) Write([]byte) (int, error) {
	c.guard.Close()
	time.Sleep(50 * time.Millisecond) // the read loop sees the end before the write fails
	return 0, io.ErrClosedPipe
}

func TestGuardLeavesWhileArmIsSent(t *testing.T) {
	h := newHarness(t, guardBehaviour{})
	h.launch = func(l *pipeListener) {
		daemonSide, guardSide := net.Pipe()
		l.conns <- leavingConn{daemonSide, guardSide}
		go io.WriteString(guardSide, "hello pid=1\n")
	}
	if err := h.ctl.Start(context.Background()); err == nil {
		t.Fatal("expected a failure")
	}
	h.waitEvent("closed", time.Second)
	if h.locker.calls.Load() != 0 {
		t.Fatal("locked although arm never reached the guard")
	}
}

func TestArmTimeoutLocks(t *testing.T) {
	h := newHarness(t, guardBehaviour{noArmed: true})
	if err := h.ctl.Start(context.Background()); err == nil {
		t.Fatal("expected arm to fail")
	}
	time.Sleep(50 * time.Millisecond)
	if n := h.locker.calls.Load(); n != 1 {
		t.Fatalf("locks = %d, want 1: the guard may already be shielding the screen", n)
	}
}

func TestGuardDiesWhileArmedLocksQuickly(t *testing.T) {
	h := newHarness(t, guardBehaviour{})
	var guardEnd net.Conn
	h.launch = func(l *pipeListener) { guardEnd = l.dial(); runGuardKeepingConn(guardEnd) }
	if err := h.ctl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	killed := time.Now()
	guardEnd.Close()
	h.waitEvent("closed", time.Second)
	if n := h.locker.calls.Load(); n != 1 {
		t.Fatalf("locks = %d, want exactly 1", n)
	}
	if took := time.Unix(0, h.locker.last.Load()).Sub(killed); took > 100*time.Millisecond {
		t.Fatalf("lock came %s after the guard died, want under 100ms", took)
	}
	if h.ctl.State() != StateClosed {
		t.Fatalf("state = %s", h.ctl.State())
	}
}

// runGuardKeepingConn is a well-behaved guard on a connection the test can close itself.
func runGuardKeepingConn(conn net.Conn) {
	go func() {
		io.WriteString(conn, "hello pid=1\n")
		sc := bufio.NewScanner(conn)
		for sc.Scan() {
			switch strings.TrimSpace(sc.Text()) {
			case CmdArm:
				io.WriteString(conn, "armed displays=1\n")
			case CmdPing:
				io.WriteString(conn, "pong\n")
			}
		}
	}()
}

func TestHeartbeatSilenceLocks(t *testing.T) {
	h := newHarness(t, guardBehaviour{noPong: true})
	if err := h.ctl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.waitEvent("closed", time.Second)
	if n := h.locker.calls.Load(); n != 1 {
		t.Fatalf("locks = %d, want 1", n)
	}
}

func TestGuardReportsFailure(t *testing.T) {
	h := newHarness(t, guardBehaviour{closeAfter: CmdPing})
	if err := h.ctl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.waitEvent("closed", time.Second)
	if h.locker.calls.Load() != 1 {
		t.Fatalf("locks = %d, want 1", h.locker.calls.Load())
	}
}

func TestFailAndLocalExitAreReported(t *testing.T) {
	for _, tc := range []struct{ msg, kind, detail string }{
		{"fail reason=no_heartbeat", "fail", "no_heartbeat"},
		{"local-exit", "local-exit", ""},
		{"displays n=2", "displays", "2"},
		{"tap-reenabled count=3", "tap-reenabled", "3"},
	} {
		h := newHarness(t, guardBehaviour{sendOnArm: []string{tc.msg}})
		if err := h.ctl.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		if e := h.waitEvent(tc.kind, time.Second); e.Detail != tc.detail {
			t.Fatalf("%s: detail %q, want %q", tc.kind, e.Detail, tc.detail)
		}
		_ = h.ctl.Stop()
	}
}

func TestSecondConnectionIsRefused(t *testing.T) {
	h := newHarness(t, guardBehaviour{})
	if err := h.ctl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	intruder := h.ln.dial()
	intruder.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := intruder.Read(make([]byte, 1)); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the second connection was not closed: %v", err)
	}
	if h.ctl.State() != StateArmed {
		t.Fatalf("an intruder broke the session: %s", h.ctl.State())
	}
	_ = h.ctl.Stop()
}

func TestWrongPeerIsRefusedThenRealGuardAccepted(t *testing.T) {
	h := newHarness(t, guardBehaviour{})
	h.peer.reject.Store(1)
	h.launch = func(l *pipeListener) {
		bad := l.dial() // refused by the peer check
		go io.Copy(io.Discard, bad)
		runGuard(l.dial(), guardBehaviour{})
	}
	if err := h.ctl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = h.ctl.Stop()
}

func TestStopWithoutConfirmationLocks(t *testing.T) {
	h := newHarness(t, guardBehaviour{noDisarm: true})
	if err := h.ctl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := h.ctl.Stop(); err == nil {
		t.Fatal("expected an error")
	}
	time.Sleep(50 * time.Millisecond)
	if n := h.locker.calls.Load(); n != 1 {
		t.Fatalf("locks = %d, want 1", n)
	}
}

func TestJunkLinesAreIgnored(t *testing.T) {
	h := newHarness(t, guardBehaviour{junkFirst: []string{"", "   ", "=== x", "weird a= b=1", "armed"}})
	// "armed" before the hello must not be taken for the answer to arm; the real flow still completes.
	if err := h.ctl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = h.ctl.Stop()
}

func TestLockRetriesAfterFailure(t *testing.T) {
	h := newHarness(t, guardBehaviour{})
	h.locker.failFor = 2
	var guardEnd net.Conn
	h.launch = func(l *pipeListener) { guardEnd = l.dial(); runGuardKeepingConn(guardEnd) }
	if err := h.ctl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	guardEnd.Close()
	h.waitEvent("closed", time.Second)
	if n := h.locker.calls.Load(); n != 3 {
		t.Fatalf("lock attempts = %d, want 3 (two failures then success)", n)
	}
}

func TestRestartAfterClose(t *testing.T) {
	h := newHarness(t, guardBehaviour{})
	for i := 0; i < 2; i++ {
		h.ln = newPipeListener()
		if err := h.ctl.Start(context.Background()); err != nil {
			t.Fatalf("session %d: %v", i, err)
		}
		if err := h.ctl.Stop(); err != nil {
			t.Fatal(err)
		}
		h.waitState(StateClosed, time.Second)
	}
}

func TestParseGuardLine(t *testing.T) {
	m, err := ParseGuardLine("armed displays=2 extra=x")
	if err != nil || m.Kind != "armed" || m.Args["displays"] != "2" || m.Args["extra"] != "x" {
		t.Fatalf("%+v %v", m, err)
	}
	if _, err := ParseGuardLine("   "); err == nil {
		t.Fatal("blank line parsed")
	}
	m, _ = ParseGuardLine("fail reason=a_b")
	if m.Args["reason"] != "a_b" {
		t.Fatalf("%+v", m)
	}
}

func TestParseScreenLockStatus(t *testing.T) {
	good := "2026-12-12 21:50:19.986 sysadminctl[5088:53829] screenLock delay is immediate\n"
	if err := ParseScreenLockStatus(good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"sysadminctl[1:2] screenLock is off",
		"sysadminctl[1:2] screenLock delay is 5 seconds",
		"",
		"something unexpected",
	} {
		if err := ParseScreenLockStatus(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

// The guard hears that the session is ending before the real screens come back, so it can drop
// its icon and text; a guard that is not armed is not told.
func TestEndingReachesAnArmedGuard(t *testing.T) {
	seen := make(chan string, 16)
	h := newHarness(t, guardBehaviour{seen: seen})
	h.ctl.Ending() // not started: nothing is sent
	if err := h.ctl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.ctl.Ending()
	deadline := time.After(time.Second)
	for {
		select {
		case cmd := <-seen:
			if cmd == CmdEnding {
				return
			}
		case <-deadline:
			t.Fatal("the guard was not told the session is ending")
		}
	}
}

func TestStartupMillisUsesOnlyGuardTimingFields(t *testing.T) {
	h := newHarness(t, guardBehaviour{noArmed: true, sendOnArm: []string{"armed displays=1 overlay_ms=37 visible_ms=250 input_ms=-3 blackout_ms=oops extra_ms=45"}})
	if err := h.ctl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer h.ctl.Stop()
	got := h.ctl.StartupMillis()
	for _, key := range []string{"guard_listen", "guard_connect", "guard_verify", "guard_hello", "guard_arm"} {
		if v, ok := got[key]; !ok || v < 0 {
			t.Fatalf("missing %s: %v", key, got)
		}
	}
	delete(got, "guard_launch") // only there when the launch command ended before the guard connected
	if len(got) != 7 || got["guard_overlay"] != 37 || got["guard_visible"] != 250 {
		t.Fatalf("unexpected metrics: %v", got)
	}
}
