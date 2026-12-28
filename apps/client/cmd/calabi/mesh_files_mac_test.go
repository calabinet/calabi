package main

import (
	"reflect"
	"testing"

	"github.com/calabinet/calabi/apps/client/internal/filecontrol"
)

func TestMacTargetsAreTheUsersOwnOtherMacs(t *testing.T) {
	v := filecontrol.Snapshot{Overlay: "100.64.0.1", Members: []filecontrol.Member{
		{DeviceKey: "own-mac", OS: "darwin", SameOwner: true, IP: "100.64.0.38"},
		{DeviceKey: "colleague-mac", OS: "darwin", SameOwner: false, IP: "100.64.0.40"},
		{DeviceKey: "own-windows", OS: "windows", SameOwner: true, IP: "100.64.0.41"},
		{DeviceKey: "this-device", OS: "darwin", SameOwner: true, IP: "100.64.0.1"},
	}}
	if got := macTargetKeys(v); !reflect.DeepEqual(got, []string{"own-mac"}) {
		t.Fatalf("targets: %v", got)
	}
	if got := macTargetKeys(filecontrol.Snapshot{}); got != nil {
		t.Fatalf("no members: %v", got)
	}
}
