package session

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/macremote"
)

// ---- fakes ----

type recorder struct {
	mu  sync.Mutex
	log []string
}

func (r *recorder) add(s string) { r.mu.Lock(); r.log = append(r.log, s); r.mu.Unlock() }
func (r *recorder) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.log...)
}
func (r *recorder) index(s string) int {
	for i, v := range r.all() {
		if v == s {
			return i
		}
	}
	return -1
}
func (r *recorder) count(s string) int {
	n := 0
	for _, v := range r.all() {
		if v == s {
			n++
		}
	}
	return n
}

type fakeGuard struct {
	closing  chan struct{}
	rec      *recorder
	events   chan macremote.Event
	startErr error
}

func (g *fakeGuard) Start(ctx context.Context) error {
	if g.startErr != nil {
		return g.startErr
	}
	g.rec.add("guard-start")
	return nil
}
func (g *fakeGuard) Stop() error                    { g.rec.add("guard-stop"); return nil }
func (g *fakeGuard) Ending()                        { g.rec.add("guard-ending") }
func (g *fakeGuard) Events() <-chan macremote.Event { return g.events }
func (g *fakeGuard) GuardPID() int                  { return 4242 }

type fakeLink struct {
	rec    *recorder
	frames chan Frame
	mu     sync.Mutex
	sent   []Frame
	closed bool
}

func (l *fakeLink) Send(f Frame) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sent = append(l.sent, Frame{Type: f.Type, Payload: append([]byte(nil), f.Payload...)})
	if f.Type == TypeVirtualDisplay && strings.Contains(string(f.Payload), `"off"`) {
		l.rec.add("virtual-off")
	}
	return nil
}
func (l *fakeLink) Frames() <-chan Frame { return l.frames }
func (l *fakeLink) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed {
		l.closed = true
		l.rec.add("capture-close")
		close(l.frames)
	}
}
func (l *fakeLink) sentOfType(t byte) []Frame {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []Frame
	for _, f := range l.sent {
		if f.Type == t {
			out = append(out, f)
		}
	}
	return out
}
func (l *fakeLink) kill() { l.Close() }

type fakeCapture struct {
	rec   *recorder
	mu    sync.Mutex
	links []*fakeLink
	fail  error
	// failFirst makes this many starts fail as if the process did not connect in time.
	failFirst atomic.Int32
}

func (c *fakeCapture) Start(ctx context.Context) (CaptureLink, error) {
	if c.fail != nil {
		return nil, c.fail
	}
	if c.failFirst.Add(-1) >= 0 {
		c.rec.add("capture-late")
		return nil, errors.New("the capture process did not connect in time")
	}
	l := &fakeLink{rec: c.rec, frames: make(chan Frame, 128)}
	l.frames <- JSONFrame(TypeDisplays, map[string]any{"displays": []map[string]any{{"id": 1, "w": 1296, "h": 810}, {"id": 7, "w": 800, "h": 600}}})
	c.mu.Lock()
	c.links = append(c.links, l)
	c.mu.Unlock()
	c.rec.add("capture-start")
	return l, nil
}
func (c *fakeCapture) last() *fakeLink {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.links) == 0 {
		return nil
	}
	return c.links[len(c.links)-1]
}
func (c *fakeCapture) count() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.links) }

type fakeLocker struct {
	rec *recorder
	err error
	// onLock runs after a lock, standing in for the lock screen coming up.
	onLock func()
}

// Most tests have no lock screen to report; the end of a session waits for it only briefly.

func (l *fakeLocker) LockNow() error {
	if l.err != nil {
		return l.err
	}
	l.rec.add("lock")
	if l.onLock != nil {
		l.onLock()
	}
	return nil
}
func (l *fakeLocker) Preflight() error { return nil }

type env struct {
	t         *testing.T
	rec       *recorder
	guard     *fakeGuard
	capture   *fakeCapture
	locker    *fakeLocker
	store     *Store
	m         *Manager
	logs      *bytes.Buffer
	own       func(netip.Addr) bool
	confirm   func(context.Context) (bool, error)
	pre       func() error
	helloWait atomic.Int64 // the guard's hello wait of the last session
	cancel    context.CancelFunc
}

