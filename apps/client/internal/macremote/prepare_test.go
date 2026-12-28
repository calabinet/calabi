package macremote

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type nudgeLauncher struct {
	starts, nudges atomic.Int32
	onStart        func() error
	onNudge        func()
	hangNudge      bool
}

func (l *nudgeLauncher) Start(context.Context) error {
	l.starts.Add(1)
	if l.onStart != nil {
		return l.onStart()
	}
	return nil
}
func (l *nudgeLauncher) Nudge(ctx context.Context) error {
	l.nudges.Add(1)
	if l.hangNudge {
		<-ctx.Done()
		return ctx.Err()
	}
	if l.onNudge != nil {
		l.onNudge()
	}
	return errors.New("already running")
}

func shortNudges(t *testing.T) {
	every, limit, relaunch := nudgeEvery, launchCommandLimit, relaunchAfter
	nudgeEvery = 20 * time.Millisecond
	t.Cleanup(func() { nudgeEvery, launchCommandLimit, relaunchAfter = every, limit, relaunch })
}

func readCommand(t *testing.T, seen chan string, within time.Duration) string {
	t.Helper()
	select {
	case s := <-seen:
		return s
	case <-time.After(within):
		return ""
	}
}

// A prepared guard only waits: it is told nothing until Start, which then does not launch again.
func TestPreparedGuardIsArmedOnlyByStart(t *testing.T) {
	seen := make(chan string, 16)
	h := newHarness(t, guardBehaviour{seen: seen})
	var launches atomic.Int32
	launch := h.launch
	h.launch = func(l *pipeListener) { launches.Add(1); launch(l) }
	if err := h.ctl.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	if cmd := readCommand(t, seen, 200*time.Millisecond); cmd != "" || !h.ctl.Prepared() {
		t.Fatalf("a waiting guard was sent %q, state %s", cmd, h.ctl.State())
	}
	if err := h.ctl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if cmd := readCommand(t, seen, time.Second); cmd != CmdArm {
		t.Fatalf("first command %q", cmd)
	}
	if launches.Load() != 1 {
		t.Fatalf("launched %d times", launches.Load())
	}
	for _, k := range []string{"guard_listen", "guard_connect", "guard_verify", "guard_hello", "guard_arm"} {
		if _, ok := h.ctl.StartupMillis()[k]; !ok {
			t.Fatalf("missing %s", k)
		}
	}
	if err := h.ctl.Stop(); err != nil || h.locker.calls.Load() != 0 {
		t.Fatalf("stop: %v, locks %d", err, h.locker.calls.Load())
	}
}

// Letting a waiting guard go covers nothing, so it must not lock the Mac either.
func TestReleasedGuardIsNeitherArmedNorLocked(t *testing.T) {
	seen := make(chan string, 16)
	h := newHarness(t, guardBehaviour{seen: seen})
	if err := h.ctl.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.ctl.Release()
	h.ctl.Release()
	if h.ctl.State() != StateClosed || h.locker.calls.Load() != 0 {
		t.Fatalf("state %s, locks %d", h.ctl.State(), h.locker.calls.Load())
	}
	if cmd := readCommand(t, seen, 50*time.Millisecond); cmd != "" {
		t.Fatalf("sent %q", cmd)
	}
	select {
	case <-h.ln.closed:
	default:
		t.Fatal("the socket is still open")
	}
}

func TestPreparedGuardThatLeavesIsNoticed(t *testing.T) {
	h := newHarness(t, guardBehaviour{closeBefore: true})
	_ = h.ctl.Prepare(context.Background()) // it may leave before or after Prepare returns
	h.waitState(StateClosed, time.Second)
	if h.ctl.Prepared() || h.locker.calls.Load() != 0 {
		t.Fatal("a guard that left counts as waiting, or locked the Mac")
	}
}

// A process that is still starting is never launched over; one that died early is nudged.
func TestPatientStartNudgesInsteadOfLaunchingAgain(t *testing.T) {
	shortNudges(t)
	h := newHarness(t, guardBehaviour{})
	h.ctl.cfg.HelloTimeout = 2 * time.Second
	l := &nudgeLauncher{}
	l.onNudge = func() {
		if l.nudges.Load() == 3 {
			h.launch(h.ln)
		}
	}
	h.ctl.cfg.Launcher = l
	if err := h.ctl.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	n := l.nudges.Load()
	time.Sleep(80 * time.Millisecond)
	if l.starts.Load() != 1 || n < 3 || l.nudges.Load() != n {
		t.Fatalf("starts %d, nudges %d then %d", l.starts.Load(), n, l.nudges.Load())
	}
	h.ctl.Release()
}

