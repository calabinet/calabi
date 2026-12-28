package session

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/macremote"
)

// warmGuardFake can be started ahead of time, like the real guard controller.
type warmGuardFake struct {
	*fakeGuard
	prepare func(context.Context) error
	ready   atomic.Bool
}

func (g *warmGuardFake) Prepare(ctx context.Context) error {
	g.rec.add("guard-prepare")
	if g.prepare != nil {
		if err := g.prepare(ctx); err != nil {
			return err
		}
	}
	g.ready.Store(true)
	g.rec.add("guard-ready")
	return nil
}
func (g *warmGuardFake) Prepared() bool { return g.ready.Load() }
func (g *warmGuardFake) Release()       { g.ready.Store(false); g.rec.add("guard-release") }

func warmEnv(t *testing.T, prepare func(context.Context) error) (*loginEnv, *atomic.Pointer[warmGuardFake]) {
	le := handoverEnv(t)
	last := &atomic.Pointer[warmGuardFake]{}
	le.m.d.NewGuard = func(time.Duration) Guard {
		g := &warmGuardFake{fakeGuard: le.guard, prepare: prepare}
		last.Store(g)
		return g
	}
	return le, last
}

// The guard comes up while the checks run, and covers the screen only once they passed.
func TestHandoverStartsTheGuardDuringTheChecks(t *testing.T) {
	le, _ := warmEnv(t, nil)
	le.pre = func() error {
		waitFor(t, "guard ready during the checks", func() bool { return le.rec.count("guard-ready") == 1 })
		time.Sleep(50 * time.Millisecond)
		if le.rec.count("guard-start") != 0 {
			t.Error("covered before the checks passed")
		}
		le.rec.add("checks-passed")
		return nil
	}
	c := le.dial()
	c.hello()
	diag := readHandover(t, c.next(TypeReady))
	if le.rec.index("guard-start") < le.rec.index("checks-passed") || le.rec.count("guard-prepare") != 1 || le.rec.count("guard-release") != 0 {
		t.Fatal(le.rec.all())
	}
	if diag.MS["guard_ahead"] < 40 {
		t.Fatalf("guard_ahead %d", diag.MS["guard_ahead"])
	}
}

// A refused hand-over lets the waiting guard go, without covering anything.
func TestHandoverReleasesTheGuardWhenTheChecksFail(t *testing.T) {
	le, _ := warmEnv(t, nil)
	le.pre = func() error {
		waitFor(t, "guard ready", func() bool { return le.rec.count("guard-ready") == 1 })
		return &NotReadyError{Code: "permissions", Missing: []string{"screen-recording"}, Msg: "missing"}
	}
	c := le.dial()
	c.hello()
	c.next(TypeReject)
	waitFor(t, "released", func() bool { return le.rec.count("guard-release") == 1 })
	if le.rec.count("guard-start") != 0 || le.capture.count() != 0 {
		t.Fatal(le.rec.all())
	}
}

// A launch that fails because the session is not there yet is tried again meanwhile.
func TestHandoverRetriesTheEarlyGuard(t *testing.T) {
	var tries atomic.Int32
	le, _ := warmEnv(t, func(context.Context) error {
		if tries.Add(1) == 1 {
			return errors.New("no such domain")
		}
		return nil
	})
	le.pre = func() error {
		waitFor(t, "second attempt", func() bool { return le.rec.count("guard-ready") == 1 })
		return nil
	}
	c := le.dial()
	c.hello()
	c.next(TypeReady)
	if tries.Load() != 2 || le.rec.count("guard-start") != 1 {
		t.Fatal(le.rec.all())
	}
}

// A waiting guard that died is replaced instead of failing the hand-over.
func TestHandoverReplacesAnEarlyGuardThatLeft(t *testing.T) {
	le, last := warmEnv(t, nil)
	le.pre = func() error {
		waitFor(t, "guard ready", func() bool { return le.rec.count("guard-ready") == 1 })
		last.Load().ready.Store(false)
		return nil
	}
	c := le.dial()
	c.hello()
	diag := readHandover(t, c.next(TypeReady))
	if _, ok := diag.MS["guard_ahead"]; ok || le.rec.count("guard-start") != 1 {
		t.Fatalf("%+v %v", diag, le.rec.all())
	}
}

func TestOrdinarySessionDoesNotStartTheGuardEarly(t *testing.T) {
	e := newEnv(t)
	e.m.d.NewGuard = func(time.Duration) Guard { return &warmGuardFake{fakeGuard: e.guard} }
	e.startSession()
	if e.rec.count("guard-prepare") != 0 || e.rec.count("guard-start") != 1 {
		t.Fatal(e.rec.all())
	}
}

