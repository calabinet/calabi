package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/macremote"
)

// The daemon's blackout: the login window draws above any window,
// so while the Mac sits at the login window for a remote login, and through the hand-over to the
// desktop, the physical displays are held black (gamma) until the next session's guard is up.

func withBlackout(le *loginEnv, err error) {
	le.m.d.Display = &fakeDisplay{rec: le.rec}
	le.m.d.Blackout = func() (func(), error) {
		if err != nil {
			return nil, err
		}
		le.rec.add("blackout-on")
		return func() { le.rec.add("blackout-off") }, nil
	}
}

func drain(conn net.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 64)
	for {
		if _, err := conn.Read(buf); err != nil {
			return
		}
	}
}

func loginReady(t *testing.T, le *loginEnv) net.Conn {
	t.Helper()
	if err := le.m.EnableLogin(context.Background()); err != nil {
		t.Fatal(err)
	}
	le.uid.Store(0)
	conn, v, typ := le.dialLogin()
	if typ != TypeReady || v["mode"] != "login" {
		t.Fatalf("no login window session: type %d %v", typ, v)
	}
	return conn
}

// Black before the display is woken: waking first would show the login window for a moment.
func TestLoginWindowIsBlackedOutBeforeTheDisplayWakes(t *testing.T) {
	le := newLoginEnv(t)
	withBlackout(le, nil)
	loginReady(t, le)
	on, wake := le.rec.index("blackout-on"), le.rec.index("display-wake")
	if on < 0 || wake < 0 || on > wake {
		t.Fatalf("the displays must be black before the display is woken: %v", le.rec.all())
	}
}

// The controller leaves without logging in: the login window gets its colours back.
func TestBlackoutEndsWhenTheLoginBridgeEndsWithoutALogin(t *testing.T) {
	le := newLoginEnv(t)
	withBlackout(le, nil)
	conn := loginReady(t, le)
	conn.Close()
	waitFor(t, "given back", func() bool { return le.rec.count("blackout-off") == 1 })
	if le.rec.count("blackout-on") != 1 {
		t.Fatalf("blacked out more than once: %v", le.rec.all())
	}
}

// A login went in: the black stays through the hand-over and goes only once the next session's
// guard covers the screen, and only after it is up.
func TestBlackoutLastsThroughTheHandoverUntilTheGuardIsUp(t *testing.T) {
	le := newLoginEnv(t)
	withBlackout(le, nil)
	le.m.d.SuppressFor = 5 * time.Second
	conn := loginReady(t, le)
	le.watch.ch <- LoginEvent{Kind: "commit"}
	drain(conn)
	waitFor(t, "held down", func() bool { return le.rec.count("lock") >= 2 })
	time.Sleep(50 * time.Millisecond)
	if le.rec.count("blackout-off") != 0 {
		t.Fatalf("the black was given back during the hand-over: %v", le.rec.all())
	}
	le.uid.Store(501)
	c := le.dial()
	c.hello()
	c.next(TypeReady)
	waitFor(t, "given back", func() bool { return le.rec.count("blackout-off") == 1 })
	if g, off := le.rec.index("guard-start"), le.rec.index("blackout-off"); g < 0 || off < g {
		t.Fatalf("the black must be given back only after the guard is up: %v", le.rec.all())
	}
	if le.rec.count("blackout-on") != 1 {
		t.Fatalf("blacked out more than once: %v", le.rec.all())
	}
}

// A wrong password: the login window must show its error, so the black goes with the hold-down.
func TestBlackoutEndsWhenTheLoginFails(t *testing.T) {
	le := newLoginEnv(t)
	withBlackout(le, nil)
	le.m.d.SuppressFor = 10 * time.Second
	conn := loginReady(t, le)
	le.watch.ch <- LoginEvent{Kind: "commit"}
	drain(conn)
	waitFor(t, "held down", func() bool { return le.rec.count("lock") >= 2 })
	le.watch.ch <- LoginEvent{Kind: "failed"}
	waitFor(t, "given back", func() bool { return le.rec.count("blackout-off") == 1 })
}

