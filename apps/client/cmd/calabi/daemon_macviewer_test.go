package main

import (
	"errors"
	"net/netip"
	"testing"

	"github.com/calabinet/calabi/apps/client/internal/macremote/relay"
	"github.com/calabinet/calabi/apps/client/internal/mesh"
)

func TestOwnMacAcceptsOnlyTheUsersOwnMacs(t *testing.T) {
	peers := []mesh.Peer{
		{Overlay: netip.MustParseAddr("100.64.0.38"), SameOwner: true, OS: "darwin"},
		{Overlay: netip.MustParseAddr("100.64.0.40"), SameOwner: false, OS: "darwin"},
		{Overlay: netip.MustParseAddr("100.64.0.41"), SameOwner: true, OS: "windows"},
		{Overlay: netip.MustParseAddr("100.64.0.42"), SameOwner: true, OS: "linux"},
	}
	if a, err := ownMac(peers, "100.64.0.38"); err != nil || a.String() != "100.64.0.38" {
		t.Fatalf("own Mac refused: %v %v", a, err)
	}
	for _, peer := range []string{"100.64.0.40", "100.64.0.41", "100.64.0.42", "100.64.0.99", "not an address", ""} {
		if _, err := ownMac(peers, peer); !errors.Is(err, relay.ErrNotOwnDevice) {
			t.Fatalf("%q was not refused as a foreign device: %v", peer, err)
		}
	}
}