func newEnv(t *testing.T) *env {
	t.Helper()
	rec := &recorder{}
	e := &env{t: t, rec: rec, logs: &bytes.Buffer{},
		guard:   &fakeGuard{rec: rec, events: make(chan macremote.Event, 8)},
		capture: &fakeCapture{rec: rec},
		locker:  &fakeLocker{rec: rec},
		store:   &Store{Path: filepath.Join(t.TempDir(), "mac-remote.json")},
		own:     func(netip.Addr) bool { return true },
		confirm: func(context.Context) (bool, error) { return true, nil },
	}
	port := 0
	logger := slog.New(slog.NewTextHandler(&lockedWriter{w: e.logs}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.m = NewManager(Deps{
		Store:    e.store,
		NewGuard: func(w time.Duration) Guard { e.helloWait.Store(int64(w)); return e.guard },
		Capture:  e.capture,
		Locker:   e.locker,
		Preflight: func() error {
			if e.pre != nil {
				return e.pre()
			}
			return nil
		},
		Confirm:          func(ctx context.Context) (bool, error) { return e.confirm(ctx) },
		IsOwnDevice:      func(a netip.Addr) bool { return e.own(a) },
		OverlayAddr:      func() (netip.Addr, bool) { return netip.MustParseAddr("127.0.0.1"), true },
		Logger:           logger,
		Port:             &port,
		HandshakeTimeout: 300 * time.Millisecond,
		StartTimeout:     2 * time.Second,
		HeartbeatEvery:   50 * time.Millisecond,
		SilenceTimeout:   400 * time.Millisecond,
		// Short too, so a test sees the capture process given up after a display change.
		DisplayChangeSilence: 1500 * time.Millisecond,
		CaptureRestartDelay:  50 * time.Millisecond,
		DisarmWait:           time.Second,
		LockScreenWait:       30 * time.Millisecond,
		PostLockHold:         10 * time.Millisecond,
		EndBlackoutHold:      20 * time.Millisecond,
	})
	return e
}

type lockedWriter struct {
	mu sync.Mutex
	w  *bytes.Buffer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func (e *env) run() {
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel = cancel
	go e.m.Run(ctx)
	e.t.Cleanup(func() { cancel(); time.Sleep(20 * time.Millisecond) })
}

func (e *env) enable() {
	e.t.Helper()
	if err := e.m.Enable(context.Background()); err != nil {
		e.t.Fatalf("enable: %v", err)
	}
	waitFor(e.t, "listening", func() bool { return e.m.ListenAddr() != "" })
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	for time.Now().Before(end) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// controller is a test client of the daemon.
type controller struct {
	t    *testing.T
	conn net.Conn
	in   chan Frame
}

func (e *env) dial() *controller {
	e.t.Helper()
	conn, err := net.Dial("tcp", e.m.ListenAddr())
	if err != nil {
		e.t.Fatalf("dial: %v", err)
	}
	c := &controller{t: e.t, conn: conn, in: make(chan Frame, 256)}
	go func() {
		defer close(c.in)
		for {
			f, err := ReadFrame(conn, func(byte) int { return 32 << 20 })
			if err != nil {
				return
			}
			c.in <- f
		}
	}()
	e.t.Cleanup(func() { conn.Close() })
	return c
}

func (c *controller) send(f Frame) { _, _ = c.conn.Write(f.Encode()) }
func (c *controller) hello() {
	c.send(JSONFrame(TypeHello, map[string]any{"version": ProtocolVersion, "name": "test-laptop"}))
}

// next returns the next frame of the wanted type, skipping pings and stats.
func (c *controller) next(want byte) Frame {
	c.t.Helper()
	timeout := time.After(3 * time.Second)
	for {
		select {
		case f, ok := <-c.in:
			if !ok {
				c.t.Fatalf("connection closed while waiting for frame %d", want)
			}
			if f.Type == want {
				return f
			}
			if f.Type == TypePing {
				c.send(Frame{Type: TypePong})
			}
		case <-timeout:
			c.t.Fatalf("timed out waiting for frame %d", want)
		}
	}
}

// closed waits for the daemon to hang up, answering pings meanwhile.
func (c *controller) closed() (reason string) {
	c.t.Helper()
	timeout := time.After(3 * time.Second)
	for {
		select {
		case f, ok := <-c.in:
			if !ok {
				return reason
			}
			if f.Type == TypePing {
				c.send(Frame{Type: TypePong})
			}
			if f.Type == TypeEnd || f.Type == TypeReject {
				var v map[string]string
				_ = json.Unmarshal(f.Payload, &v)
				reason = v["reason"]
			}
		case <-timeout:
			c.t.Fatalf("the daemon did not hang up")
		}
	}
}

// settle returns once the session process has handled every frame c sent before: input is always
// passed on, and in order.
func (c *controller) settle(link *fakeLink) {
	c.t.Helper()
	n := len(link.sentOfType(TypeInput))
	c.send(Frame{Type: TypeInput, Payload: []byte{1, 0, 0, 0, 1, 0, 0, 0, 0}})
	waitFor(c.t, "the frames before to be handled", func() bool { return len(link.sentOfType(TypeInput)) > n })
}

func (e *env) startSession() *controller {
	e.t.Helper()
	e.run()
	e.enable()
	c := e.dial()
	c.hello()
	var ready struct {
		Version  int `json:"version"`
		Displays []struct {
			ID uint32 `json:"id"`
		} `json:"displays"`
	}
	if err := json.Unmarshal(c.next(TypeReady).Payload, &ready); err != nil || ready.Version != ProtocolVersion || len(ready.Displays) != 2 {
		e.t.Fatalf("ready frame is not {version, displays:[..]}: %+v %v", ready, err)
	}
	waitFor(e.t, "active", func() bool { return e.m.Status().State == "active" })
	return c
}

// ---- tests ----

func TestDefaultsToOff(t *testing.T) {
	e := newEnv(t)
	e.run()
	time.Sleep(50 * time.Millisecond)
	if st := e.m.Status(); st.Enabled || st.State != "off" {
		t.Fatalf("status %+v, want off", st)
	}
	if e.m.ListenAddr() != "" {
		t.Fatal("listening while off")
	}
}

func TestCorruptSettingsMeanOff(t *testing.T) {
	e := newEnv(t)
	if err := writeFile(e.store.Path, "{ not json"); err != nil {
		t.Fatal(err)
	}
	if e.store.Load().Enabled {
		t.Fatal("a corrupt file switched remote control on")
	}
	if (&Store{Path: filepath.Join(t.TempDir(), "missing.json")}).Load().Enabled {
		t.Fatal("a missing file switched remote control on")
	}
}

func TestEnableNeedsConfirmationAndPreflight(t *testing.T) {
	e := newEnv(t)
	e.run()
	e.confirm = func(context.Context) (bool, error) { return false, nil }
	if err := e.m.Enable(context.Background()); err == nil {
		t.Fatal("enabled although the person at the Mac said no")
	}
	if e.store.Load().Enabled || e.m.Status().Enabled {
		t.Fatal("a refused confirmation was saved")
	}
	e.confirm = func(context.Context) (bool, error) { return false, errors.New("no dialog") }
	if err := e.m.Enable(context.Background()); err == nil {
		t.Fatal("enabled although the dialog failed")
	}
	e.confirm = func(context.Context) (bool, error) { return true, nil }
	e.pre = func() error { return errors.New("screen lock is not immediate") }
	if err := e.m.Enable(context.Background()); err == nil || !strings.Contains(err.Error(), "screen lock") {
		t.Fatalf("preflight error not reported: %v", err)
	}
	e.pre = nil
	e.enable()
	if !e.store.Load().Enabled {
		t.Fatal("the switch was not saved")
	}
}

func TestDisableClosesListener(t *testing.T) {
	e := newEnv(t)
	e.run()
	e.enable()
	addr := e.m.ListenAddr()
	if err := e.m.Disable(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "listener closed", func() bool { return e.m.ListenAddr() == "" })
	// The kernel's socket goes a moment later, when the blocked Accept has let go of it. A
	// connection that slips in before that gets no session.
	waitFor(t, "port closed", func() bool {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			c.Close()
		}
		return err != nil
	})
	if e.rec.count("guard-start") != 0 {
		t.Fatal("a session started after the switch was turned off")
	}
	if e.store.Load().Enabled {
		t.Fatal("off was not saved")
	}
}

// The switch and the loop in Run look at the listener at the same time. Only one may open it: a
// second one would never be closed, and on the real, fixed port it would fail and report a problem.
func TestSideBySideReconcilesOpenOneListener(t *testing.T) {
	var opened atomic.Int32
	m := NewManager(Deps{
		OverlayAddr: func() (netip.Addr, bool) { return netip.MustParseAddr("127.0.0.1"), true },
		Listen: func(string) (net.Listener, error) {
			opened.Add(1)
			time.Sleep(20 * time.Millisecond) // both are past the check by now
			return net.Listen("tcp", "127.0.0.1:0")
		},
	})
	m.enabled = true
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); m.reconcile() }()
	}
	wg.Wait()
	defer m.shutdown("test over")
	if n := opened.Load(); n != 1 {
		t.Fatalf("opened %d listeners", n)
	}
}

