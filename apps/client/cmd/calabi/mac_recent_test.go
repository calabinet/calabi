package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sync"
	"testing"

	"github.com/calabinet/calabi/apps/client/internal/filecontrol"
)

func TestMacRecentOnlyAfterLoginAndOnlyOwnMacs(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("remote desktop history")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	view := filecontrol.Snapshot{Ready: true, AccountID: 32, Scope: "mac-recent-test", Overlay: "100.64.0.1", Members: []filecontrol.Member{
		{DeviceKey: "mac", IP: "100.64.0.2", OS: "darwin", SameOwner: true},
		{DeviceKey: "other-mac", IP: "100.64.0.3", OS: "darwin"},
		{DeviceKey: "pc", IP: "100.64.0.4", OS: "windows", SameOwner: true},
	}}
	ctl := &filecontrol.Control{Source: filecontrol.Source{View: func() (filecontrol.Snapshot, error) { mu.Lock(); defer mu.Unlock(); return view, nil }}}
	console := fmt.Sprintf("http://127.0.0.1:%d", 32000+os.Getpid()%10000)
	done, err := filecontrol.Serve(ctx, ctl, console)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); <-done }()
	d := &desktopFileAgent{ctx: ctx, console: console, dir: t.TempDir()}
	preview := fileAction{Action: "mac_preview", Peer: "mac", RDPAccount: "alice", SSHPreview: "0101ff0000ff"}
	history := func() []remoteRecent {
		r, err := d.macAction(fileAction{Action: "mac_history"})
		if err != nil {
			t.Fatal(err)
		}
		return r.(map[string]any)["records"].([]remoteRecent)
	}
	if len(history()) != 0 {
		t.Fatal("a Mac was listed before any login")
	}
	// A high frame rate Windows login goes to the remote desktop list, with or without an account.
	for _, a := range []fileAction{
		{Action: "mac_record", Peer: "100.64.0.4", RDPName: "tower"},
		{Action: "mac_preview", Peer: "100.64.0.4", SSHPreview: "0101ff0000ff"},
	} {
		if _, err := d.macAction(a); err != nil {
			t.Fatal(err)
		}
	}
	pcs, err := d.rdpProfileAction(fileAction{Action: "rdp_history"})
	if list, _ := pcs.([]remoteRecent); err != nil || len(list) != 1 || list[0].Peer != "pc" || list[0].Thumbnail == "" {
		t.Fatalf("remote desktop history = %#v, %v", pcs, err)
	}
	if len(history()) != 0 {
		t.Fatal("the Windows computer was listed as a Mac")
	}
	if _, err := d.macAction(preview); err == nil {
		t.Fatal("accepted a thumbnail before a login was recorded")
	}
	if _, err := d.macAction(fileAction{Action: "mac_record", Peer: "other-mac", RDPAccount: "alice"}); err == nil {
		t.Fatal("recorded a Mac that is not the person's own")
	}
	if _, err := d.macAction(fileAction{Action: "mac_record", Peer: "mac", RDPAccount: ""}); err == nil {
		t.Fatal("recorded a login without an account")
	}
	for _, account := range []string{"alice", "bob", "alice"} {
		if _, err := d.macAction(fileAction{Action: "mac_record", Peer: "100.64.0.2", RDPName: "studio", RDPAccount: account}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.macAction(preview); err != nil {
		t.Fatal(err)
	}
	records := history()
	if len(records) != 2 || records[0].Account != "alice" || records[0].Peer != "mac" || records[0].Thumbnail == "" || records[1].Thumbnail != "" {
		t.Fatalf("history = %#v", records)
	}
	mu.Lock()
	view.Members = view.Members[1:]
	mu.Unlock()
	if len(history()) != 0 {
		t.Fatal("history exposed a Mac that is no longer the person's own")
	}
}
