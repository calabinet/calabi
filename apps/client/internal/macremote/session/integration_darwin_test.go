//go:build darwin && macintegration

package session

// Runs the real guard and capture process through launchd against the manager, with a
// controller on loopback. Needs a graphical session and the agent app (see
// tools/mac-remote-agent/tests/install-test-agents.sh).
//   CALABI_IT_APP     the CalabiRemoteAgent.app to run
//   CALABI_IT_RUNDIR  directory of the two sockets, the same one the test agents were installed with
//   CALABI_IT_REALLOCK=1 lets the session end really lock the screen (the person must unlock afterwards)

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/macremote"
)

type recLocker struct {
	real  macremote.Locker
	do    bool
	count int
	at    time.Time
}

func (l *recLocker) LockNow() error {
	l.count++
	l.at = time.Now()
	if l.do {
		return l.real.LockNow()
	}
	return nil
}
func (l *recLocker) Preflight() error { return l.real.Preflight() }

func itManager(t *testing.T) (*Manager, *recLocker) {
	t.Helper()
	app, run := os.Getenv("CALABI_IT_APP"), os.Getenv("CALABI_IT_RUNDIR")
	if app == "" || run == "" {
		t.Skip("CALABI_IT_APP and CALABI_IT_RUNDIR are not set")
	}
	locker := &recLocker{real: macremote.NewLocker(), do: os.Getenv("CALABI_IT_REALLOCK") == "1"}
	p := NewPlatformAt(nil, app, run, locker)
	port := 0
	m := NewManager(Deps{
		Store:       &Store{Path: filepath.Join(t.TempDir(), "mac-remote.json")},
		NewGuard:    p.NewGuard,
		Capture:     p.Capture,
		Locker:      locker,
		Readiness:   p.Readiness,
		Confirm:     func(context.Context) (bool, error) { return true, nil },
		IsOwnDevice: func(netip.Addr) bool { return true },
		OverlayAddr: func() (netip.Addr, bool) { return netip.MustParseAddr("127.0.0.1"), true },
		Port:        &port,
	})
	ctx, cancel := context.WithCancel(context.Background())
	go m.Run(ctx)
	t.Cleanup(func() { cancel(); time.Sleep(200 * time.Millisecond) })
	if err := m.Enable(ctx); err != nil {
		t.Fatalf("enable: %v", err)
	}
	waitFor(t, "listening", func() bool { return m.ListenAddr() != "" })
	return m, locker
}

func pgrep(name string) bool {
	return exec.Command("/usr/bin/pgrep", "-f", name).Run() == nil
}