func TestRefusesDevicesThatAreNotTheOwners(t *testing.T) {
	e := newEnv(t)
	e.run()
	e.enable()
	e.own = func(netip.Addr) bool { return false }
	c := e.dial()
	c.hello()
	c.closed()
	if e.rec.count("guard-start") != 0 {
		t.Fatal("a stranger started a session")
	}
}

func TestRejectsWrongVersionAndSilence(t *testing.T) {
	e := newEnv(t)
	e.run()
	e.enable()
	c := e.dial()
	c.send(JSONFrame(TypeHello, map[string]any{"version": 99, "name": "x"}))
	if r := c.closed(); !strings.Contains(r, "version") {
		t.Fatalf("reason %q", r)
	}
	c2 := e.dial() // says nothing
	c2.closed()
	if e.rec.count("guard-start") != 0 {
		t.Fatal("a session started without a valid hello")
	}
}

func TestHappyPathAndOrderOfTheEnd(t *testing.T) {
	e := newEnv(t)
	c := e.startSession()
	link := e.capture.last()
	if got := link.sentOfType(TypeExcludePid); len(got) != 1 || !strings.Contains(string(got[0].Payload), "4242") {
		t.Fatalf("the guard pid was not passed on: %v", got)
	}
	if e.rec.index("guard-start") > e.rec.index("capture-start") {
		t.Fatal("capture started before the guard covered the screen")
	}
	st := e.m.Status()
	if st.Controller == nil || st.Controller.Name != "test-laptop" {
		t.Fatalf("status %+v", st)
	}
	// input and unlock reach the capture process; video reaches the controller
	c.send(Frame{Type: TypeInput, Payload: []byte{1, 0, 0, 0, 1, 0, 0, 0, 0}})
	c.send(Frame{Type: TypeUnlock, Payload: []byte("s3cret-pw")})
	waitFor(t, "input forwarded", func() bool { return len(link.sentOfType(TypeInput)) == 1 && len(link.sentOfType(TypeUnlock)) == 1 })
	if string(link.sentOfType(TypeUnlock)[0].Payload) != "s3cret-pw" {
		t.Fatal("the unlock payload was altered")
	}
	video := make([]byte, 17+10)
	video[16] = 1
	link.frames <- Frame{Type: TypeVideo, Payload: video}
	if f := c.next(TypeVideo); len(f.Payload) != len(video) {
		t.Fatal("video was altered")
	}
	result := JSONFrame(TypeUnlockResult, map[string]any{"ok": true, "unlock_steps": []string{"focus_confirmed", "submitted"}})
	link.frames <- result
	if !bytes.Equal(c.next(TypeUnlockResult).Payload, result.Payload) {
		t.Fatal("unlock diagnostics did not reach the controller intact")
	}

	c.conn.Close() // the controller goes away
	waitFor(t, "capture closed", func() bool { return e.rec.count("capture-close") == 1 })
	waitFor(t, "idle", func() bool { return e.m.Status().State == "listening" })
	log := e.rec.all()
	if !(e.rec.index("lock") >= 0 && e.rec.index("lock") < e.rec.index("guard-stop") && e.rec.index("guard-stop") < e.rec.index("capture-close")) {
		t.Fatalf("wrong order of the end: %v", log)
	}
	if e.rec.count("lock") != 1 {
		t.Fatalf("locked %d times: %v", e.rec.count("lock"), log)
	}
	if strings.Contains(e.logs.String(), "s3cret-pw") {
		t.Fatal("the unlock password is in the log")
	}
	if st := e.m.Status(); st.LastEnd == "" {
		t.Fatalf("no reason recorded: %+v", st)
	}
}

