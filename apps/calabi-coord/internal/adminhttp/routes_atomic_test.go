package adminhttp_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"

	"github.com/calabinet/calabi/apps/calabi-coord/internal/adminhttp"
	"github.com/calabinet/calabi/apps/calabi-coord/internal/core"
)

func TestSingleRouteApproveRevokeConcurrencyAndEdgeCases(t *testing.T) {
	c := newContractCoord()
	c.Settings = core.NewMemSettingsStore()
	c.Presence = core.NewPresence()
	c.AliasIPAM = core.NewMemAliasIPAM()
	ctx := context.Background()

	lan1 := netip.MustParsePrefix("192.168.10.0/24")
	lan2 := netip.MustParsePrefix("192.168.20.0/24")
	exitV4 := netip.MustParsePrefix("0.0.0.0/0")

	router, err := c.Register(ctx, core.RegisterInput{
		Meshnet:          1,
		Name:             "openwrt",
		NodeKey:          ckey(1),
		AdvertisedRoutes: []netip.Prefix{lan1, lan2, exitV4},
	})
	if err != nil {
		t.Fatalf("register router: %v", err)
	}
	consumer, err := c.Register(ctx, core.RegisterInput{
		Meshnet: 1,
		Name:    "laptop",
		NodeKey: ckey(2),
	})
	if err != nil {
		t.Fatalf("register consumer: %v", err)
	}
	otherNetNode, err := c.Register(ctx, core.RegisterInput{
		Meshnet:          2,
		Name:             "other-net",
		NodeKey:          ckey(3),
		AdvertisedRoutes: []netip.Prefix{lan1},
	})
	if err != nil {
		t.Fatalf("register other-net node: %v", err)
	}

	h := adminhttp.New(c, core.NewNotifier(), slog.New(slog.NewTextHandler(io.Discard, nil)))

	postRoute := func(meshnet, nodeID int64, action, body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/admin/meshnets/"+itoa(meshnet)+"/nodes/"+itoa(nodeID)+"/routes/"+action, strings.NewReader(body))
		h.ServeHTTP(rr, req)
		return rr
	}

	// 1. Concurrent approvals of two distinct routes on the same device must both survive.
	var wg sync.WaitGroup
	errs := make(chan string, 2)
	for _, cidr := range []string{lan1.String(), lan2.String()} {
		cidr := cidr
		wg.Add(1)
		go func() {
			defer wg.Done()
			rr := postRoute(1, router.ID, "approve", `{"route":"`+cidr+`"}`)
			if rr.Code != http.StatusOK {
				errs <- cidr + ": status " + itoa(int64(rr.Code)) + " " + rr.Body.String()
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatalf("concurrent approve failed: %s", msg)
	}

	got, err := c.Nodes.Get(ctx, router.ID)
	if err != nil {
		t.Fatalf("get router: %v", err)
	}
	has := func(list []netip.Prefix, p netip.Prefix) bool {
		for _, x := range list {
			if x == p {
				return true
			}
		}
		return false
	}
	if !has(got.ApprovedRoutes, lan1) || !has(got.ApprovedRoutes, lan2) {
		t.Fatalf("concurrent approvals lost a route: approved=%v", got.ApprovedRoutes)
	}
	if has(got.ApprovedRoutes, exitV4) {
		t.Fatalf("exit route should remain unapproved: %v", got.ApprovedRoutes)
	}

	// Peer netmap sees both approved subnets and not the unapproved exit.
	nm, err := c.NetMapFor(ctx, consumer.ID)
	if err != nil {
		t.Fatalf("netmap: %v", err)
	}
	peerPublished := func(p netip.Prefix) bool {
		for _, peer := range nm.Peers {
			if peer.ID == router.ID && has(core.PublishedRoutes(&peer), p) {
				return true
			}
		}
		return false
	}
	if !peerPublished(lan1) || !peerPublished(lan2) || peerPublished(exitV4) {
		t.Fatalf("peer netmap mismatch after approve: lan1=%v lan2=%v exit=%v", peerPublished(lan1), peerPublished(lan2), peerPublished(exitV4))
	}

	// 2. Duplicate approve is idempotent and does not duplicate the CIDR.
	rr := postRoute(1, router.ID, "approve", `{"route":"192.168.10.0/24"}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("duplicate approve status = %d: %s", rr.Code, rr.Body.String())
	}
	var view struct {
		ApprovedRoutes []string `json:"approved_routes"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode view: %v", err)
	}
	if len(view.ApprovedRoutes) != 2 {
		t.Fatalf("duplicate approve changed count: %v", view.ApprovedRoutes)
	}

	// 3. Revoking one route removes only that route and leaves the other approved.
	rr = postRoute(1, router.ID, "revoke", `{"route":"192.168.10.0/24"}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("revoke status = %d: %s", rr.Code, rr.Body.String())
	}
	nm, err = c.NetMapFor(ctx, consumer.ID)
	if err != nil {
		t.Fatalf("netmap after revoke: %v", err)
	}
	if peerPublished(lan1) || !peerPublished(lan2) {
		t.Fatalf("peer netmap after revoking lan1: lan1=%v lan2=%v", peerPublished(lan1), peerPublished(lan2))
	}

	// Duplicate revoke is also idempotent.
	if rr := postRoute(1, router.ID, "revoke", `{"route":"192.168.10.0/24"}`); rr.Code != http.StatusOK {
		t.Fatalf("duplicate revoke status = %d: %s", rr.Code, rr.Body.String())
	}

	// 4. Device withdraws lan1 advertisement -> approving withdrawn route returns 400.
	if _, err := c.Register(ctx, core.RegisterInput{
		Meshnet:          1,
		Name:             "openwrt",
		NodeKey:          ckey(1),
		AdvertisedRoutes: []netip.Prefix{lan2, exitV4},
	}); err != nil {
		t.Fatalf("re-register withdrawing lan1: %v", err)
	}
	if rr := postRoute(1, router.ID, "approve", `{"route":"192.168.10.0/24"}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("approve withdrawn route status = %d, want 400", rr.Code)
	}

	// 5. Cross-meshnet access returns 404 (routes and meshnet-scoped disable/enable).
	if rr := postRoute(1, otherNetNode.ID, "approve", `{"route":"192.168.10.0/24"}`); rr.Code != http.StatusNotFound {
		t.Fatalf("cross-meshnet approve status = %d, want 404", rr.Code)
	}
	rrDis := httptest.NewRecorder()
	h.ServeHTTP(rrDis, httptest.NewRequest(http.MethodPost, "/admin/meshnets/1/nodes/"+itoa(otherNetNode.ID)+"/disable", nil))
	if rrDis.Code != http.StatusNotFound {
		t.Fatalf("cross-meshnet disable status = %d, want 404", rrDis.Code)
	}
	rrDisSelf := httptest.NewRecorder()
	h.ServeHTTP(rrDisSelf, httptest.NewRequest(http.MethodPost, "/admin/meshnets/1/nodes/"+itoa(router.ID)+"/disable", nil))
	if rrDisSelf.Code != http.StatusOK {
		t.Fatalf("meshnet-scoped disable status = %d, want 200", rrDisSelf.Code)
	}
	rrEnSelf := httptest.NewRecorder()
	h.ServeHTTP(rrEnSelf, httptest.NewRequest(http.MethodPost, "/admin/meshnets/1/nodes/"+itoa(router.ID)+"/enable", nil))
	if rrEnSelf.Code != http.StatusOK {
		t.Fatalf("meshnet-scoped enable status = %d, want 200", rrEnSelf.Code)
	}

	// 6. Malformed CIDR or unknown JSON field returns 400.
	if rr := postRoute(1, router.ID, "approve", `{"route":"not-a-cidr"}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad cidr status = %d, want 400", rr.Code)
	}
	if rr := postRoute(1, router.ID, "approve", `{"route":"192.168.20.0/24","extra":1}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d, want 400", rr.Code)
	}

	// 7. Atomic host alias approve & revoke + meshnet-scoped rename.
	hostReq := netip.MustParsePrefix("192.168.20.5/32")
	if _, err := c.Register(ctx, core.RegisterInput{
		Meshnet:           1,
		Name:              "openwrt",
		NodeKey:           ckey(1),
		AdvertisedRoutes:  []netip.Prefix{lan2, exitV4},
		HostAliasRequests: []netip.Prefix{hostReq},
	}); err != nil {
		t.Fatalf("register with host alias request: %v", err)
	}
	postAlias := func(meshnet, nodeID int64, action, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost,
			"/admin/meshnets/"+itoa(meshnet)+"/nodes/"+itoa(nodeID)+"/aliases/"+action,
			strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}
	// Approve requested host alias inside approved subnet lan2 (bare IP accepted).
	rrAlias := postAlias(1, router.ID, "approve", `{"host":"192.168.20.5"}`)
	if rrAlias.Code != http.StatusOK {
		t.Fatalf("approve alias status = %d: %s", rrAlias.Code, rrAlias.Body.String())
	}
	var aliasView struct {
		ApprovedAliasHosts []string `json:"approved_alias_hosts"`
		RouteAliases       []struct {
			Real  string `json:"real"`
			Alias string `json:"alias"`
			Host  bool   `json:"host"`
		} `json:"route_aliases"`
	}
	if err := json.Unmarshal(rrAlias.Body.Bytes(), &aliasView); err != nil {
		t.Fatalf("decode alias view: %v", err)
	}
	if len(aliasView.ApprovedAliasHosts) != 1 || aliasView.ApprovedAliasHosts[0] != "192.168.20.5/32" {
		t.Fatalf("approved_alias_hosts = %v, want [192.168.20.5/32]", aliasView.ApprovedAliasHosts)
	}
	if len(aliasView.RouteAliases) != 1 || aliasView.RouteAliases[0].Real != "192.168.20.5/32" || !aliasView.RouteAliases[0].Host || aliasView.RouteAliases[0].Alias == "" {
		t.Fatalf("route_aliases = %+v, want 1 allocated host alias", aliasView.RouteAliases)
	}
	// Revoke host alias releases it while preserving approved subnet lan2.
	rrAliasRev := postAlias(1, router.ID, "revoke", `{"host":"192.168.20.5/32"}`)
	if rrAliasRev.Code != http.StatusOK {
		t.Fatalf("revoke alias status = %d: %s", rrAliasRev.Code, rrAliasRev.Body.String())
	}
	aliasView.ApprovedAliasHosts = nil
	aliasView.RouteAliases = nil
	if err := json.Unmarshal(rrAliasRev.Body.Bytes(), &aliasView); err != nil {
		t.Fatalf("decode revoked alias view: %v", err)
	}
	if len(aliasView.ApprovedAliasHosts) != 0 || len(aliasView.RouteAliases) != 0 {
		t.Fatalf("expected alias cleared after revoke, got %+v", aliasView)
	}
	// Unrequested host alias returns 400; cross-meshnet returns 404.
	if rr := postAlias(1, router.ID, "approve", `{"host":"192.168.20.99/32"}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("unrequested alias status = %d, want 400", rr.Code)
	}
	if rr := postAlias(1, otherNetNode.ID, "approve", `{"host":"192.168.20.5/32"}`); rr.Code != http.StatusNotFound {
		t.Fatalf("cross-meshnet alias status = %d, want 404", rr.Code)
	}
	// Meshnet-scoped rename: cross-meshnet 404, same meshnet 200.
	renameReq := func(meshnet, nodeID int64, name string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost,
			"/admin/meshnets/"+itoa(meshnet)+"/nodes/"+itoa(nodeID)+"/name",
			strings.NewReader(`{"name":"`+name+`"}`))
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}
	if rr := renameReq(1, otherNetNode.ID, "hijack"); rr.Code != http.StatusNotFound {
		t.Fatalf("cross-meshnet rename status = %d, want 404", rr.Code)
	}
	if rr := renameReq(1, router.ID, "openwrt-lab"); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"openwrt-lab"`) {
		t.Fatalf("scoped rename status = %d: %s", rr.Code, rr.Body.String())
	}
}
