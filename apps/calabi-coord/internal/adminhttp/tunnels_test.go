package adminhttp_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/calabi-coord/internal/adminhttp"
	"github.com/calabinet/calabi/apps/calabi-coord/internal/core"
)

type staticEdgeDir []core.Edge

func (s staticEdgeDir) Edges() []core.Edge { return s }

type memTunnelUsage struct {
	rows []core.TunnelUsage
}

func (m *memTunnelUsage) AddTunnelUsage(_ context.Context, rows []core.TunnelUsage) error {
	m.rows = append(m.rows, rows...)
	return nil
}

func (m *memTunnelUsage) TunnelBytesByHour(_ context.Context, t core.MeshnetID, from, to time.Time) (map[time.Time]int64, error) {
	out := map[time.Time]int64{}
	for _, r := range m.rows {
		if r.Meshnet == t && !r.Hour.Before(from) && r.Hour.Before(to) {
			out[r.Hour] += r.BytesIn + r.BytesOut
		}
	}
	return out, nil
}

func (m *memTunnelUsage) TunnelBytesSince(_ context.Context, t core.MeshnetID, since time.Time) (map[core.TunnelKey]int64, error) {
	out := map[core.TunnelKey]int64{}
	for _, r := range m.rows {
		if r.Meshnet == t && !r.Hour.Before(since) {
			out[core.TunnelKey{NodeID: r.NodeID, Name: r.Name}] += r.BytesIn + r.BytesOut
		}
	}
	return out, nil
}

func (m *memTunnelUsage) PurgeTunnelUsageBefore(_ context.Context, _ time.Time) (int, error) {
	return 0, nil
}