func TestSecondControllerGetsBusy(t *testing.T) {
	e := newEnv(t)
	c := e.startSession()
	c2 := e.dial()
	c2.hello()
	c2.next(TypeBusy)
	c2.closed()
	// the first session is untouched
	if e.m.Status().State != "active" {
		t.Fatal("the first session was disturbed")
	}
	c.conn.Close()
}

func TestReconnectCannotTakeOverLiveController(t *testing.T) {
	e := newEnv(t)
	e.m.d.Display = &fakeDisplay{rec: e.rec}
	c := e.startSession()
	// Keep the original connection responsive longer than the silence limit.
	for i := 0; i < 10; i++ {
		c.next(TypePing)
		c.send(Frame{Type: TypePong})
		// A healthy capture agent also reports while the picture is static.
		e.capture.last().frames <- JSONFrame(TypeStats, map[string]bool{"locked": false})
		other := e.dial()
		other.next(TypeBusy)
		other.closed()
		c.send(Frame{Type: TypePing})
		c.next(TypePong)
	}
	if e.rec.count("lock") != 0 || e.rec.count("reconnect-hold") != 0 || e.capture.count() != 1 {
		t.Fatalf("new connection disturbed live desktop: %v", e.rec.all())
	}
	c.conn.Close()
}

func TestSilentSessionCannotBeKeptAliveByReconnects(t *testing.T) {
	e := newEnv(t)
	e.m.d.Display = &fakeDisplay{rec: e.rec}
	first := e.startSession()
	for i := 0; i < 3; i++ {
		first.next(TypePing) // deliberately do not reply
		other := e.dial()
		other.next(TypeBusy)
		other.closed()
	}
	waitFor(t, "old session fully released", func() bool { return e.m.Status().State == "listening" })
	if e.rec.count("lock") != 1 || e.rec.count("guard-stop") != 1 || e.rec.count("capture-close") != 1 ||
		e.rec.index("guard-stop") < e.rec.index("lock") || e.rec.count("reconnect-hold") != 1 {
		t.Fatalf("unsafe or incomplete cleanup: %v", e.rec.all())
	}
	next := e.dial()
	next.hello()
	next.next(TypeReady)
	next.conn.Close()
}

