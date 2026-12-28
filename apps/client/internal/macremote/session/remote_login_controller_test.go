package session

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/macremote/rfb"
)

// TestRemoteLoginController is not a unit test: run from ANOTHER device of the same owner, on the
// mesh, against a Mac that sits at the login window with the login window option on and the
// system's Screen Sharing enabled:
//
//	CALABI_RC_ADDR=100.64.0.38:17403 CALABI_RC_USER=<account> CALABI_RC_PW=<password> \
//	  go test -run RemoteLoginController -v ./apps/client/internal/macremote/session/
//
// The account name and password are set by the person at their own terminal and never logged.
// The same account is used to authenticate to Screen Sharing and to log in at the login window.
// CALABI_RC_SHOTS=<dir> saves pictures; CALABI_RC_LOGIN=type also types the password and Return at
// the login window, then waits for the hand-over and reconnects for a normal session.
func TestRemoteLoginController(t *testing.T) {
	addr := os.Getenv("CALABI_RC_ADDR")
	user, pass := os.Getenv("CALABI_RC_USER"), os.Getenv("CALABI_RC_PW")
	if addr == "" || user == "" || pass == "" {
		t.Skip("CALABI_RC_ADDR, CALABI_RC_USER and CALABI_RC_PW are not all set")
	}
	conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close()
	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{"version": ProtocolVersion, "name": "remote-login-test"}).Encode())
	_ = conn.SetReadDeadline(time.Now().Add(40 * time.Second))
	first, err := ReadFrame(conn, func(byte) int { return 1 << 20 })
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	if first.Type != TypeReady {
		t.Fatalf("turned away: type=%d %s", first.Type, first.Payload)
	}
	t.Logf("ready: %s", first.Payload)
	_ = conn.SetReadDeadline(time.Time{})
	c, err := rfb.Dial(conn, user, pass)
	if err != nil {
		t.Fatalf("Screen Sharing login: %v", err)
	}
	defer c.Close()
	w, h := c.Size()
	t.Logf("screen %dx%d", w, h)
	shots := os.Getenv("CALABI_RC_SHOTS")
	shot := func(name string) {
		if shots == "" {
			return
		}
		_ = os.MkdirAll(shots, 0o755)
		f, err := os.Create(filepath.Join(shots, name+".png"))
		if err != nil {
			return
		}
		defer f.Close()
		_ = c.WritePNG(f)
	}
	waitPicture := func(d time.Duration) {
		deadline := time.After(d)
		for {
			select {
			case <-c.Changed():
			case <-deadline:
				return
			}
		}
	}
	waitPicture(4 * time.Second)
	t.Logf("login window: lit %.2f, %d updates", c.Lit(), c.Updates())
	shot("1-login-window")
	mode := os.Getenv("CALABI_RC_LOGIN")
	if mode != "type" && mode != "watch" {
		return
	}
	start := time.Now()
	if mode == "type" {
		// The password goes in at the login window, then Return. CALABI_RC_TYPEPW, when set,
		// is typed instead of the account password (to try a wrong one).
		typed := pass
		if v := os.Getenv("CALABI_RC_TYPEPW"); v != "" {
			typed = v
		}
		if err := c.Type(typed); err != nil {
			t.Fatal(err)
		}
		if err := c.Tap(rfb.KeyReturn); err != nil {
			t.Fatal(err)
		}
	} else {
		t.Log("watching: log in at the Mac itself now (the bridge ends when the login is submitted)")
	}
	for c.Err() == nil && time.Since(start) < 150*time.Second {
		time.Sleep(50 * time.Millisecond)
	}
	t.Logf("the bridge ended %v after the start (%v)", time.Since(start).Round(10*time.Millisecond), c.Err())
	// Reconnect for a normal session; the screen is held down until its guard is up.
	again := time.Now()
	for time.Since(again) < 90*time.Second {
		conn2, err := net.DialTimeout("tcp", addr, 5*time.Second)
		if err != nil {
			time.Sleep(300 * time.Millisecond)
			continue
		}
		_, _ = conn2.Write(JSONFrame(TypeHello, map[string]any{"version": ProtocolVersion, "name": "remote-login-test"}).Encode())
		_ = conn2.SetReadDeadline(time.Now().Add(40 * time.Second))
		f, err := ReadFrame(conn2, func(byte) int { return 1 << 20 })
		if err == nil && f.Type == TypeReject && strings.Contains(string(f.Payload), "other_user") {
			t.Logf("%v after the start: refused as expected for another account: %s", time.Since(start).Round(100*time.Millisecond), f.Payload)
			conn2.Close()
			return
		}
		if err == nil && f.Type == TypeReady && strings.Contains(string(f.Payload), `"login"`) && time.Since(start) > 3*time.Second {
			t.Logf("%v after the start: back at the login window, a retry is possible (the login did not go through)", time.Since(start).Round(100*time.Millisecond))
			conn2.Close()
			return
		}
		if err == nil && f.Type == TypeReady && !strings.Contains(string(f.Payload), `"login"`) {
			t.Logf("normal session ready %v after the start: %s", time.Since(start).Round(10*time.Millisecond), f.Payload)
			time.Sleep(3 * time.Second)
			conn2.Close()
			return
		}
		if err == nil {
			t.Logf("%v after the start: not yet (%d %s)", time.Since(start).Round(100*time.Millisecond), f.Type, f.Payload)
		}
		conn2.Close()
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatal("no normal session after logging in")
}
