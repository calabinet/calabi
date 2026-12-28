package session

import (
	"context"
	"net/netip"
	"sync"
	"testing"
)

func TestManagerFirewallFollowsListenerLifecycle(t *testing.T) {
	var mu sync.Mutex
	var transitions []bool
	overlayUp := true
	port := 0
	m := NewManager(Deps{
		Agent: &fakeStarter{},
		Port:  &port,
		OverlayAddr: func() (netip.Addr, bool) {
			if !overlayUp {
				return netip.Addr{}, false
			}
			return netip.MustParseAddr("127.0.0.1"), true
		},
		Firewall: func(_ context.Context, open bool) error {
			mu.Lock()
			transitions = append(transitions, open)
			mu.Unlock()
			return nil
		},
	})

	if err := m.Enable(); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if m.ListenAddr() == "" {
		t.Fatal("expected listener to bind on Enable")
	}

	// Overlay drops -> listener closes -> firewall closes.
	overlayUp = false
	m.ensureListener()

	// Overlay returns -> listener rebinds -> firewall opens again.
	overlayUp = true
	m.ensureListener()

	// Disable -> firewall closes.
	if err := m.Disable(); err != nil {
		t.Fatalf("Disable: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	want := []bool{true, false, true, false}
	if len(transitions) != len(want) {
		t.Fatalf("firewall transitions = %v, want %v", transitions, want)
	}
	for i := range want {
		if transitions[i] != want[i] {
			t.Fatalf("firewall transition[%d] = %v, want %v (all=%v)", i, transitions[i], want[i], transitions)
		}
	}
}