type recoveryCapture struct {
	*fakeCapture
	restart func(context.Context) (CaptureLink, error)
}

func (c recoveryCapture) Start(ctx context.Context) (CaptureLink, error) {
	if c.count() > 0 {
		return c.restart(ctx)
	}
	return c.fakeCapture.Start(ctx)
}

func TestRecoveryAfterStartupDeadlineUsesFreshContext(t *testing.T) {
	e := newEnv(t)
	e.m.d.StartTimeout = 100 * time.Millisecond
	e.m.d.Capture = recoveryCapture{e.capture, func(ctx context.Context) (CaptureLink, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return e.capture.Start(ctx)
	}}
	c := e.startSession()
	time.Sleep(150 * time.Millisecond)
	e.capture.last().kill()
	c.next(TypeDisplays)
	if e.rec.count("lock") != 0 || e.capture.count() != 2 {
		t.Fatalf("capture restart disrupted the session: %v", e.rec.all())
	}
	c.conn.Close()
}

func TestDroppedControllerCancelsPendingCaptureRestart(t *testing.T) {
	t.Run("disconnected", func(t *testing.T) { testLostDuringRecovery(t, true) })
	t.Run("silent", func(t *testing.T) { testLostDuringRecovery(t, false) })
}

func testLostDuringRecovery(t *testing.T, disconnect bool) {
	e := newEnv(t)
	e.m.d.StartTimeout = 30 * time.Second
	e.m.d.Display = &fakeDisplay{rec: e.rec}
	e.m.d.Capture = recoveryCapture{e.capture, func(ctx context.Context) (CaptureLink, error) {
		e.rec.add("restart-waiting")
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	c := e.startSession()
	e.capture.last().kill()
	waitFor(t, "restart waiting", func() bool { return e.rec.count("restart-waiting") == 1 })
	if disconnect {
		c.conn.Close()
	}
	waitFor(t, "recovery cancelled", func() bool { return e.m.Status().State == "listening" })
	if e.rec.count("lock") != 1 || e.rec.count("reconnect-hold") != 1 {
		t.Fatalf("controller loss during restart: %v", e.rec.all())
	}
}

func TestSwitchOffEndsTheSession(t *testing.T) {
	e := newEnv(t)
	c := e.startSession()
	if err := e.m.Disable(); err != nil {
		t.Fatal(err)
	}
	if r := c.closed(); r == "" {
		t.Fatal("the controller was not told why")
	}
	if e.rec.index("lock") < 0 || e.rec.index("lock") > e.rec.index("guard-stop") {
		t.Fatalf("the Mac must be locked before the guard leaves: %v", e.rec.all())
	}
	if e.m.ListenAddr() != "" {
		t.Fatal("still listening")
	}
}

func TestExitGestureEndsAndSwitchesOff(t *testing.T) {
	e := newEnv(t)
	c := e.startSession()
	e.guard.events <- macremote.Event{Kind: "local-exit"}
	c.closed()
	waitFor(t, "switched off", func() bool { return !e.store.Load().Enabled })
	if e.rec.count("lock") != 1 {
		t.Fatalf("expected one lock: %v", e.rec.all())
	}
}

func TestGuardFailureEndsWithoutADoubleLock(t *testing.T) {
	e := newEnv(t)
	c := e.startSession()
	e.guard.events <- macremote.Event{Kind: "fail", Detail: "no tap"}
	c.closed()
	if e.rec.count("lock") != 0 || e.rec.count("guard-stop") != 0 {
		t.Fatalf("the controller already locks when the guard is lost: %v", e.rec.all())
	}
	if e.rec.count("capture-close") != 1 {
		t.Fatal("capture not stopped")
	}
}

func TestCaptureIsRestartedOnceThenTheSessionEnds(t *testing.T) {
	e := newEnv(t)
	c := e.startSession()
	e.capture.last().kill()
	waitFor(t, "second capture", func() bool { return e.capture.count() == 2 })
	c.next(TypeDisplays) // the controller learns the display list again
	if len(e.capture.last().sentOfType(TypeExcludePid)) != 1 {
		t.Fatal("the restarted capture process did not get the guard pid")
	}
	e.capture.last().kill()
	c.closed()
	if e.capture.count() != 2 {
		t.Fatalf("capture started %d times", e.capture.count())
	}
	if e.rec.count("lock") != 1 {
		t.Fatalf("expected the Mac to be locked: %v", e.rec.all())
	}
}

// A display change can hold the capture process up for longer than the ordinary silence: it is
// not restarted in that time, which would destroy the display it is making.
func TestCaptureMaySilentlyChangeDisplaysForLonger(t *testing.T) {
	e := newEnv(t)
	c := e.startSession()
	c.send(Frame{Type: TypeVirtualDisplay, Payload: []byte(`{"w":1920,"h":1080,"scale":100}`)})
	// The controller keeps talking; the capture process says nothing.
	until := time.Now().Add(time.Second)
	for time.Now().Before(until) {
		c.send(Frame{Type: TypePong})
		time.Sleep(50 * time.Millisecond)
	}
	if n := e.capture.count(); n != 1 {
		t.Fatalf("capture restarted during the display change: started %d times", n)
	}
	for e.capture.count() < 2 && time.Now().Before(until.Add(3*time.Second)) {
		c.send(Frame{Type: TypePong})
		time.Sleep(50 * time.Millisecond)
	}
	if n := e.capture.count(); n != 2 {
		t.Fatalf("a capture process that stayed silent was not restarted: started %d times", n)
	}
}

// At a logout the capture process goes first and the guard right after: capture is not
// started again into a session that is being torn down.
func TestCaptureIsNotRestartedWhenTheGuardGoesToo(t *testing.T) {
	e := newEnv(t)
	c := e.startSession()
	e.capture.last().kill()
	e.guard.events <- macremote.Event{Kind: "closed", Detail: "connection lost"}
	c.closed()
	if n := e.capture.count(); n != 1 {
		t.Fatalf("capture started %d times", n)
	}
}

func TestDisallowedFramesEndTheSession(t *testing.T) {
	for name, f := range map[string]Frame{
		"video from a controller": {Type: TypeVideo, Payload: []byte{1}},
		"exclude pid":             {Type: TypeExcludePid, Payload: []byte(`{"pid":1}`)},
		"bye":                     {Type: TypeBye},
		"oversized input":         {Type: TypeInput, Payload: make([]byte, 5000)},
		"oversized unlock":        {Type: TypeUnlock, Payload: make([]byte, 300)},
		"unknown type":            {Type: 99},
		"hello twice":             {Type: TypeHello, Payload: []byte(`{"version":1}`)},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			c := e.startSession()
			c.send(f)
			c.closed()
			if e.rec.count("lock") != 1 {
				t.Fatalf("the session did not end cleanly: %v", e.rec.all())
			}
		})
	}
}

