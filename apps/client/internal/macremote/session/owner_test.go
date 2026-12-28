package session

import (
	"sync/atomic"
	"testing"
)

// Remote control is for the user who switched it on. Another account in front (fast user
// switching) must never be covered or captured: its desktop would go to the controller.
func TestOnlyTheUserWhoSwitchedItOnIsServed(t *testing.T) {
	e := newEnv(t)
	var uid atomic.Int64
	uid.Store(501)
	e.m.d.ConsoleUID = func() (int, error) { return int(uid.Load()), nil }
	e.run()
	e.enable() // confirmed by uid 501
	if got := e.store.Load().EnabledUID; got != 501 {
		t.Fatalf("the user who confirmed was not recorded: %d", got)
	}

	uid.Store(502) // somebody else switches in
	c := e.dial()
	c.hello()
	c.closed()
	if e.rec.count("guard-start") != 0 || e.rec.count("capture-start") != 0 {
		t.Fatalf("another user's session was covered or captured: %v", e.rec.all())
	}

	uid.Store(501)
	c = e.startSession()
	c.conn.Close()
	waitFor(t, "locked", func() bool { return e.rec.count("lock") == 1 })
}

func TestSwitchingUsersMidSessionEndsAndLocks(t *testing.T) {
	e := newEnv(t)
	var uid atomic.Int64
	uid.Store(501)
	e.m.d.ConsoleUID = func() (int, error) { return int(uid.Load()), nil }
	c := e.startSession()
	uid.Store(502)
	waitFor(t, "locked", func() bool { return e.rec.count("lock") == 1 })
	c.closed()
	waitFor(t, "the end reason", func() bool { return e.m.Status().LastEnd == "another user is using this Mac" })
}

func TestOlderSettingsWithoutAUserAskToSwitchOnAgain(t *testing.T) {
	e := newEnv(t)
	e.m.d.ConsoleUID = func() (int, error) { return 501, nil }
	e.run()
	e.enable()
	if err := e.store.Save(Settings{Enabled: true}); err != nil { // as written by an older build
		t.Fatal(err)
	}
	c := e.dial()
	c.hello()
	c.closed()
	if e.rec.count("guard-start") != 0 {
		t.Fatalf("a session started without a recorded owner: %v", e.rec.all())
	}
}