// Nobody comes for the desktop: the black ends with the hand-over's time limit.
func TestBlackoutEndsWithTheHandoverTimeLimit(t *testing.T) {
	le := newLoginEnv(t)
	withBlackout(le, nil)
	conn := loginReady(t, le) // SuppressFor is 300 ms in this environment
	le.watch.ch <- LoginEvent{Kind: "commit"}
	drain(conn)
	waitFor(t, "given back", func() bool { return le.rec.count("blackout-off") == 1 })
	if le.rec.count("blackout-on") != 1 {
		t.Fatalf("blacked out more than once: %v", le.rec.all())
	}
}

// Somebody else logs in at the Mac itself: their screen is not held black.
func TestAnotherUsersLoginGivesTheBlackBack(t *testing.T) {
	le := newLoginEnv(t)
	withBlackout(le, nil)
	le.m.d.SuppressFor = 10 * time.Second
	conn := loginReady(t, le)
	le.uid.Store(502)
	le.watch.ch <- LoginEvent{Kind: "user", UID: 502}
	drain(conn)
	waitFor(t, "given back", func() bool { return le.rec.count("blackout-off") == 1 })
}

// Switching remote control off gives the displays back at once.
func TestSwitchingOffGivesTheBlackBack(t *testing.T) {
	le := newLoginEnv(t)
	withBlackout(le, nil)
	le.m.d.SuppressFor = 10 * time.Second
	conn := loginReady(t, le)
	le.watch.ch <- LoginEvent{Kind: "commit"}
	drain(conn)
	waitFor(t, "held down", func() bool { return le.rec.count("lock") >= 2 })
	if err := le.m.Disable(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "given back", func() bool { return le.rec.count("blackout-off") == 1 })
}

// The blackout helper could not start: the remote login still works (the screen is what it was).
func TestBlackoutTroubleDoesNotStopTheLogin(t *testing.T) {
	le := newLoginEnv(t)
	withBlackout(le, errors.New("no helper"))
	conn := loginReady(t, le)
	conn.Close()
	waitFor(t, "ended", func() bool { return le.m.Status().LastEnd != "" })
	if le.rec.count("blackout-off") != 0 {
		t.Fatal("gave back a black that was never taken")
	}
}

// A normal session (somebody logged in) leaves the black to its guard: the daemon takes none.
func TestNormalSessionTakesNoDaemonBlackout(t *testing.T) {
	le := newLoginEnv(t)
	withBlackout(le, nil)
	c := le.dial()
	c.hello()
	c.next(TypeReady)
	if le.rec.count("blackout-on") != 0 {
		t.Fatalf("the daemon blacked out a logged-in Mac: %v", le.rec.all())
	}
}

// The end of a session: the real screens come back from mirroring before the lock and the guard
// has to cover each again, so the displays are black from before that until after the guard
// has let go of a locked screen.
func TestSessionEndIsBlackedOutUntilTheScreenIsLockedAndUncovered(t *testing.T) {
	e := newEnv(t)
	e.m.d.Blackout = func() (func(), error) {
		e.rec.add("blackout-on")
		return func() { e.rec.add("blackout-off") }, nil
	}
	c := e.startSession()
	if e.rec.count("blackout-on") != 0 {
		t.Fatalf("blacked out while the session runs: %v", e.rec.all())
	}
	c.conn.Close()
	waitFor(t, "given back", func() bool { return e.rec.count("blackout-off") == 1 })
	on, lock, stop, off := e.rec.index("blackout-on"), e.rec.index("lock"), e.rec.index("guard-stop"), e.rec.index("blackout-off")
	if on < 0 || lock < 0 || stop < 0 || on > lock || off < stop {
		t.Fatalf("the black must cover the lock and the uncovering: %v", e.rec.all())
	}
}

// A failed blackout does not stop the session from ending properly.
func TestSessionEndWithoutBlackoutStillLocks(t *testing.T) {
	e := newEnv(t)
	e.m.d.Blackout = func() (func(), error) { return nil, errors.New("no gamma") }
	c := e.startSession()
	c.conn.Close()
	waitFor(t, "uncovered", func() bool { return e.rec.count("guard-stop") == 1 })
	if e.rec.count("lock") != 1 {
		t.Fatalf("not locked: %v", e.rec.all())
	}
}