func TestConfigIsClampedAndDisplayChoiceChecked(t *testing.T) {
	e := newEnv(t)
	c := e.startSession()
	link := e.capture.last()
	c.send(JSONFrame(TypeConfig, map[string]any{"fps": 1000, "bitrate": 1, "max_edge": 99999, "evil": "x"}))
	waitFor(t, "config", func() bool { return len(link.sentOfType(TypeConfig)) == 2 }) // default + the request
	got := string(link.sentOfType(TypeConfig)[1].Payload)
	if !strings.Contains(got, `"fps":120`) || !strings.Contains(got, `"bitrate":200000`) || !strings.Contains(got, `"max_edge":7680`) || strings.Contains(got, "evil") {
		t.Fatalf("config not sanitised: %s", got)
	}
	c.send(JSONFrame(TypeSelectDisplay, map[string]any{"id": 555}))
	c.send(JSONFrame(TypeSelectDisplay, map[string]any{"id": 7}))
	waitFor(t, "display choice", func() bool { return len(link.sentOfType(TypeSelectDisplay)) >= 1 })
	time.Sleep(50 * time.Millisecond)
	sel := link.sentOfType(TypeSelectDisplay)
	if len(sel) != 1 || !strings.Contains(string(sel[0].Payload), "7") {
		t.Fatalf("an unknown display was passed on: %v", sel)
	}
}