// Asked again in the same hand-over, the screen lock setting that was right is not read again;
// one that gave no answer is.
func TestHandoverReadsTheScreenLockOnce(t *testing.T) {
	locks := 0
	lockErr := error(context.DeadlineExceeded)
	checker := &fakeChecker{err: errors.New("the permission check did not connect in time")}
	rd := Readiness{ScreenLock: func() error { locks++; return lockErr }, Permissions: checker}
	trace := &handoverTrace{ms: map[string]int64{}}
	_ = rd.check(context.Background(), trace)
	lockErr = nil
	_ = rd.check(context.Background(), trace)
	checker.p, checker.err = granted(), nil
	if err := rd.check(context.Background(), trace); err != nil {
		t.Fatal(err)
	}
	if locks != 2 || checker.calls != 2 {
		t.Fatalf("screen lock read %d times, permissions asked %d times", locks, checker.calls)
	}
	if err := rd.Check(context.Background()); err != nil || locks != 3 {
		t.Fatalf("an ordinary session must read it: %v, %d", err, locks)
	}
}

// During a hand-over the permission check waits on one launch until the hand-over's own deadline.
func TestHandoverPermissionCheckWaitsOnOneLaunch(t *testing.T) {
	ln := newPipeListener()
	agent := &fakeAgent{ln: ln, asked: make(chan string, 1),
		reply: `{"accessibility":true,"input_monitoring":true,"post_event":true,"screen_recording":true}`}
	starts := 0
	c := &SocketChecker{Listen: func() (net.Listener, error) { return ln, nil }, Launcher: startFunc(func(ctx context.Context) error {
		starts++
		time.AfterFunc(200*time.Millisecond, func() { _ = agent.Start(ctx) })
		return nil
	})}
	m := NewManager(Deps{Readiness: &Readiness{Permissions: c}})
	trace := &handoverTrace{ctx: context.Background(), by: time.Now().Add(2 * time.Second), ms: map[string]int64{}}
	if err := m.timedPreflight(trace); err != nil || starts != 1 {
		t.Fatalf("%v after %d launches", err, starts)
	}
	// The deadline and the end of the session both end the wait.
	c.Launcher = startFunc(func(context.Context) error { return nil })
	for _, by := range []time.Duration{100 * time.Millisecond, time.Minute} {
		c.Listen = func() (net.Listener, error) { return newPipeListener(), nil }
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(300*time.Millisecond, cancel)
		began := time.Now()
		err := m.timedPreflight(&handoverTrace{ctx: ctx, by: began.Add(by), ms: map[string]int64{}})
		if err == nil || time.Since(began) > 2*time.Second {
			t.Fatalf("%v after %v", err, time.Since(began))
		}
		cancel()
	}
}

type startFunc func(context.Context) error

func (f startFunc) Start(ctx context.Context) error { return f(ctx) }

// The launch command can return seconds after the process connected (real Mac, 2026-12-26).
func TestCaptureAndCheckDoNotWaitForTheLaunchCommand(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ln := newPipeListener()
	slow := func(connect func()) startFunc {
		return func(ctx context.Context) error { connect(); <-ctx.Done(); return ctx.Err() }
	}
	began := time.Now()
	c := &SocketCapture{Listen: func() (net.Listener, error) { return ln, nil }, Launcher: slow(func() {
		server, _ := net.Pipe()
		ln.ch <- server
	})}
	link, err := c.StartPatiently(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ms := link.(*socketLink).StartupMillis()
	if _, ok := ms["capture_connect"]; !ok {
		t.Fatalf("no timings: %v", ms)
	}
	link.(*socketLink).conn.Close()

	ln2 := newPipeListener()
	agent := &fakeAgent{ln: ln2, asked: make(chan string, 1),
		reply: `{"accessibility":true,"input_monitoring":true,"post_event":true,"screen_recording":true}`}
	check := &SocketChecker{Listen: func() (net.Listener, error) { return ln2, nil }, Launcher: slow(func() { _ = agent.Start(ctx) })}
	if _, err := check.CheckStarting(ctx); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("waited %v for the launch commands", took)
	}
}

