package coordclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestClientPinsMeshnetAndAuthHeader(t *testing.T) {
	var seenPaths []string
	var seenAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.Method+" "+r.URL.Path)
		seenAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/admin/meshnets/7/nodes":
			_ = json.NewEncoder(w).Encode([]Node{{ID: 3, Meshnet: 7, Name: "openwrt"}})
		case "/admin/meshnets/7/settings":
			_ = json.NewEncoder(w).Encode(MeshnetSettings{AutoApproveRoutes: false})
		case "/admin/meshnets/7/nodes/3/routes/approve":
			_ = json.NewEncoder(w).Encode(Node{ID: 3, Meshnet: 7, Name: "openwrt", ApprovedRoutes: []string{"192.168.1.0/24"}})
		case "/admin/meshnets/7/nodes/3/routes/revoke":
			http.Error(w, "node not found in this meshnet", http.StatusNotFound)
		default:
			http.Error(w, "unexpected path", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c, err := New(srv.URL, "secret-tok", 7)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()

	nodes, err := c.ListNodes(ctx)
	if err != nil || len(nodes) != 1 || nodes[0].ID != 3 {
		t.Fatalf("ListNodes = (%+v, %v)", nodes, err)
	}
	if _, err := c.GetSettings(ctx); err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	updated, err := c.ApproveRoute(ctx, 3, netip.MustParsePrefix("192.168.1.42/24"))
	if err != nil || len(updated.ApprovedRoutes) != 1 {
		t.Fatalf("ApproveRoute = (%+v, %v)", updated, err)
	}
	_, err = c.RevokeRoute(ctx, 3, netip.MustParsePrefix("192.168.1.0/24"))
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		t.Fatalf("RevokeRoute err = %v, want 404 APIError", err)
	}
	if seenAuth != "Bearer secret-tok" {
		t.Fatalf("Authorization = %q", seenAuth)
	}
	wantPaths := []string{
		"GET /admin/meshnets/7/nodes",
		"GET /admin/meshnets/7/settings",
		"POST /admin/meshnets/7/nodes/3/routes/approve",
		"POST /admin/meshnets/7/nodes/3/routes/revoke",
	}
	if len(seenPaths) != len(wantPaths) {
		t.Fatalf("paths = %v, want %v", seenPaths, wantPaths)
	}
	for i := range wantPaths {
		if seenPaths[i] != wantPaths[i] {
			t.Fatalf("path[%d] = %q, want %q", i, seenPaths[i], wantPaths[i])
		}
	}
}

func TestNormalizeBaseURL(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1:9500":         "http://127.0.0.1:9500",
		":9500":                  "http://127.0.0.1:9500",
		"0.0.0.0:9500":           "http://127.0.0.1:9500",
		"http://127.0.0.1:9500/": "http://127.0.0.1:9500",
	}
	for in, want := range cases {
		if got := normalizeBaseURL(in); got != want {
			t.Errorf("normalizeBaseURL(%q) = %q, want %q", in, got, want)
		}
	}
}
