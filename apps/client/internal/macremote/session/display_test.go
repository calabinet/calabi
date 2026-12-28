package session

import (
	"errors"
	"testing"
)

type fakeDisplay struct {
	rec     *recorder
	wakeErr error
	holdErr error
}

func (d *fakeDisplay) Wake() error {
	d.rec.add("display-wake")
	return d.wakeErr
}

func (d *fakeDisplay) HoldForReconnect() error {
	d.rec.add("reconnect-hold")
	return nil
}

func (d *fakeDisplay) Hold() (func(), error) {
	if d.holdErr != nil {
		return nil, d.holdErr
	}
	d.rec.add("display-hold")
	return func() { d.rec.add("display-release") }, nil
}

// An unattended Mac is usually locked with the display asleep: a sleeping display delivers no
// picture. The display is woken once the screen is covered (never before: the lock screen or
// the desktop must not show) and held awake until the session ends, before the final lock.
func TestSessionWakesAndHoldsTheDisplay(t *testing.T) {
	e := newEnv(t)
	e.m.d.Display = &fakeDisplay{rec: e.rec}
	c := e.startSession()
	c.conn.Close()
	waitFor(t, "locked", func() bool { return e.rec.count("lock") == 1 })
	idx := func(s string) int { return e.rec.index(s) }
	if idx("guard-start") < 0 || idx("display-wake") < idx("guard-start") {
		t.Fatalf("the display was woken before the screen was covered: %v", e.rec.all())
	}
	if idx("display-hold") < idx("display-wake") || idx("capture-start") < idx("display-hold") {
		t.Fatalf("wake and hold must come before the capture starts: %v", e.rec.all())
	}
	if e.rec.count("display-release") != 1 {
		t.Fatalf("the hold was not released exactly once: %v", e.rec.all())
	}
	if idx("display-release") > idx("lock") {
		t.Fatalf("the hold must be released before the lock puts the display to sleep: %v", e.rec.all())
	}
	if idx("reconnect-hold") < 0 || idx("reconnect-hold") > idx("display-release") {
		t.Fatalf("lost connection must defer idle sleep before dropping the display hold: %v", e.rec.all())
	}
}

func TestDisablingDoesNotHoldForReconnect(t *testing.T) {
	e := newEnv(t)
	e.m.d.Display = &fakeDisplay{rec: e.rec}
	c := e.startSession()
	if err := e.m.Disable(); err != nil {
		t.Fatal(err)
	}
	c.closed()
	if e.rec.count("reconnect-hold") != 0 {
		t.Fatal("explicit disable must not defer sleep")
	}
}

func TestDisplayTroubleDoesNotStopTheSession(t *testing.T) {
	e := newEnv(t)
	e.m.d.Display = &fakeDisplay{rec: e.rec, wakeErr: errors.New("no caffeinate"), holdErr: errors.New("no caffeinate")}
	c := e.startSession() // must still come up: covered and locked at the end is what matters
	c.conn.Close()
	waitFor(t, "locked", func() bool { return e.rec.count("lock") == 1 })
	if e.rec.count("display-release") != 0 {
		t.Fatal("released a hold that was never taken")
	}
}

func TestNoDisplayWithoutASession(t *testing.T) {
	e := newEnv(t)
	d := &fakeDisplay{rec: e.rec}
	e.m.d.Display = d
	e.run()
	e.enable()
	e.pre = func() error { return errors.New("not ready") }
	c := e.dial()
	c.hello()
	c.closed()
	if e.rec.count("display-wake") != 0 || e.rec.count("display-hold") != 0 {
		t.Fatalf("a refused connection woke the display: %v", e.rec.all())
	}
}

func (d *fakeDisplay) BeginLoginWake() (func(), error) {
	if err := d.Wake(); err != nil {
		return nil, err
	}
	d.rec.add("login-wake")
	return func() { d.rec.add("login-wake-stopped") }, nil
}