// The guard was lost: it is not there to cover anything, so the ending does not black out
// (the controller has locked already).
func TestLostGuardEndingDoesNotBlackOut(t *testing.T) {
	e := newEnv(t)
	e.m.d.Blackout = func() (func(), error) {
		e.rec.add("blackout-on")
		return func() { e.rec.add("blackout-off") }, nil
	}
	c := e.startSession()
	e.guard.events <- macremote.Event{Kind: "fail", Detail: "no tap"}
	c.closed()
	if e.rec.count("blackout-on") != 0 {
		t.Fatalf("blacked out without a guard: %v", e.rec.all())
	}
}

// The session after a login at the login window: the user's session starts no new agents for
// a while, so the guard gets the hand-over wait; an ordinary session keeps the short default.
func TestHandoverGivesTheGuardLongerToComeUp(t *testing.T) {
	le := newLoginEnv(t)
	withBlackout(le, nil)
	le.m.d.SuppressFor = 25 * time.Second
	le.m.d.HandoverWait = 20 * time.Second
	conn := loginReady(t, le)
	le.watch.ch <- LoginEvent{Kind: "commit"}
	drain(conn)
	waitFor(t, "held down", func() bool { return le.rec.count("lock") >= 2 })
	le.uid.Store(501)
	c := le.dial()
	c.hello()
	c.next(TypeReady)
	if got := time.Duration(le.helloWait.Load()); got < 15*time.Second || got > 20*time.Second {
		t.Fatalf("hand-over guard wait %v, want what is left of 20s", got)
	}
	c.conn.Close()
	waitFor(t, "idle", func() bool { return le.m.Status().State == "listening" })

	c = le.dial()
	c.hello()
	var ordinary map[string]any
	if err := json.Unmarshal(c.next(TypeReady).Payload, &ordinary); err != nil || ordinary["handover_ms"] != nil {
		t.Fatalf("unexpected ordinary diagnostics: %v %v", ordinary, err)
	}
	if got := le.helloWait.Load(); got != 0 {
		t.Fatalf("ordinary session guard wait %v, want the default", time.Duration(got))
	}
}

// The login window's ready frame carries the display arrangement for the controller to show only
// the main display; without it (or when it cannot be read) the login window still opens.
func TestLoginReadyCarriesTheDisplayLayout(t *testing.T) {
	le := newLoginEnv(t)
	le.m.d.LoginLayout = func() (json.RawMessage, error) {
		return json.RawMessage(`[{"main":true,"x":0,"y":0,"w":1440,"h":900,"pw":2880,"ph":1800}]`), nil
	}
	if err := le.m.EnableLogin(context.Background()); err != nil {
		t.Fatal(err)
	}
	le.uid.Store(0)
	conn, v, typ := le.dialLogin()
	defer conn.Close()
	screens, _ := v["screens"].([]any)
	if typ != TypeReady || len(screens) != 1 {
		t.Fatalf("ready %d %v", typ, v)
	}
}

func TestLoginOpensWithoutTheDisplayLayout(t *testing.T) {
	le := newLoginEnv(t)
	le.m.d.LoginLayout = func() (json.RawMessage, error) { return nil, errors.New("no helper") }
	conn := loginReady(t, le)
	defer conn.Close()
}

// handoverEnv logs in at the login window and leaves the hand-over running.
func handoverEnv(t *testing.T) *loginEnv {
	le := newLoginEnv(t)
	withBlackout(le, nil)
	le.m.d.SuppressFor = 10 * time.Second
	le.m.d.HandoverWait = 5 * time.Second
	conn := loginReady(t, le)
	le.watch.ch <- LoginEvent{Kind: "commit"}
	drain(conn)
	waitFor(t, "held down", func() bool { return le.rec.count("lock") >= 2 })
	le.uid.Store(501)
	return le
}