func waitGone(t *testing.T, name string) {
	t.Helper()
	end := time.Now().Add(8 * time.Second)
	for time.Now().Before(end) {
		if !pgrep(name) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("%s is still running", name)
}

func readFor(c *controller, d time.Duration, f func(Frame)) {
	end := time.After(d)
	for {
		select {
		case fr, ok := <-c.in:
			if !ok {
				return
			}
			if fr.Type == TypePing {
				c.send(Frame{Type: TypePong})
			}
			f(fr)
		case <-end:
			return
		}
	}
}

func TestIntegrationSession(t *testing.T) {
	m, locker := itManager(t)
	e := &env{t: t}
	e.m = m
	c := e.dial()
	c.hello()
	ready := c.next(TypeReady)
	t.Logf("ready: %s", ready.Payload)
	if m.Status().State != "active" {
		waitFor(t, "active", func() bool { return m.Status().State == "active" })
	}
	if !pgrep("calabi-guard") || !pgrep("calabi-capture") {
		t.Fatal("guard and capture should both be running")
	}
	var videos, keys int
	var lastStats map[string]any
	readFor(c, 4*time.Second, func(f Frame) {
		switch f.Type {
		case TypeVideo:
			videos++
			if len(f.Payload) > 16 && f.Payload[16] == 1 {
				keys++
			}
		case TypeStats:
			_ = json.Unmarshal(f.Payload, &lastStats)
		}
	})
	t.Logf("4 s: %d video frames (%d key), stats %v", videos, keys, lastStats)
	if videos == 0 || keys == 0 {
		t.Fatal("no picture reached the controller")
	}
	// the pointer goes where the controller says
	var disp struct {
		Displays []struct {
			ID uint32  `json:"id"`
			W  float64 `json:"w"`
			H  float64 `json:"h"`
			X  float64 `json:"x"`
			Y  float64 `json:"y"`
		} `json:"displays"`
	}
	_ = json.Unmarshal(ready.Payload, &disp)
	if len(disp.Displays) == 0 {
		t.Fatalf("no displays in %s", ready.Payload)
	}
	d := disp.Displays[0]
	move := []byte{1, byte(d.ID >> 24), byte(d.ID >> 16), byte(d.ID >> 8), byte(d.ID), 0x80, 0, 0x80, 0}
	c.send(Frame{Type: TypeInput, Payload: move})
	var px, py float64
	readFor(c, 2*time.Second, func(f Frame) {
		if f.Type == TypeStats {
			var s map[string]any
			_ = json.Unmarshal(f.Payload, &s)
			px, _ = s["pointer_x"].(float64)
			py, _ = s["pointer_y"].(float64)
		}
	})
	t.Logf("pointer at (%.0f,%.0f), display %.0fx%.0f", px, py, d.W, d.H)
	if abs(px-(d.X+d.W/2)) > 3 || abs(py-(d.Y+d.H/2)) > 3 {
		t.Fatalf("the pointer did not reach the middle of the display")
	}
	// an idle screen still answers a key frame request
	c.send(Frame{Type: TypeKeyframe})
	got := false
	readFor(c, 3*time.Second, func(f Frame) {
		if f.Type == TypeVideo && f.Payload[16] == 1 {
			got = true
		}
	})
	if !got {
		t.Fatal("no key frame on request")
	}

	start := time.Now()
	c.conn.Close()
	waitGone(t, "calabi-capture")
	waitGone(t, "calabi-guard")
	t.Logf("controller left; capture and guard gone after %v; locked %d time(s)", time.Since(start), locker.count)
	if locker.count != 1 {
		t.Fatalf("the Mac should have been locked once, got %d", locker.count)
	}
}

func TestIntegrationKillCapture(t *testing.T) {
	m, locker := itManager(t)
	e := &env{t: t, m: m}
	c := e.dial()
	c.hello()
	c.next(TypeReady)
	if err := exec.Command("/usr/bin/pkill", "-9", "-f", "calabi-capture").Run(); err != nil {
		t.Fatalf("pkill: %v", err)
	}
	// the capture process is started again once and pictures resume
	var videos int
	readFor(c, 10*time.Second, func(f Frame) {
		if f.Type == TypeVideo {
			videos++
		}
	})
	t.Logf("video frames after the capture process was killed: %d", videos)
	if videos == 0 {
		t.Fatal("no picture after the restart")
	}
	if !pgrep("calabi-guard") {
		t.Fatal("the guard must stay up while capture restarts")
	}
	c.conn.Close()
	waitGone(t, "calabi-guard")
	if locker.count != 1 {
		t.Fatalf("locked %d times", locker.count)
	}
}

func TestIntegrationSwitchOff(t *testing.T) {
	m, locker := itManager(t)
	e := &env{t: t, m: m}
	c := e.dial()
	c.hello()
	c.next(TypeReady)
	start := time.Now()
	if err := m.Disable(); err != nil {
		t.Fatal(err)
	}
	waitGone(t, "calabi-guard")
	waitGone(t, "calabi-capture")
	t.Logf("switch off to everything gone: %v", time.Since(start))
	if locker.count != 1 {
		t.Fatalf("locked %d times", locker.count)
	}
	if m.ListenAddr() != "" {
		t.Fatal("still listening")
	}
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// TestIntegrationPermissionCheck asks the real agent (through launchd, over the check socket)
// what it may do. CALABI_IT_EXPECT_MISSING is a comma separated list ("none" for nothing) the
// result must match; CALABI_IT_REQUEST=1 also asks the system for the missing permissions.
func TestIntegrationPermissionCheck(t *testing.T) {
	app, run := os.Getenv("CALABI_IT_APP"), os.Getenv("CALABI_IT_RUNDIR")
	if app == "" || run == "" {
		t.Skip("CALABI_IT_APP and CALABI_IT_RUNDIR are not set")
	}
	p := NewPlatformAt(nil, app, run, &recLocker{real: macremote.NewLocker()})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	start := time.Now()
	perms, err := p.Readiness.Permissions.Check(ctx, os.Getenv("CALABI_IT_REQUEST") == "1")
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	t.Logf("permissions after %v: %+v, missing %v", time.Since(start), perms, perms.Missing())
	if want := os.Getenv("CALABI_IT_EXPECT_MISSING"); want != "" {
		got := strings.Join(perms.Missing(), ",")
		if want == "none" {
			want = ""
		}
		if got != want {
			t.Fatalf("missing %q, want %q", got, want)
		}
	}
	// the same answer through the whole readiness check
	err = p.Readiness.Check(ctx)
	var nr *NotReadyError
	switch {
	case err == nil:
		t.Log("readiness: ready")
	case errors.As(err, &nr):
		t.Logf("readiness: not ready (%s) missing=%v: %s", nr.Code, nr.Missing, nr.Msg)
	default:
		t.Fatalf("readiness: %v", err)
	}
	ver, _ := p.Readiness.OSVersion()
	t.Logf("macOS %s", ver)
}
