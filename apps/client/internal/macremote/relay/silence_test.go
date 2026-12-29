package relay

import (
	"net"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/macremote/session"
)

func quietEnv(t *testing.T) (*env, func() (net.Conn, <-chan error)) {
	e := newEnv(t, func(c *Config) { c.QuietAfter, c.ProbeTimeout = 200*time.Millisecond, 200*time.Millisecond })
	return e, func() (net.Conn, <-chan error) {
		ws := e.open(t, good())
		expect(t, ws, TypeConnecting)
		expect(t, ws, TypeConnected)
		c, _ := e.mac.accept(t)
		macSend(t, c, ready())
		expect(t, ws, session.TypeReady)
		gone := make(chan error, 1)
		go func() {
			_, err := session.ReadFrame(ws, func(byte) int { return 1 << 20 })
			gone <- err
		}()
		return c, gone
	}
}

func TestASilentHostThatDoesNotAnswerEndsTheConnection(t *testing.T) {
	_, start := quietEnv(t)
	_, gone := start()
	// The probe is accepted, as by a host whose session has ended, and never answered.
	select {
	case err := <-gone:
		if err == nil {
			t.Fatal("expected the page to be disconnected")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a dead connection was kept")
	}
}

func TestASilentHostStillInItsSessionIsKept(t *testing.T) {
	e, start := quietEnv(t)
	c, gone := start()
	for range 3 {
		select {
		case probe := <-e.mac.conns:
			_, _ = probe.Write(session.Frame{Type: session.TypeBusy}.Encode())
			_ = probe.Close()
		case err := <-gone:
			t.Fatalf("disconnected although the host has the session: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("the host was never asked")
		}
	}
	macSend(t, c, session.Frame{Type: session.TypePing})
	if err := <-gone; err != nil {
		t.Fatalf("the connection did not survive: %v", err)
	}
}

func TestAHostThatKeepsTalkingIsNeverAsked(t *testing.T) {
	e, start := quietEnv(t)
	c, _ := start()
	for range 20 {
		macSend(t, c, session.Frame{Type: session.TypePing})
		time.Sleep(40 * time.Millisecond)
	}
	if n := len(e.mac.conns); n != 0 {
		t.Fatalf("%d probes", n)
	}
}

func TestAHostThatStaysStuckIsGivenUpOn(t *testing.T) {
	e, start := quietEnv(t)
	_, gone := start()
	asked := 0
	for {
		select {
		case probe := <-e.mac.conns:
			asked++
			_, _ = probe.Write(session.Frame{Type: session.TypeBusy}.Encode())
			_ = probe.Close()
		case <-gone:
			if asked != maxQuietProbes {
				t.Fatalf("gave up after %d probes", asked)
			}
			return
		case <-time.After(5 * time.Second):
			t.Fatal("never gave up")
		}
	}
}