func TestPatientLaunchReportsALaunchThatFailed(t *testing.T) {
	shortNudges(t)
	l := &nudgeLauncher{onStart: func() error { return errors.New("no such domain") }}
	ended, stop := Launch(context.Background(), l, true)
	defer stop()
	if end := <-ended; end.Err == nil {
		t.Fatal("a failed launch was reported as started")
	}
	time.Sleep(60 * time.Millisecond)
	if l.nudges.Load() != 0 {
		t.Fatal("nudging something that was never launched")
	}
}

// The launch command itself can hang; what it asked for may still be on its way.
func TestPatientLaunchOutlastsAHangingLaunchCommand(t *testing.T) {
	shortNudges(t)
	launchCommandLimit = 30 * time.Millisecond
	l := &nudgeLauncher{onStart: func() error { time.Sleep(60 * time.Millisecond); return errors.New("killed") }}
	ended, stop := Launch(context.Background(), l, true)
	defer stop()
	if end := <-ended; end.Err != nil {
		t.Fatal(end.Err)
	}
	time.Sleep(60 * time.Millisecond)
	if l.nudges.Load() == 0 {
		t.Fatal("not nudged")
	}
}

// The launch command can return long after its process connected (real Mac, 2026-12-26): the
// guard is used as soon as it is there, and the command is not interrupted.
func TestGuardDoesNotWaitForTheLaunchCommand(t *testing.T) {
	for _, patient := range []bool{false, true} {
		h := newHarness(t, guardBehaviour{})
		release, interrupted := make(chan struct{}), make(chan bool, 1)
		h.ctl.cfg.Launcher = launcherFunc(func(ctx context.Context) error {
			h.launch(h.ln)
			select {
			case <-release:
				interrupted <- false
			case <-ctx.Done():
				interrupted <- true
			}
			return ctx.Err()
		})
		began := time.Now()
		if patient {
			if err := h.ctl.Prepare(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		if err := h.ctl.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		if took := time.Since(began); took > time.Second {
			t.Fatalf("waited %v", took)
		}
		if _, ok := h.ctl.StartupMillis()["guard_launch"]; ok {
			t.Fatal("reported an end of a command that is still running")
		}
		close(release)
		if <-interrupted {
			t.Fatal("the launch command was interrupted")
		}
		_ = h.ctl.Stop()
	}
}

// A process that runs but never connects is replaced once, also when a nudge hangs.
func TestStuckProcessIsReplacedOnce(t *testing.T) {
	for _, hang := range []bool{false, true} {
		shortNudges(t)
		launchCommandLimit, relaunchAfter = 40*time.Millisecond, 100*time.Millisecond
		h := newHarness(t, guardBehaviour{})
		h.ctl.cfg.HelloTimeout = 3 * time.Second
		l := &nudgeLauncher{hangNudge: hang}
		began := time.Now()
		l.onStart = func() error {
			if l.starts.Load() == 2 {
				if time.Since(began) < relaunchAfter {
					t.Error("replaced too early")
				}
				time.AfterFunc(200*time.Millisecond, func() { h.launch(h.ln) })
			}
			return nil
		}
		h.ctl.cfg.Launcher = l
		if err := h.ctl.Prepare(context.Background()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(150 * time.Millisecond)
		if n := l.starts.Load(); n != 2 {
			t.Fatalf("launched %d times", n)
		}
		h.ctl.Release()
	}
}

// Once the process is there, or without patience, nothing is replaced.
func TestNothingIsReplacedOnceItIsUp(t *testing.T) {
	shortNudges(t)
	relaunchAfter = 60 * time.Millisecond
	for _, patient := range []bool{false, true} {
		l := &nudgeLauncher{}
		ended, stop := Launch(context.Background(), l, patient)
		<-ended
		if patient {
			stop()
		}
		time.Sleep(200 * time.Millisecond)
		stop()
		if n := l.starts.Load(); n != 1 {
			t.Fatalf("patient %v: launched %d times", patient, n)
		}
	}
}