func TestSilentControllerIsDropped(t *testing.T) {
	e := newEnv(t)
	e.run()
	e.enable()
	c := e.dial()
	c.hello()
	// never answer the pings
	end := time.After(3 * time.Second)
	for {
		select {
		case _, ok := <-c.in:
			if !ok {
				waitFor(t, "ended", func() bool { return e.rec.count("lock") == 1 })
				return
			}
		case <-end:
			t.Fatal("a silent controller was not dropped")
		}
	}
}

func TestNeverUncoversWhenLockingFails(t *testing.T) {
	e := newEnv(t)
	c := e.startSession()
	e.locker.err = errors.New("pmset failed")
	c.conn.Close()
	waitFor(t, "capture closed", func() bool { return e.rec.count("capture-close") == 1 })
	if e.rec.count("guard-stop") != 0 {
		t.Fatal("the guard uncovered an unlocked screen")
	}
	if !strings.Contains(e.m.Status().Problem, "covered") {
		t.Fatalf("no problem reported: %+v", e.m.Status())
	}
}

func TestSlowControllerGetsKeyFrameRequests(t *testing.T) {
	e := newEnv(t)
	c := e.startSession()
	link := e.capture.last()
	_ = c
	// the controller reads nothing; flood video until the queue is full
	big := make([]byte, 17+200_000)
	for i := 0; i < 400; i++ {
		link.frames <- Frame{Type: TypeVideo, Payload: big}
	}
	waitFor(t, "key frame requested", func() bool { return len(link.sentOfType(TypeKeyframe)) >= 2 })
}

func TestStartFailureRejectsTheController(t *testing.T) {
	e := newEnv(t)
	e.guard.startErr = errors.New("no overlay")
	e.run()
	e.enable()
	c := e.dial()
	c.hello()
	if r := c.closed(); !strings.Contains(r, "cover the screen") {
		t.Fatalf("reason %q", r)
	}
	if e.rec.count("capture-start") != 0 {
		t.Fatal("capture started without the guard")
	}
	e2 := newEnv(t)
	e2.pre = nil
	e2.run()
	e2.enable()
	e2.pre = func() error { return errors.New("screen lock is not immediate") }
	c2 := e2.dial()
	c2.hello()
	if r := c2.closed(); !strings.Contains(r, "not ready") {
		t.Fatalf("reason %q", r)
	}
	if e2.rec.count("guard-start") != 0 {
		t.Fatal("the guard started although the Mac cannot lock")
	}
}

func TestFrameCodecRoundTrip(t *testing.T) {
	f := Frame{Type: TypeInput, Payload: []byte{1, 2, 3}}
	b := f.Encode()
	if b[0] != TypeInput || binary.BigEndian.Uint32(b[1:5]) != 3 {
		t.Fatalf("bad encoding %v", b)
	}
	got, err := ReadFrame(bytes.NewReader(b), func(byte) int { return 10 })
	if err != nil || got.Type != TypeInput || !bytes.Equal(got.Payload, []byte{1, 2, 3}) {
		t.Fatalf("round trip failed: %v %v", got, err)
	}
	if _, err := ReadFrame(bytes.NewReader(b), func(byte) int { return 2 }); !errors.Is(err, errFrameTooLarge) {
		t.Fatalf("oversized frame accepted: %v", err)
	}
	if _, err := ReadFrame(bytes.NewReader(b), func(byte) int { return -1 }); err == nil {
		t.Fatal("a type that is not allowed was accepted")
	}
}

func (g *fakeGuard) Closing() <-chan struct{} { return g.closing }

