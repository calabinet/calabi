package main

import (
	"context"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"github.com/calabinet/calabi/apps/calabi-coord/internal/adminhttp"
	"github.com/calabinet/calabi/apps/calabi-coord/internal/core"
)

func TestRouteCLICommandsReuseAtomicApproval(t *testing.T) {
	ctx := context.Background()
	nodes := core.NewMemNodeStore()
	coord := &core.Coordinator{
		Nodes:    nodes,
		Settings: core.NewMemSettingsStore(),
		Logger:   quietLogger(),
	}
	srv := httptest.NewServer(adminhttp.New(coord, core.NewNotifier(), quietLogger()))
	defer srv.Close()

	lan1 := netip.MustParsePrefix("192.168.10.0/24")
	lan2 := netip.MustParsePrefix("192.168.20.0/24")
	exitV4 := netip.MustParsePrefix("0.0.0.0/0")
	ow, _ := nodes.Upsert(ctx, &core.Node{
		Meshnet:          1,
		Name:             "openwrt",
		Approved:         true,
		Overlay:          netip.MustParseAddr("100.64.0.1"),
		AdvertisedRoutes: []netip.Prefix{lan1, lan2, exitV4},
	})
	other, _ := nodes.Upsert(ctx, &core.Node{
		Meshnet:          2,
		Name:             "other-net",
		Approved:         true,
		AdvertisedRoutes: []netip.Prefix{lan1},
	})

	admin := []string{"--admin", srv.URL, "--token", "t"}
	idStr := strconv.FormatInt(ow.ID, 10)

	out, code := captureStdout(t, func() int { return runRoute(append([]string{"list"}, admin...)) })
	if code != 0 || !strings.Contains(out, "192.168.10.0/24") || !strings.Contains(out, "exit") || strings.Contains(out, "other-net") {
		t.Fatalf("route list (exit %d):\n%s", code, out)
	}

	if _, code := captureStdout(t, func() int {
		return runRoute(append([]string{"approve"}, append(admin, idStr, "192.168.10.0/24")...))
	}); code != 0 {
		t.Fatalf("route approve lan1 exit = %d", code)
	}
	if _, code := captureStdout(t, func() int {
		return runRoute(append([]string{"approve"}, append(admin, idStr, "192.168.20.0/24")...))
	}); code != 0 {
		t.Fatalf("route approve lan2 exit = %d", code)
	}
	n, _ := nodes.Get(ctx, ow.ID)
	if len(n.ApprovedRoutes) != 2 {
		t.Fatalf("expected both routes approved atomically, got %v", n.ApprovedRoutes)
	}

	if _, code := captureStdout(t, func() int {
		return runRoute(append([]string{"revoke"}, append(admin, idStr, "192.168.10.0/24")...))
	}); code != 0 {
		t.Fatalf("route revoke lan1 exit = %d", code)
	}
	n, _ = nodes.Get(ctx, ow.ID)
	if len(n.ApprovedRoutes) != 1 || n.ApprovedRoutes[0] != lan2 {
		t.Fatalf("after revoking lan1, approved = %v, want [%s]", n.ApprovedRoutes, lan2)
	}

	// Cross-meshnet node rejected for both route approve and device disable.
	otherID := strconv.FormatInt(other.ID, 10)
	if _, code := captureStdout(t, func() int {
		return runRoute(append([]string{"approve"}, append(admin, otherID, "192.168.10.0/24")...))
	}); code == 0 {
		t.Fatalf("cross-meshnet route approve should fail")
	}
	if _, code := captureStdout(t, func() int {
		return runDevice(append([]string{"disable"}, append(admin, otherID)...))
	}); code == 0 {
		t.Fatalf("cross-meshnet device disable should fail")
	}
	if gotOther, _ := nodes.Get(ctx, other.ID); gotOther.Disabled {
		t.Fatalf("cross-meshnet device was disabled")
	}
}
