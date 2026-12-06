package main

import (
	"context"
	"io"
	"log/slog"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"

	"github.com/calabinet/calabi/apps/calabi-coord/internal/core"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

func testPolicyLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testPolicyKey(b byte) meshproto.NodeKey {
	var k meshproto.NodeKey
	k[0] = b
	return k
}

func testHasPrefix(list []netip.Prefix, want netip.Prefix) bool {
	for _, p := range list {
		if p == want {
			return true
		}
	}
	return false
}

func testPeerPublished(nm *core.NetMap, peerKey meshproto.NodeKey, want netip.Prefix) bool {
	for _, p := range nm.Peers {
		if p.NodeKey == peerKey && testHasPrefix(core.PublishedRoutes(&p), want) {
			return true
		}
	}
	return false
}

func TestResolveSelfHostRoutePolicy(t *testing.T) {
	cases := []struct {
		name        string
		identity    string
		policyEnv   string
		wantAutoAll bool
		wantPolicy  string
		wantErr     bool
	}{
		{name: "default empty preserves legacy", wantAutoAll: true, wantPolicy: "legacy"},
		{name: "explicit legacy", policyEnv: "legacy", wantAutoAll: true, wantPolicy: "legacy"},
		{name: "uppercase legacy trimmed", policyEnv: "  LEGACY ", wantAutoAll: true, wantPolicy: "legacy"},
		{name: "managed disables auto-approve-all", policyEnv: "managed", wantAutoAll: false, wantPolicy: "managed"},
		{name: "mixed case managed", policyEnv: "Managed", wantAutoAll: false, wantPolicy: "managed"},
		{name: "invalid policy rejected", policyEnv: "manual", wantErr: true},
		{name: "platform ignores selfhost route policy", identity: "identity:7001", policyEnv: "invalid", wantAutoAll: false, wantPolicy: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CALABI_COORD_IDENTITY_ADDR", tc.identity)
			t.Setenv("COORD_SVC_IDENTITY_ADDR", "")
			t.Setenv("CALABI_COORD_SELFHOST_ROUTE_POLICY", tc.policyEnv)
			t.Setenv("COORD_SVC_SELFHOST_ROUTE_POLICY", "")

			autoAll, policy, err := resolveSelfHostRoutePolicy()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got nil", tc.policyEnv)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if autoAll != tc.wantAutoAll || policy != tc.wantPolicy {
				t.Fatalf("got (autoAll=%v, policy=%q), want (%v, %q)", autoAll, policy, tc.wantAutoAll, tc.wantPolicy)
			}
		})
	}
}