// Right after the login the permission check (an agent in the user's session) does not come up
// yet: during the hand-over it is asked again instead of turning the controller away.
func TestHandoverRetriesAPermissionCheckThatDidNotAnswer(t *testing.T) {
	le := handoverEnv(t)
	var calls atomic.Int32
	le.pre = func() error {
		if calls.Add(1) < 3 {
			return &NotReadyError{Code: "permissions", Msg: "could not check the permissions: the permission check did not connect in time"}
		}
		return nil
	}
	c := le.dial()
	c.hello()
	diag := readHandover(t, c.next(TypeReady))
	if diag.Preflight != 3 || diag.MS["preflight"] < 1900 || len(diag.Rounds) != 3 ||
		diag.Rounds[0].Result != "connect-timeout" || diag.Rounds[1].Result != "connect-timeout" || diag.Rounds[2].Result != "ok" {
		t.Fatalf("missing preflight retries: %+v", diag)
	}
	if calls.Load() != 3 {
		t.Fatalf("permission check asked %d times", calls.Load())
	}
}

// The screen lock setting can be slow to read right after the login: asked again as well.
func TestHandoverRetriesAScreenLockCheckThatDidNotAnswer(t *testing.T) {
	le := handoverEnv(t)
	var calls atomic.Int32
	le.pre = func() error {
		if calls.Add(1) < 2 {
			return Readiness{ScreenLock: func() error {
				return fmt.Errorf("sysadminctl -screenLock status: %w", context.DeadlineExceeded)
			}}.Check(context.Background())
		}
		return nil
	}
	c := le.dial()
	c.hello()
	diag := readHandover(t, c.next(TypeReady))
	if len(diag.Rounds) != 2 || diag.Rounds[0].Result != "lock-timeout" || diag.Rounds[1].Result != "ok" {
		t.Fatalf("bad screen lock trace: %+v", diag)
	}
	if calls.Load() != 2 {
		t.Fatalf("screen lock check asked %d times", calls.Load())
	}
}

// A permission that is really missing is not waited for.
func TestHandoverDoesNotRetryAMissingPermission(t *testing.T) {
	le := handoverEnv(t)
	var calls atomic.Int32
	le.pre = func() error {
		calls.Add(1)
		return &NotReadyError{Code: "permissions", Missing: []string{"screen-recording"}, Msg: "missing permission: screen-recording"}
	}
	c := le.dial()
	c.hello()
	diag := readHandover(t, c.next(TypeReject))
	if diag.Preflight != 1 || diag.Capture != 0 || len(diag.Rounds) != 1 || diag.Rounds[0].Result != "missing" {
		t.Fatalf("bad refusal: %+v", diag)
	}
	if calls.Load() != 1 {
		t.Fatalf("permission check asked %d times", calls.Load())
	}
}

// An ordinary session is turned away at once when the permission check does not answer.
func TestOrdinarySessionDoesNotRetryThePermissionCheck(t *testing.T) {
	e := newEnv(t)
	var calls atomic.Int32
	e.pre = nil
	e.enable()
	e.pre = func() error {
		calls.Add(1)
		return &NotReadyError{Code: "permissions", Msg: "could not check the permissions"}
	}
	c := e.dial()
	c.hello()
	c.next(TypeReject)
	if calls.Load() != 1 {
		t.Fatalf("permission check asked %d times", calls.Load())
	}
}

// The capture process is an agent in the user's session too: during the hand-over a late one is
// started again rather than ending the session.
func TestHandoverRetriesACaptureProcessThatDidNotConnect(t *testing.T) {
	le := handoverEnv(t)
	le.capture.failFirst.Store(2)
	c := le.dial()
	c.hello()
	diag := readHandover(t, c.next(TypeReady))
	if diag.Capture != 3 || diag.MS["capture"] < 1900 {
		t.Fatalf("missing capture retries: %+v", diag)
	}
	if le.rec.count("capture-late") != 2 || le.rec.count("capture-start") != 1 {
		t.Fatalf("capture starts: %v", le.rec.all())
	}
}

// An ordinary session ends when the capture process does not come up.
func TestOrdinarySessionDoesNotRetryTheCaptureProcess(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.capture.failFirst.Store(1)
	c := e.dial()
	c.hello()
	c.closed()
	if e.rec.count("capture-late") != 1 || e.rec.count("capture-start") != 0 {
		t.Fatalf("capture starts: %v", e.rec.all())
	}
}