func TestListTunnelsAndTrafficUsage(t *testing.T) {
	c := newContractCoord()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c.RelayGrants = &core.SigningRelayGrantIssuer{Key: priv}
	c.Tunnels = core.NewMemTunnelStore()
	c.TunnelUsage = &memTunnelUsage{}
	c.PlatformSettings = core.NewMemPlatformSettingStore()
	c.Edges = staticEdgeDir{{Addr: "edge.example.com:7000", Pin: "sha256:abc123"}}

	ctx := context.Background()
	node, err := c.Register(ctx, core.RegisterInput{
		Meshnet:  1,
		Name:     "home-nas",
		NodeKey:  [32]byte{1, 2, 3},
		DiscoKey: [32]byte{4, 5, 6},
	})
	if err != nil {
		t.Fatalf("register node: %v", err)
	}
	now := time.Now().UTC()
	if err := c.ReportTunnels(ctx, node, []core.TunnelReport{
		{
			Name:       "nas-web",
			Type:       "https",
			PublicAddr: "https://nas.example.com",
			LocalAddr:  "127.0.0.1:5000",
			Status:     "online",
			BytesIn:    4096,
			BytesOut:   8192,
		},
	}, now); err != nil {
		t.Fatalf("report tunnels: %v", err)
	}

	h := adminhttp.New(c, core.NewNotifier(), slog.New(slog.NewTextHandler(io.Discard, nil)))

	// GET /tunnels
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/admin/meshnets/1/tunnels", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET tunnels status = %d (%s)", rr.Code, rr.Body.String())
	}
	var tResp struct {
		Supported   bool             `json:"supported"`
		HasGrantKey bool             `json:"has_grant_key"`
		Edges       []map[string]any `json:"edges"`
		Tunnels     []map[string]any `json:"tunnels"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &tResp); err != nil {
		t.Fatalf("decode tunnels: %v", err)
	}
	if !tResp.Supported || !tResp.HasGrantKey {
		t.Fatalf("supported=%v has_grant_key=%v, want both true", tResp.Supported, tResp.HasGrantKey)
	}
	if len(tResp.Edges) != 1 || tResp.Edges[0]["addr"] != "edge.example.com:7000" || tResp.Edges[0]["trust"] != "pinned" {
		t.Fatalf("edges = %+v", tResp.Edges)
	}
	if len(tResp.Tunnels) != 1 {
		t.Fatalf("tunnels = %+v, want 1", tResp.Tunnels)
	}
	if tResp.Tunnels[0]["name"] != "nas-web" || tResp.Tunnels[0]["node_name"] != "home-nas" || tResp.Tunnels[0]["traffic_30d"] != float64(12288) {
		t.Fatalf("tunnel[0] = %+v", tResp.Tunnels[0])
	}

	// GET /traffic
	rr2 := httptest.NewRecorder()
	h.ServeHTTP(rr2, httptest.NewRequest(http.MethodGet, "/admin/meshnets/1/traffic?days=14&offset_min=480", nil))
	if rr2.Code != http.StatusOK {
		t.Fatalf("GET traffic status = %d (%s)", rr2.Code, rr2.Body.String())
	}
	var uResp struct {
		Unavailable      string           `json:"unavailable"`
		RelayNotRecorded bool             `json:"relay_not_recorded"`
		MonthTunnel      int64            `json:"month_tunnel"`
		Days             []map[string]any `json:"days"`
	}
	if err := json.Unmarshal(rr2.Body.Bytes(), &uResp); err != nil {
		t.Fatalf("decode traffic: %v", err)
	}
	if uResp.Unavailable != "" {
		t.Fatalf("unavailable = %q, want empty", uResp.Unavailable)
	}
	if uResp.MonthTunnel != 12288 {
		t.Fatalf("month_tunnel = %d, want 12288", uResp.MonthTunnel)
	}
	if len(uResp.Days) != 14 {
		t.Fatalf("len(days) = %d, want 14", len(uResp.Days))
	}

	// PUT /tunnels/settings & per-node disable/enable
	rrSet := httptest.NewRecorder()
	h.ServeHTTP(rrSet, httptest.NewRequest(http.MethodPut, "/admin/meshnets/1/tunnels/settings", strings.NewReader(`{"enabled":false,"max_tunnels_per_node":12}`)))
	if rrSet.Code != http.StatusOK {
		t.Fatalf("PUT tunnels/settings = %d (%s)", rrSet.Code, rrSet.Body.String())
	}
	if allowed, _ := c.EndpointsAllowedFor(ctx, node.ID); allowed {
		t.Fatalf("expected endpoints disallowed globally")
	}
	rrSet2 := httptest.NewRecorder()
	h.ServeHTTP(rrSet2, httptest.NewRequest(http.MethodPut, "/admin/meshnets/1/tunnels/settings", strings.NewReader(`{"enabled":true,"max_tunnels_per_node":12}`)))
	if rrSet2.Code != http.StatusOK {
		t.Fatalf("PUT tunnels/settings re-enable = %d", rrSet2.Code)
	}
	rrNodeDis := httptest.NewRecorder()
	h.ServeHTTP(rrNodeDis, httptest.NewRequest(http.MethodPost, "/admin/meshnets/1/tunnels/nodes/1/disable", nil))
	if rrNodeDis.Code != http.StatusOK {
		t.Fatalf("POST node endpoints disable = %d (%s)", rrNodeDis.Code, rrNodeDis.Body.String())
	}
	if allowed, _ := c.EndpointsAllowedFor(ctx, node.ID); allowed {
		t.Fatalf("expected endpoints disallowed for node 1")
	}
	rrNodeEn := httptest.NewRecorder()
	h.ServeHTTP(rrNodeEn, httptest.NewRequest(http.MethodPost, "/admin/meshnets/1/tunnels/nodes/1/enable", nil))
	if rrNodeEn.Code != http.StatusOK {
		t.Fatalf("POST node endpoints enable = %d (%s)", rrNodeEn.Code, rrNodeEn.Body.String())
	}
	if allowed, _ := c.EndpointsAllowedFor(ctx, node.ID); !allowed {
		t.Fatalf("expected endpoints allowed again for node 1")
	}

	// Report an offline tunnel and purge offline
	if err := c.ReportTunnels(ctx, node, []core.TunnelReport{
		{Name: "nas-web", Type: "https", PublicAddr: "https://nas.example.com", LocalAddr: "127.0.0.1:5000", Status: "online"},
		{Name: "old-ssh", Type: "tcp", PublicAddr: "edge.example.com:20001", LocalAddr: "127.0.0.1:22", Status: "offline"},
	}, now); err != nil {
		t.Fatalf("report tunnels 2: %v", err)
	}
	rrPurge := httptest.NewRecorder()
	h.ServeHTTP(rrPurge, httptest.NewRequest(http.MethodPost, "/admin/meshnets/1/tunnels/purge-offline", nil))
	if rrPurge.Code != http.StatusOK || !strings.Contains(rrPurge.Body.String(), `"removed":1`) {
		t.Fatalf("POST purge-offline = %d (%s)", rrPurge.Code, rrPurge.Body.String())
	}
	rrDel := httptest.NewRecorder()
	h.ServeHTTP(rrDel, httptest.NewRequest(http.MethodPost, "/admin/meshnets/1/tunnels/delete", strings.NewReader(`{"node_id":1,"name":"nas-web"}`)))
	if rrDel.Code != http.StatusOK {
		t.Fatalf("POST delete tunnel = %d (%s)", rrDel.Code, rrDel.Body.String())
	}
}