// During a hand-over the capture process is waited for beyond the ordinary limit, on one launch.
func TestPatientCaptureOutlastsTheOrdinaryLimit(t *testing.T) {
	for _, patient := range []bool{false, true} {
		ln := newPipeListener()
		starts := 0
		c := &SocketCapture{ConnectTimeout: 50 * time.Millisecond, Listen: func() (net.Listener, error) { return ln, nil },
			Launcher: startFunc(func(context.Context) error {
				starts++
				time.AfterFunc(300*time.Millisecond, func() { server, _ := net.Pipe(); ln.ch <- server })
				return nil
			})}
		start := c.Start
		if patient {
			start = c.StartPatiently
		}
		link, err := start(context.Background())
		if (err == nil) != patient || starts != 1 {
			t.Fatalf("patient %v: %v after %d launches", patient, err, starts)
		}
		if link != nil {
			link.(*socketLink).conn.Close()
		}
	}
}

type timedPeer struct{ err error }

func (p timedPeer) Check(net.Conn) error { return p.err }
func (p timedPeer) CheckTimed(net.Conn) (macremote.PeerTimes, error) {
	time.Sleep(20 * time.Millisecond)
	return macremote.PeerTimes{Signature: 15 * time.Millisecond, Known: macremote.KnownHit}, p.err
}

// The permission check reports where its time went, with the signature apart.
func TestPermissionCheckReportsItsStages(t *testing.T) {
	ln := newPipeListener()
	agent := &fakeAgent{ln: ln, asked: make(chan string, 1),
		reply: `{"accessibility":true,"input_monitoring":true,"post_event":true,"screen_recording":true}`}
	c := &SocketChecker{Listen: func() (net.Listener, error) { return ln, nil }, Launcher: agent, Peer: timedPeer{}}
	trace := &handoverTrace{ms: map[string]int64{}}
	if err := (&Readiness{Permissions: c}).check(context.Background(), trace); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"check_connect", "check_verify", "check_answer"} {
		if _, ok := trace.ms[k]; !ok {
			t.Errorf("missing %s: %v", k, trace.ms)
		}
	}
	if trace.ms["check_signature"] != 15 || trace.ms["check_verify"] < 15 || trace.ms["check_known"] != 1 {
		t.Errorf("signature not told apart: %v", trace.ms)
	}
}

// startingFake is a permission check that needs a moment and notices when it is given up.
type startingFake struct {
	fakeChecker
	begun, gone chan struct{}
	answer      chan Permissions
}

func newStartingFake() *startingFake {
	return &startingFake{begun: make(chan struct{}), gone: make(chan struct{}), answer: make(chan Permissions, 1)}
}

func (f *startingFake) CheckStarting(ctx context.Context) (Permissions, error) {
	close(f.begun)
	select {
	case p := <-f.answer:
		return p, nil
	case <-ctx.Done():
		close(f.gone)
		return UnknownPermissions(), ctx.Err()
	}
}

// In a hand-over the permissions are asked for while the screen lock setting is still read. Both
// must still be right, and a wrong lock setting is what gets reported.
func TestHandoverAsksForPermissionsWhileReadingTheScreenLock(t *testing.T) {
	missing := granted()
	missing.ScreenRecording = PermMissing
	lockWrong := errors.New("no password after sleep")
	for name, tc := range map[string]struct {
		lock error
		p    Permissions
		want string
	}{
		"both right":         {nil, granted(), "ok"},
		"lock wrong":         {lockWrong, granted(), "screen-lock"},
		"lock not answered":  {context.DeadlineExceeded, granted(), "lock-timeout"},
		"permission missing": {nil, missing, "missing"},
		"both wrong":         {lockWrong, missing, "screen-lock"},
	} {
		f := newStartingFake()
		rd := Readiness{Permissions: f, ScreenLock: func() error {
			select {
			case <-f.begun:
			case <-time.After(2 * time.Second):
				t.Errorf("%s: the permissions were not asked for meanwhile", name)
			}
			f.answer <- tc.p
			return tc.lock
		}}
		trace := &handoverTrace{ms: map[string]int64{}}
		err := trace.checkOnce(func() error { return rd.check(context.Background(), trace) })
		if got := preflightResult(err); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
}

func TestRefusedByTheScreenLockGivesUpThePermissionCheck(t *testing.T) {
	f := newStartingFake()
	rd := Readiness{Permissions: f, ScreenLock: func() error { <-f.begun; return errors.New("no password after sleep") }}
	if err := rd.check(context.Background(), &handoverTrace{ms: map[string]int64{}}); err == nil {
		t.Fatal("let through")
	}
	select {
	case <-f.gone:
	case <-time.After(2 * time.Second):
		t.Fatal("the permission check still runs")
	}
}