// The end of a session lets go of the guard and the black only once the lock screen is up: the
// lock comes a moment after it is asked for, and the desktop showed in between (real Mac,
// 2026-12-16).
func TestSessionEndWaitsForTheLockScreenBeforeUncovering(t *testing.T) {
	e := newEnv(t)
	e.m.d.LockScreenWait = 5 * time.Second
	e.m.d.Blackout = func() (func(), error) {
		e.rec.add("blackout-on")
		return func() { e.rec.add("blackout-off") }, nil
	}
	e.locker.onLock = func() {
		go func() {
			time.Sleep(300 * time.Millisecond)
			e.rec.add("lock-screen-up")
			e.guard.events <- macremote.Event{Kind: "blackout", Detail: "on"}
		}()
	}
	c := e.startSession()
	c.conn.Close()
	waitFor(t, "given back", func() bool { return e.rec.count("blackout-off") == 1 })
	up, stop, off := e.rec.index("lock-screen-up"), e.rec.index("guard-stop"), e.rec.index("blackout-off")
	if up < 0 || stop < up || off < up {
		t.Fatalf("uncovered before the lock screen was up: %v", e.rec.all())
	}
}

// A lock screen that never reports does not keep the session from ending.
func TestSessionEndGivesUpWaitingForTheLockScreen(t *testing.T) {
	e := newEnv(t)
	e.m.d.LockScreenWait = 200 * time.Millisecond
	c := e.startSession()
	start := time.Now()
	c.conn.Close()
	waitFor(t, "uncovered", func() bool { return e.rec.count("guard-stop") == 1 })
	if took := time.Since(start); took < 150*time.Millisecond {
		t.Fatalf("did not wait for the lock screen: %v", took)
	}
}

// The system calls the session locked at once but the display goes dark only about a second later;
// the blackout is held past the end of the session so the desktop does not show in between.
func TestSessionEndHoldsTheBlackoutUntilTheDisplaySleeps(t *testing.T) {
	e := newEnv(t)
	e.m.d.EndBlackoutHold = 400 * time.Millisecond
	e.m.d.Blackout = func() (func(), error) {
		e.rec.add("blackout-on")
		return func() { e.rec.add("blackout-off") }, nil
	}
	c := e.startSession()
	c.conn.Close()
	waitFor(t, "uncovered", func() bool { return e.rec.count("guard-stop") == 1 })
	uncovered := time.Now()
	waitFor(t, "given back", func() bool { return e.rec.count("blackout-off") == 1 })
	if held := time.Since(uncovered); held < 300*time.Millisecond {
		t.Fatalf("the blackout was let go %v after the guard, before the display could sleep", held)
	}
	if e.rec.index("blackout-off") < e.rec.index("lock") {
		t.Fatalf("let go before locking: %v", e.rec.all())
	}
}

// The guard is told the session is ending before the real screens come back from the mirror, so a
// frame that shows while they change is plain black (two icons showed, real Mac, 2026-12-16).
func TestGuardHearsTheEndBeforeTheScreensComeBack(t *testing.T) {
	e := newEnv(t)
	c := e.startSession()
	c.send(JSONFrame(TypeVirtualDisplay, map[string]int{"w": 1920, "h": 1080, "scale": 100}))
	link := e.capture.last()
	waitFor(t, "virtual display asked", func() bool { return len(link.sentOfType(TypeVirtualDisplay)) == 1 })
	c.conn.Close()
	waitFor(t, "screens asked back", func() bool { return e.rec.count("virtual-off") == 1 })
	link.frames <- JSONFrame(TypeDisplays, map[string]any{"virtual_active": false, "restored": true})
	waitFor(t, "ended", func() bool { return e.rec.count("guard-stop") == 1 })
	end, off := e.rec.index("guard-ending"), e.rec.index("virtual-off")
	if end < 0 || off < 0 || end > off {
		t.Fatalf("the guard was not told before the screens came back: %v", e.rec.all())
	}
}

// After the lock screen is reported (~0.2 s), the display takes about a second to actually sleep;
// keeping the pure-black guard overlay up for PostLockHold prevents a desktop flash if gamma is
// restored when the guard or capture process exits (real Mac, 2026-12-17).
func TestSessionEndKeepsGuardUpUntilDisplaySleeps(t *testing.T) {
	e := newEnv(t)
	e.m.d.LockScreenWait = 5 * time.Second
	e.m.d.PostLockHold = 250 * time.Millisecond
	var lockUpAt time.Time
	e.locker.onLock = func() {
		go func() {
			time.Sleep(50 * time.Millisecond)
			lockUpAt = time.Now()
			e.rec.add("lock-screen-up")
			e.guard.events <- macremote.Event{Kind: "blackout", Detail: "on"}
		}()
	}
	c := e.startSession()
	c.conn.Close()
	waitFor(t, "uncovered", func() bool { return e.rec.count("guard-stop") == 1 })
	if held := time.Since(lockUpAt); held < 200*time.Millisecond {
		t.Fatalf("guard stopped %v after lock screen (expected >= PostLockHold)", held)
	}
}