func TestLogoutDuringCaptureLaunchDoesNotReplayVirtual(t *testing.T) {
	e := newEnv(t)
	result := make(chan *fakeLink, 1)
	e.m.d.Capture = recoveryCapture{e.capture, func(ctx context.Context) (CaptureLink, error) {
		link, err := e.capture.Start(ctx)
		result <- link.(*fakeLink)
		e.guard.events <- macremote.Event{Kind: "closed", Detail: "guard exited"}
		return link, err
	}}
	c := e.startSession()
	c.send(JSONFrame(TypeVirtualDisplay, map[string]int{"w": 1920, "h": 1080, "scale": 100}))
	old := e.capture.last()
	waitFor(t, "first virtual request", func() bool { return len(old.sentOfType(TypeVirtualDisplay)) != 0 })
	old.kill()
	if why := c.closed(); why != "the guard exited" {
		t.Fatal(why)
	}
	select {
	case next := <-result:
		if len(next.sentOfType(TypeVirtualDisplay)) != 0 {
			t.Fatal("replayed virtual display during logout")
		}
	default:
		t.Fatal("missing replacement")
	}
}

func TestGuardLockCancelsLaunchBeforeClosedEvent(t *testing.T) {
	e := newEnv(t)
	e.guard.closing = make(chan struct{})
	e.m.d.Capture = recoveryCapture{e.capture, func(ctx context.Context) (CaptureLink, error) {
		close(e.guard.closing)
		<-ctx.Done()
		e.rec.add("cancelled")
		return nil, ctx.Err()
	}}
	c := e.startSession()
	e.capture.last().kill()
	waitFor(t, "launch cancelled", func() bool { return e.rec.count("cancelled") == 1 })
	e.guard.events <- macremote.Event{Kind: "closed", Detail: "guard exited"}
	if why := c.closed(); why != "the guard exited" {
		t.Fatal(why)
	}
}

func TestHeartbeatDuringCaptureRecovery(t *testing.T) {
	e := newEnv(t)
	e.m.d.SilenceTimeout = 200 * time.Millisecond
	resume := make(chan struct{})
	e.m.d.Capture = recoveryCapture{e.capture, func(ctx context.Context) (CaptureLink, error) {
		e.rec.add("waiting")
		select {
		case <-resume:
			return e.capture.Start(ctx)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	c := e.startSession()
	e.capture.last().kill()
	waitFor(t, "launch waiting", func() bool { return e.rec.count("waiting") == 1 })
	for i := 0; i < 10; i++ {
		c.send(Frame{Type: TypePing})
		c.next(TypePong)
		time.Sleep(30 * time.Millisecond)
	}
	close(resume)
	c.next(TypeDisplays)
	if e.rec.count("lock") != 0 {
		t.Fatal("live session was locked")
	}
}

func TestRecoveryWaitsForDisplaysAndRechecksOwner(t *testing.T) {
	for _, switched := range []bool{false, true} {
		e := newEnv(t)
		var uid atomic.Int64
		uid.Store(501)
		e.m.d.ConsoleUID = func() (int, error) { return int(uid.Load()), nil }
		next := &fakeLink{rec: e.rec, frames: make(chan Frame, 4)}
		e.m.d.Capture = recoveryCapture{e.capture, func(ctx context.Context) (CaptureLink, error) {
			next.frames <- JSONFrame(TypeDisplays, map[string]any{"displays": []any{}})
			e.rec.add("pending")
			return next, nil
		}}
		c := e.startSession()
		old := e.capture.last()
		c.send(JSONFrame(TypeVirtualDisplay, map[string]int{"w": 1920, "h": 1080, "scale": 100}))
		waitFor(t, "initial virtual request", func() bool { return len(old.sentOfType(TypeVirtualDisplay)) > 0 })
		old.kill()
		waitFor(t, "replacement pending", func() bool { return e.rec.count("pending") == 1 })
		c.send(Frame{Type: TypePing})
		c.next(TypePong)
		if len(next.sentOfType(TypeVirtualDisplay)) != 0 {
			t.Fatal("replay before display list")
		}
		next.mu.Lock()
		if switched {
			uid.Store(502)
		}
		next.frames <- JSONFrame(TypeDisplays, map[string]any{"displays": []map[string]int{{"id": 1, "w": 1280, "h": 720}}})
		next.mu.Unlock()
		if switched {
			if why := c.closed(); why != "another user is using this Mac" {
				t.Fatal(why)
			}
			if len(next.sentOfType(TypeVirtualDisplay)) != 0 {
				t.Fatal("replayed into a different user session")
			}
		} else {
			c.next(TypeDisplays)
			if len(next.sentOfType(TypeVirtualDisplay)) != 1 {
				t.Fatal("missing or duplicate replay")
			}
			next.kill()
			c.closed()
		}
	}
}