func TestWireSelfHostRoutePolicyUpgradeAndManagedLifecycle(t *testing.T) {
	selfHostedEnv(t, "")
	dbPath := filepath.ToSlash(filepath.Join(t.TempDir(), "coord.db"))
	dsn := "sqlite:" + dbPath
	ctx := context.Background()

	lan1 := netip.MustParsePrefix("192.168.10.0/24")
	lan2 := netip.MustParsePrefix("192.168.20.0/24")
	lan3 := netip.MustParsePrefix("10.30.0.0/24")
	exitV4 := netip.MustParsePrefix("0.0.0.0/0")
	exitV6 := netip.MustParsePrefix("::/0")

	openWired := func(policy string) *core.Coordinator {
		t.Helper()
		t.Setenv("CALABI_COORD_IDENTITY_ADDR", "")
		t.Setenv("COORD_SVC_IDENTITY_ADDR", "")
		t.Setenv("CALABI_COORD_DB_DSN", dsn)
		t.Setenv("CALABI_DB_DSN", "")
		t.Setenv("CALABI_COORD_SELFHOST_ROUTE_POLICY", policy)
		t.Setenv("COORD_SVC_SELFHOST_ROUTE_POLICY", "")
		t.Setenv("CALABI_COORD_DERP_MAP_FILE", "")
		t.Setenv("CALABI_COORD_DERP_ADDR", "")
		t.Setenv("CALABI_COORD_EDGE_ADDR", "")
		coord, _, err := wire(testPolicyLogger())
		if err != nil {
			t.Fatalf("wire(policy=%q): %v", policy, err)
		}
		if c, ok := coord.Nodes.(io.Closer); ok {
			t.Cleanup(func() { _ = c.Close() })
		}
		return coord
	}

	// 1. Default upgrade (unset policy => legacy): auto-approves subnet and exit routes.
	coordLegacy := openWired("")
	if !coordLegacy.AutoApproveAllRoutes {
		t.Fatalf("default self-hosted wire should keep AutoApproveAllRoutes=true")
	}
	openwrt, err := coordLegacy.Register(ctx, core.RegisterInput{
		Meshnet:          1,
		Name:             "openwrt",
		NodeKey:          testPolicyKey(1),
		AdvertisedRoutes: []netip.Prefix{lan1, exitV4},
	})
	if err != nil {
		t.Fatalf("legacy register openwrt: %v", err)
	}
	if !testHasPrefix(openwrt.ApprovedRoutes, lan1) || !testHasPrefix(openwrt.ApprovedRoutes, exitV4) {
		t.Fatalf("legacy mode should auto-approve both subnet and exit, got %v", openwrt.ApprovedRoutes)
	}
	consumer, err := coordLegacy.Register(ctx, core.RegisterInput{
		Meshnet: 1,
		Name:    "laptop",
		NodeKey: testPolicyKey(2),
	})
	if err != nil {
		t.Fatalf("legacy register consumer: %v", err)
	}
	nm, err := coordLegacy.NetMapFor(ctx, consumer.ID)
	if err != nil {
		t.Fatalf("legacy netmap: %v", err)
	}
	if !testPeerPublished(nm, openwrt.NodeKey, lan1) || !testPeerPublished(nm, openwrt.NodeKey, exitV4) {
		t.Fatalf("legacy mode routes did not reach peer netmap")
	}

	// 2. Restart coordinator in managed mode against the SAME SQLite DB.
	coordManaged := openWired("managed")
	if coordManaged.AutoApproveAllRoutes {
		t.Fatalf("managed mode must set AutoApproveAllRoutes=false")
	}

	// Existing device re-registers with existing routes + one newly advertised subnet:
	// existing approved routes stay, newly advertised subnet waits for admin approval.
	openwrt2, err := coordManaged.Register(ctx, core.RegisterInput{
		Meshnet:          1,
		Name:             "openwrt",
		NodeKey:          testPolicyKey(1),
		AdvertisedRoutes: []netip.Prefix{lan1, lan2, exitV4},
	})
	if err != nil {
		t.Fatalf("managed re-register openwrt: %v", err)
	}
	if !testHasPrefix(openwrt2.ApprovedRoutes, lan1) || !testHasPrefix(openwrt2.ApprovedRoutes, exitV4) {
		t.Fatalf("managed switch dropped existing approved routes: %v", openwrt2.ApprovedRoutes)
	}
	if testHasPrefix(openwrt2.ApprovedRoutes, lan2) {
		t.Fatalf("managed mode auto-approved new route %s: %v", lan2, openwrt2.ApprovedRoutes)
	}

	// Consumer sees existing lan1, does NOT see unapproved lan2.
	nm, err = coordManaged.NetMapFor(ctx, consumer.ID)
	if err != nil {
		t.Fatalf("managed netmap before approval: %v", err)
	}
	if !testPeerPublished(nm, openwrt.NodeKey, lan1) {
		t.Fatalf("existing route %s missing from peer netmap", lan1)
	}
	if testPeerPublished(nm, openwrt.NodeKey, lan2) {
		t.Fatalf("unapproved route %s leaked to peer netmap", lan2)
	}

	// Brand-new device in managed mode waits for approval on both subnet and exit.
	branch, err := coordManaged.Register(ctx, core.RegisterInput{
		Meshnet:          1,
		Name:             "branch-router",
		NodeKey:          testPolicyKey(3),
		AdvertisedRoutes: []netip.Prefix{lan3, exitV6},
	})
	if err != nil {
		t.Fatalf("managed register branch: %v", err)
	}
	if len(branch.ApprovedRoutes) != 0 {
		t.Fatalf("new device routes should wait for admin in managed mode, got %v", branch.ApprovedRoutes)
	}

	// Enabling persisted auto_approve_routes=true in managed mode auto-approves
	// new normal subnets while still requiring approval for new exit routes and
	// preserving existing approved exit routes.
	if err := coordManaged.UpdateSettings(ctx, 1, core.MeshnetSettings{AutoApproveRoutes: true}); err != nil {
		t.Fatalf("UpdateSettings(AutoApproveRoutes=true): %v", err)
	}

	// Restart managed coordinator to verify settings persist across restart.
	coordManaged2 := openWired("managed")
	gotSet, err := coordManaged2.SettingsFor(ctx, 1)
	if err != nil || !gotSet.AutoApproveRoutes {
		t.Fatalf("persisted setting after restart = %+v, err=%v; want AutoApproveRoutes=true", gotSet, err)
	}
	branch2, err := coordManaged2.Register(ctx, core.RegisterInput{
		Meshnet:          1,
		Name:             "branch-router",
		NodeKey:          testPolicyKey(3),
		AdvertisedRoutes: []netip.Prefix{lan3, exitV6},
	})
	if err != nil {
		t.Fatalf("managed auto_approve_routes re-register branch: %v", err)
	}
	if !testHasPrefix(branch2.ApprovedRoutes, lan3) {
		t.Fatalf("normal subnet should auto-approve when persisted AutoApproveRoutes=true, got %v", branch2.ApprovedRoutes)
	}
	if testHasPrefix(branch2.ApprovedRoutes, exitV6) {
		t.Fatalf("exit route must still wait for approval even when AutoApproveRoutes=true, got %v", branch2.ApprovedRoutes)
	}

	// Invalid policy value refuses to wire.
	t.Setenv("CALABI_COORD_SELFHOST_ROUTE_POLICY", "bogus")
	if _, _, err := wire(testPolicyLogger()); err == nil || !strings.Contains(err.Error(), "CALABI_COORD_SELFHOST_ROUTE_POLICY") {
		t.Fatalf("wire(bogus) err = %v, want CALABI_COORD_SELFHOST_ROUTE_POLICY error", err)
	}
}
