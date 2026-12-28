package main

import (
	"errors"
	"net/netip"
	"reflect"
	"testing"

	"github.com/calabinet/calabi/apps/client/internal/filecontrol"
	"github.com/calabinet/calabi/apps/client/internal/macremote/relay"
	"github.com/calabinet/calabi/apps/client/internal/mesh"
)

func TestOwnWindowsFilter(t *testing.T) {
	winOwn := netip.MustParseAddr("100.64.0.10")
	winOther := netip.MustParseAddr("100.64.0.11")
	macOwn := netip.MustParseAddr("100.64.0.12")
	peers := []mesh.Peer{
		{Overlay: winOwn, SameOwner: true, OS: "windows"},
		{Overlay: winOther, SameOwner: false, OS: "windows"},
		{Overlay: macOwn, SameOwner: true, OS: "darwin"},
	}

	got, err := ownWindows(peers, winOwn.String())
	if err != nil || got != winOwn {
		t.Fatalf("ownWindows(winOwn) = (%v, %v), want %v", got, err, winOwn)
	}
	for _, bad := range []string{winOther.String(), macOwn.String(), "100.64.0.99", "not-an-ip"} {
		if _, err := ownWindows(peers, bad); !errors.Is(err, relay.ErrNotOwnDevice) {
			t.Fatalf("ownWindows(%q) err = %v, want ErrNotOwnDevice", bad, err)
		}
	}
}

func TestWinNativeTargetKeys(t *testing.T) {
	snap := filecontrol.Snapshot{
		Overlay: "100.64.0.1",
		Members: []filecontrol.Member{
			{DeviceKey: "self-win", IP: "100.64.0.1", OS: "windows", SameOwner: true},
			{DeviceKey: "own-win", IP: "100.64.0.2", OS: "windows", SameOwner: true},
			{DeviceKey: "other-win", IP: "100.64.0.3", OS: "windows", SameOwner: false},
			{DeviceKey: "own-mac", IP: "100.64.0.4", OS: "darwin", SameOwner: true},
		},
	}
	got := winNativeTargetKeys(snap)
	want := []string{"own-win"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("winNativeTargetKeys = %v, want %v", got, want)
	}
}