func TestExpiredHandoverCannotWakeOrStartCapture(t *testing.T) {
	le := handoverEnv(t)
	le.m.mu.Lock()
	le.m.suppressBy = time.Now().Add(-time.Second)
	le.m.mu.Unlock()
	c := le.dial()
	c.hello()
	c.next(TypeReject)
	if le.capture.count() != 0 || le.rec.count("guard-start") != 0 {
		t.Fatal("expired handover proceeded")
	}
}

func TestHandoverWaitsForInFlightSleepBeforeWake(t *testing.T) {
	le := newLoginEnv(t)
	withBlackout(le, nil)
	le.m.d.Display = &fakeDisplay{rec: le.rec}
	le.m.d.SuppressFor = 5 * time.Second
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	le.m.d.Locker = &fakeLocker{rec: le.rec, onLock: func() { <-release }}
	conn := loginReady(t, le)
	le.watch.ch <- LoginEvent{Kind: "commit"}
	drain(conn)
	waitFor(t, "sleep began", func() bool { return le.rec.count("lock") > 0 })
	if le.rec.index("login-wake-stopped") < 0 || le.rec.index("login-wake-stopped") > le.rec.index("lock") {
		t.Fatal(le.rec.all())
	}
	le.uid.Store(501)
	c := le.dial()
	c.hello()
	waitFor(t, "guard up", func() bool { return le.rec.count("guard-start") > 0 })
	if le.rec.count("blackout-off") != 0 || le.rec.count("login-wake") != 1 {
		t.Fatal(le.rec.all())
	}
	close(release)
	c.next(TypeReady)
	if le.rec.count("login-wake") != 2 || le.rec.count("blackout-off") != 1 {
		t.Fatal(le.rec.all())
	}
}

type handoverReport struct {
	Rounds    []preflightRound `json:"preflight_rounds"`
	MS        map[string]int64 `json:"handover_ms"`
	Preflight int              `json:"preflight_attempts"`
	Capture   int              `json:"capture_attempts"`
}

func readHandover(t *testing.T, f Frame) handoverReport {
	t.Helper()
	var v handoverReport
	if err := json.Unmarshal(f.Payload, &v); err != nil {
		t.Fatal(err)
	}
	keys := []string{"login_reconnect", "admission", "preflight"}
	if f.Type == TypeReady {
		keys = append(keys, "guard", "release", "wake_hold", "capture", "displays")
	}
	var sum int64
	for _, k := range keys {
		ms, ok := v.MS[k]
		if !ok || ms < 0 {
			t.Fatalf("missing or invalid %s: %+v", k, v)
		}
		sum += ms
	}
	if total, ok := v.MS["total"]; !ok || total < sum {
		t.Fatalf("bad total: %+v", v)
	}
	return v
}

func TestHandoverPreflightKeepsCheckBreakdown(t *testing.T) {
	checker := &fakeChecker{p: granted()}
	m := NewManager(Deps{Readiness: &Readiness{OSVersion: func() (string, error) { return "15.0", nil }, ScreenLock: func() error { return nil }, Permissions: checker}})
	trace := &handoverTrace{ms: map[string]int64{}}
	if err := trace.checkOnce(func() error { return m.timedPreflight(trace) }); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"os", "screen_lock", "permissions", "total"} {
		if _, ok := trace.rounds[0].MS[key]; !ok {
			t.Fatalf("missing round %s", key)
		}
		if key == "total" {
			continue
		}
		if _, ok := trace.ms[key]; !ok {
			t.Fatalf("missing %s", key)
		}
	}
	if checker.calls != 1 || checker.requests != 0 {
		t.Fatal("preflight ran extra checks")
	}
}
