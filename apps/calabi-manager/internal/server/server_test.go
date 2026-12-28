package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/calabi-manager/internal/auth"
	"github.com/calabinet/calabi/apps/calabi-manager/internal/coordclient"
	"github.com/calabinet/calabi/apps/calabi-manager/internal/web"
)

// fakeCoord simulates coordinator's private mesh-admin HTTP surface with
// per-meshnet locking, atomic single-route approve/revoke, device/service/
// invite/settings endpoints, and bearer token auth.
type fakeCoord struct {
	token string

	mu         sync.Mutex
	settings   map[int64]coordclient.MeshnetSettings
	nodes      map[int64]*coordclient.Node
	keys       map[int64]*coordclient.AuthKey
	epSettings coordclient.EndpointSettings
	nextKey    int64
	nextSvc    int64
	tlsInfo    coordclient.ListenerTLS
	failAuth   bool
	removed    string // how the last device was removed
	names      []map[string]any
	enforced   bool
	oldCoord   bool // it does not know who addresses belong to
}

func newFakeCoord(token string) *fakeCoord {
	return &fakeCoord{
		token: token,
		settings: map[int64]coordclient.MeshnetSettings{
			1: {AutoApproveRoutes: false, AliasAddrBudget: 512, ConnRecordsDisabled: true},
		},
		epSettings: coordclient.EndpointSettings{Enabled: true, DisabledNodeIDs: []int64{}},
		nodes: map[int64]*coordclient.Node{
			10: {
				ID:                10,
				Meshnet:           1,
				Name:              "openwrt-home",
				HostName:          "OpenWrt",
				OS:                "linux",
				Overlay:           "100.64.0.10",
				DERPHome:          "self",
				Online:            true,
				Approved:          true,
				AdvertisedRoutes:  []string{"192.168.10.0/24", "192.168.20.0/24", "0.0.0.0/0"},
				ApprovedRoutes:    []string{},
				HostAliasRequests: []string{"192.168.20.5/32"},
				Services: []coordclient.Service{
					{ID: 501, Name: "ssh", Proto: "tcp", Port: 22, Source: "node", Approved: false},
				},
			},
			11: {
				ID:       11,
				Meshnet:  1,
				Name:     "new-laptop",
				OS:       "windows",
				Overlay:  "100.64.0.11",
				Online:   true,
				Approved: false,
			},
			99: {
				ID:               99,
				Meshnet:          2,
				Name:             "other-org-router",
				Overlay:          "100.64.0.99",
				Online:           true,
				Approved:         true,
				AdvertisedRoutes: []string{"10.99.0.0/24"},
				ApprovedRoutes:   []string{},
			},
		},
		keys:    map[int64]*coordclient.AuthKey{},
		nextKey: 1,
		nextSvc: 600,
		tlsInfo: coordclient.ListenerTLS{Mode: "self-signed", Pin: "sha256:abcdef123456"},
	}
}

func (f *fakeCoord) handler() http.Handler {
	mux := http.NewServeMux()
	checkAuth := func(w http.ResponseWriter, r *http.Request) bool {
		f.mu.Lock()
		fail := f.failAuth
		f.mu.Unlock()
		if fail || r.Header.Get("Authorization") != "Bearer "+f.token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return false
		}
		return true
	}
	cloneNode := func(n *coordclient.Node) coordclient.Node {
		cp := *n
		cp.AdvertisedRoutes = append([]string(nil), n.AdvertisedRoutes...)
		cp.ApprovedRoutes = append([]string(nil), n.ApprovedRoutes...)
		cp.Services = append([]coordclient.Service(nil), n.Services...)
		return cp
	}

	mux.HandleFunc("GET /admin/tls", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		writeJSON(w, http.StatusOK, f.tlsInfo)
	})
	mux.HandleFunc("GET /admin/meshnets/{id}/nodes", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		meshnet, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		f.mu.Lock()
		defer f.mu.Unlock()
		var out []coordclient.Node
		for _, n := range f.nodes {
			if n.Meshnet == meshnet {
				out = append(out, cloneNode(n))
			}
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("GET /admin/meshnets/{id}/settings", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		meshnet, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		f.mu.Lock()
		set := f.settings[meshnet]
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, set)
	})
	mux.HandleFunc("PUT /admin/meshnets/{id}/settings", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		meshnet, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		var in coordclient.MeshnetSettings
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.settings[meshnet] = in
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, in)
	})

	handleRoute := func(approve bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !checkAuth(w, r) {
				return
			}
			meshnet, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
			nodeID, _ := strconv.ParseInt(r.PathValue("nodeID"), 10, 64)
			var body struct {
				Route string `json:"route"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			pfx, err := netip.ParsePrefix(body.Route)
			if err != nil {
				http.Error(w, "bad route", http.StatusBadRequest)
				return
			}
			route := pfx.Masked().String()

			f.mu.Lock()
			defer f.mu.Unlock()
			n, ok := f.nodes[nodeID]
			if !ok || n.Meshnet != meshnet {
				http.Error(w, "node not found in this meshnet", http.StatusNotFound)
				return
			}
			advertised := false
			for _, a := range n.AdvertisedRoutes {
				if a == route {
					advertised = true
					break
				}
			}
			if approve && !advertised {
				http.Error(w, "core: route not advertised by node: "+route, http.StatusBadRequest)
				return
			}
			var next []string
			found := false
			for _, a := range n.ApprovedRoutes {
				if a == route {
					if approve {
						found = true
						next = append(next, a)
					}
					continue
				}
				next = append(next, a)
			}
			if approve && !found {
				next = append(next, route)
			}
			n.ApprovedRoutes = next
			writeJSON(w, http.StatusOK, cloneNode(n))
		}
	}
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/routes/approve", handleRoute(true))
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/routes/revoke", handleRoute(false))

	handleAlias := func(approve bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !checkAuth(w, r) {
				return
			}
			meshnet, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
			nodeID, _ := strconv.ParseInt(r.PathValue("nodeID"), 10, 64)
			var body struct {
				Host string `json:"host"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			defer f.mu.Unlock()
			n, ok := f.nodes[nodeID]
			if !ok || n.Meshnet != meshnet {
				http.Error(w, "node not found in this meshnet", http.StatusNotFound)
				return
			}
			if approve {
				n.ApprovedAliasHosts = []string{body.Host}
				n.RouteAliases = []coordclient.RouteAlias{{Real: body.Host, Alias: "100.96.0.1/32", Host: true}}
			} else {
				n.ApprovedAliasHosts = nil
				n.RouteAliases = nil
			}
			writeJSON(w, http.StatusOK, cloneNode(n))
		}
	}
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/aliases/approve", handleAlias(true))
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/aliases/revoke", handleAlias(false))

	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/name", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		meshnet, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		nodeID, _ := strconv.ParseInt(r.PathValue("nodeID"), 10, 64)
		var body struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		n, ok := f.nodes[nodeID]
		if !ok || n.Meshnet != meshnet {
			http.Error(w, "node not found in this meshnet", http.StatusNotFound)
			return
		}
		n.Name = body.Name
		writeJSON(w, http.StatusOK, cloneNode(n))
	})

	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/tags", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		meshnet, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		nodeID, _ := strconv.ParseInt(r.PathValue("nodeID"), 10, 64)
		var body struct {
			Tags []string `json:"tags"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		n, ok := f.nodes[nodeID]
		if !ok || n.Meshnet != meshnet {
			http.Error(w, "node not found in this meshnet", http.StatusNotFound)
			return
		}
		n.Tags = append([]string(nil), body.Tags...)
		writeJSON(w, http.StatusOK, cloneNode(n))
	})

	mux.HandleFunc("DELETE /admin/meshnets/{id}/nodes/{nodeID}", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		meshnet, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		nodeID, _ := strconv.ParseInt(r.PathValue("nodeID"), 10, 64)
		f.mu.Lock()
		defer f.mu.Unlock()
		n, ok := f.nodes[nodeID]
		if !ok || n.Meshnet != meshnet {
			http.Error(w, "node not found in this meshnet", http.StatusNotFound)
			return
		}
		delete(f.nodes, nodeID)
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/remove", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		nodeID, _ := strconv.ParseInt(r.PathValue("nodeID"), 10, 64)
		if f.oldCoord || f.nodes[nodeID] == nil {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		f.removed = string(raw)
		delete(f.nodes, nodeID)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /admin/endpoint-names", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.oldCoord {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"enforced": f.enforced, "enforced_by": "2026-01-02T03:14:05Z", "names": f.names})
	})
	mux.HandleFunc("POST /admin/endpoint-names", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Action, Name, Expected string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case req.Action == "enforce":
			http.Error(w, "no edge is asking this coordinator", http.StatusConflict)
		case req.Expected != "v1":
			http.Error(w, "this address has changed since it was listed", http.StatusConflict)
		default:
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		}
	})

	mux.HandleFunc("GET /admin/meshnets/{id}/usage", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		writeJSON(w, http.StatusOK, coordclient.SeatUsage{
			Meshnet:          1,
			SeatsUsed:        2,
			NodesTotal:       2,
			AliasUsedAddrs:   1,
			AliasBudgetAddrs: f.settings[1].AliasAddrBudget,
		})
	})

	mux.HandleFunc("POST /admin/meshnets/{id}/services", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		meshnet, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		var in coordclient.CreateServiceRequest
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		defer f.mu.Unlock()
		n, ok := f.nodes[in.NodeID]
		if !ok || n.Meshnet != meshnet {
			http.Error(w, "node not found in this meshnet", http.StatusNotFound)
			return
		}
		svc := coordclient.Service{
			ID: f.nextSvc, Name: in.Name, Proto: in.Proto, Port: in.Port, Target: in.Target, Note: in.Note,
			Approved: true, Source: "console",
		}
		f.nextSvc++
		n.Services = append(n.Services, svc)
		writeJSON(w, http.StatusCreated, svc)
	})

	mux.HandleFunc("DELETE /admin/meshnets/{id}/services/{svcID}", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		meshnet, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		svcID, _ := strconv.ParseInt(r.PathValue("svcID"), 10, 64)
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, n := range f.nodes {
			if n.Meshnet != meshnet {
				continue
			}
			for i, s := range n.Services {
				if s.ID == svcID {
					n.Services = append(n.Services[:i], n.Services[i+1:]...)
					w.WriteHeader(http.StatusNoContent)
					return
				}
			}
		}
		http.Error(w, "service not found", http.StatusNotFound)
	})

	handleNodeFlag := func(field string, val bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !checkAuth(w, r) {
				return
			}
			meshnet, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
			nodeID, _ := strconv.ParseInt(r.PathValue("nodeID"), 10, 64)
			f.mu.Lock()
			defer f.mu.Unlock()
			n, ok := f.nodes[nodeID]
			if !ok || n.Meshnet != meshnet {
				http.Error(w, "node not found in this meshnet", http.StatusNotFound)
				return
			}
			switch field {
			case "approved":
				n.Approved = val
			case "mesh_disabled":
				n.MeshDisabled = val
			default:
				n.Disabled = val
			}
			writeJSON(w, http.StatusOK, cloneNode(n))
		}
	}
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/approve", handleNodeFlag("approved", true))
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/unapprove", handleNodeFlag("approved", false))
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/disable", handleNodeFlag("disabled", true))
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/enable", handleNodeFlag("disabled", false))
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/mesh/disable", handleNodeFlag("mesh_disabled", true))
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/mesh/enable", handleNodeFlag("mesh_disabled", false))

	handleSvc := func(approved bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !checkAuth(w, r) {
				return
			}
			meshnet, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
			svcID, _ := strconv.ParseInt(r.PathValue("svcID"), 10, 64)
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, n := range f.nodes {
				if n.Meshnet != meshnet {
					continue
				}
				for i := range n.Services {
					if n.Services[i].ID == svcID {
						n.Services[i].Approved = approved
						writeJSON(w, http.StatusOK, n.Services[i])
						return
					}
				}
			}
			http.Error(w, "service not found in this meshnet", http.StatusNotFound)
		}
	}
	mux.HandleFunc("POST /admin/meshnets/{id}/services/{svcID}/approve", handleSvc(true))
	mux.HandleFunc("POST /admin/meshnets/{id}/services/{svcID}/unapprove", handleSvc(false))

	mux.HandleFunc("GET /admin/meshnets/{id}/authkeys", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		items := make([]coordclient.AuthKey, 0, len(f.keys))
		for _, k := range f.keys {
			cp := *k
			cp.Key = ""
			items = append(items, cp)
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	})
	mux.HandleFunc("POST /admin/meshnets/{id}/authkeys", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		var in coordclient.CreateAuthKeyRequest
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		defer f.mu.Unlock()
		id := f.nextKey
		f.nextKey++
		maxUses := 1
		if in.Reusable {
			maxUses = 0
		} else if in.MaxUses != nil {
			maxUses = *in.MaxUses
		}
		var exp int64
		if !in.NoExpiry {
			sec := int64(86400)
			if in.ExpiresInSeconds != nil {
				sec = *in.ExpiresInSeconds
			}
			exp = time.Now().Add(time.Duration(sec) * time.Second).UnixMilli()
		}
		secret := "ck_testsecret_" + strconv.FormatInt(id, 10)
		k := &coordclient.AuthKey{
			ID:          id,
			Prefix:      "ck_test",
			Tags:        in.Tags,
			MaxUses:     maxUses,
			ExpiresAtMS: exp,
			CreatedAtMS: time.Now().UnixMilli(),
			Note:        in.Note,
			Key:         secret,
		}
		f.keys[id] = k
		writeJSON(w, http.StatusCreated, k)
	})
	mux.HandleFunc("DELETE /admin/meshnets/{id}/authkeys/{keyID}", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		keyID, _ := strconv.ParseInt(r.PathValue("keyID"), 10, 64)
		f.mu.Lock()
		defer f.mu.Unlock()
		k, ok := f.keys[keyID]
		if !ok {
			http.Error(w, "auth key not found", http.StatusNotFound)
			return
		}
		k.RevokedAtMS = time.Now().UnixMilli()
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /admin/meshnets/{id}/tunnels", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		f.mu.Lock()
		epSet := f.epSettings
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, coordclient.TunnelList{
			Supported:   true,
			HasGrantKey: true,
			Edges: []coordclient.EdgeEndpoint{
				{Addr: "edge.selfhosted.example:7000", Pin: "sha256:edgepin123", Trust: "pinned"},
			},
			Tunnels: []coordclient.TunnelItem{
				{
					ID:         1,
					NodeID:     10,
					NodeName:   "openwrt-lab",
					NodeOnline: true,
					Name:       "home-web",
					Type:       "https",
					PublicAddr: "https://home.selfhosted.example",
					LocalAddr:  "127.0.0.1:8080",
					Status:     "online",
					Traffic30d: 65536,
					FirstSeen:  "2026-12-01T00:00:00Z",
					ReportedAt: "2026-12-02T12:00:00Z",
				},
			},
			Settings: epSet,
		})
	})
	mux.HandleFunc("PUT /admin/meshnets/{id}/tunnels/settings", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		var in coordclient.EndpointSettings
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.DisabledNodeIDs == nil {
			in.DisabledNodeIDs = []int64{}
		}
		f.mu.Lock()
		f.epSettings = in
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, in)
	})
	handleNodeEpToggle := func(enable bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !checkAuth(w, r) {
				return
			}
			nid, _ := strconv.ParseInt(r.PathValue("nodeID"), 10, 64)
			f.mu.Lock()
			defer f.mu.Unlock()
			next := make([]int64, 0, len(f.epSettings.DisabledNodeIDs))
			for _, id := range f.epSettings.DisabledNodeIDs {
				if id != nid {
					next = append(next, id)
				}
			}
			if !enable {
				next = append(next, nid)
			}
			f.epSettings.DisabledNodeIDs = next
			writeJSON(w, http.StatusOK, f.epSettings)
		}
	}
	mux.HandleFunc("POST /admin/meshnets/{id}/tunnels/nodes/{nodeID}/enable", handleNodeEpToggle(true))
	mux.HandleFunc("POST /admin/meshnets/{id}/tunnels/nodes/{nodeID}/disable", handleNodeEpToggle(false))
	mux.HandleFunc("POST /admin/meshnets/{id}/tunnels/delete", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /admin/meshnets/{id}/tunnels/purge-offline", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": 1})
	})
	mux.HandleFunc("GET /admin/meshnets/{id}/traffic", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		writeJSON(w, http.StatusOK, coordclient.TrafficUsage{
			MonthFrom:   "2026-12-01T00:00:00Z",
			MonthTo:     "2027-01-01T00:00:00Z",
			MonthTunnel: 65536,
			MonthRelay:  4096,
			Days: []coordclient.TrafficDay{
				{Start: "2026-12-01T00:00:00Z", Bytes: 24576},
				{Start: "2026-12-02T00:00:00Z", Bytes: 45056},
			},
		})
	})

	return mux
}

func TestManagerAcceptanceFlows(t *testing.T) {
	const coordToken = "coord-secret-token"
	fc := newFakeCoord(coordToken)
	coordSrv := httptest.NewServer(fc.handler())
	defer coordSrv.Close()

	dataDir := t.TempDir()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	buildManager := func() http.Handler {
		t.Helper()
		st, err := auth.Open(dataDir, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		cc, err := coordclient.New(coordSrv.URL, coordToken, 1)
		if err != nil {
			t.Fatal(err)
		}
		return New(Config{
			Auth:       st,
			Coord:      cc,
			PublicAddr: "mesh.example.com:7012",
			StaticFS:   web.StaticFS(),
			SessionTTL: time.Hour,
			Logger:     logger,
		})
	}

	h := buildManager()

	doReq := func(handler http.Handler, method, path, body, origin, csrf string, cookie *http.Cookie) *httptest.ResponseRecorder {
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, "http://127.0.0.1:9510"+path, rd)
		req.Host = "127.0.0.1:9510"
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if csrf != "" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}

	const sameOrigin = "http://127.0.0.1:9510"

	// 1. Embedded UI serves with security headers.
	rr := doReq(h, http.MethodGet, "/", "", "", "", nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Calabi Manager") {
		t.Fatalf("GET / = %d", rr.Code)
	}
	if rr.Header().Get("X-Frame-Options") != "DENY" || rr.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers: %v", rr.Header())
	}

	// 2. Uninitialized state reported; unauthenticated API access returns 401.
	rr = doReq(h, http.MethodGet, "/api/auth/me", "", "", "", nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"initialized":false`) {
		t.Fatalf("GET /api/auth/me uninitialized = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(h, http.MethodGet, "/api/overview", "", "", "", nil); rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/overview = %d, want 401", rr.Code)
	}
	if rr := doReq(h, http.MethodPost, "/api/routes/approve", `{"node_id":10,"route":"192.168.10.0/24"}`, sameOrigin, "x", nil); rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST approve = %d, want 401", rr.Code)
	}

	// 3. Initialize admin credentials and sign in.
	st, err := auth.Open(dataDir, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.InitAdmin("admin", "manager-secret-password"); err != nil {
		t.Fatal(err)
	}

	// Cross-origin login rejected.
	if rr := doReq(h, http.MethodPost, "/api/auth/login", `{"username":"admin","password":"manager-secret-password"}`, "https://evil.example", "", nil); rr.Code != http.StatusForbidden {
		t.Fatalf("cross-origin login = %d, want 403", rr.Code)
	}

	rr = doReq(h, http.MethodPost, "/api/auth/login", `{"username":"admin","password":"manager-secret-password"}`, sameOrigin, "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("login = %d %s", rr.Code, rr.Body.String())
	}
	var sessionCookie *http.Cookie
	for _, c := range rr.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessionCookie = c
		}
	}
	if sessionCookie == nil || !sessionCookie.HttpOnly {
		t.Fatalf("expected HttpOnly session cookie, got %+v", sessionCookie)
	}
	var loginResp struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &loginResp); err != nil || loginResp.CSRFToken == "" {
		t.Fatalf("login response missing csrf_token: %s", rr.Body.String())
	}

	// 4. Overview: subnets, exits, devices, services, and invites supported.
	rr = doReq(h, http.MethodGet, "/api/overview", "", "", "", sessionCookie)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/overview = %d %s", rr.Code, rr.Body.String())
	}
	var listed overviewResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if len(listed.Subnets) != 2 || len(listed.Exits) != 1 || len(listed.Devices) != 2 || len(listed.Services) != 1 || !listed.InvitesSupported {
		t.Fatalf("unexpected overview counts: subnets=%d exits=%d devices=%d services=%d invites_supported=%v",
			len(listed.Subnets), len(listed.Exits), len(listed.Devices), len(listed.Services), listed.InvitesSupported)
	}
	if listed.Exits[0].Route != "0.0.0.0/0" || !listed.Exits[0].IsExit {
		t.Fatalf("unexpected exit item: %+v", listed.Exits[0])
	}
	if !listed.Services[0].NodeApproved || listed.Services[0].NodeDisabled {
		t.Fatalf("unexpected service node status flags: %+v", listed.Services[0])
	}
	var dev10 *deviceItem
	for i := range listed.Devices {
		if listed.Devices[i].ID == 10 {
			dev10 = &listed.Devices[i]
		}
	}
	if dev10 == nil || dev10.DERPHome != "self" || len(dev10.HostAliasRequests) != 1 {
		t.Fatalf("unexpected device 10 extended fields: %+v", dev10)
	}

	// 5. Missing/bad CSRF and cross-origin write requests are rejected with 403.
	if rr := doReq(h, http.MethodPost, "/api/routes/approve", `{"node_id":10,"route":"192.168.10.0/24"}`, sameOrigin, "", sessionCookie); rr.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF = %d, want 403", rr.Code)
	}
	if rr := doReq(h, http.MethodPost, "/api/routes/approve", `{"node_id":10,"route":"192.168.10.0/24"}`, "https://evil.example", loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusForbidden {
		t.Fatalf("cross-origin approve = %d, want 403", rr.Code)
	}

	// 6. Concurrent approvals of two routes on the same device compose cleanly.
	var wg sync.WaitGroup
	errCh := make(chan string, 2)
	for _, cidr := range []string{"192.168.10.0/24", "192.168.20.0/24"} {
		cidr := cidr
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := doReq(h, http.MethodPost, "/api/routes/approve", `{"node_id":10,"route":"`+cidr+`"}`, sameOrigin, loginResp.CSRFToken, sessionCookie)
			if res.Code != http.StatusOK {
				errCh <- cidr + ": " + strconv.Itoa(res.Code) + " " + res.Body.String()
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for msg := range errCh {
		t.Fatalf("concurrent approve failed: %s", msg)
	}
	rr = doReq(h, http.MethodGet, "/api/routes", "", "", "", sessionCookie)
	_ = json.Unmarshal(rr.Body.Bytes(), &listed)
	if listed.Summary.ApprovedSubnets != 2 || listed.Summary.PendingSubnets != 0 {
		t.Fatalf("after concurrent approve summary = %+v", listed.Summary)
	}

	// 7. Duplicate approve and revoke are idempotent.
	if rr := doReq(h, http.MethodPost, "/api/routes/approve", `{"node_id":10,"route":"192.168.10.0/24"}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK {
		t.Fatalf("duplicate approve = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(h, http.MethodPost, "/api/routes/revoke", `{"node_id":10,"route":"192.168.10.0/24"}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK {
		t.Fatalf("revoke = %d %s", rr.Code, rr.Body.String())
	}

	// 8. Device withdraws advertisement -> approving withdrawn route returns 400 route_not_advertised.
	fc.mu.Lock()
	fc.nodes[10].AdvertisedRoutes = []string{"192.168.20.0/24", "0.0.0.0/0"}
	fc.mu.Unlock()
	rr = doReq(h, http.MethodPost, "/api/routes/approve", `{"node_id":10,"route":"192.168.10.0/24"}`, sameOrigin, loginResp.CSRFToken, sessionCookie)
	if rr.Code != http.StatusBadRequest || !bytes.Contains(rr.Body.Bytes(), []byte("route_not_advertised")) {
		t.Fatalf("approve withdrawn route = %d %s", rr.Code, rr.Body.String())
	}

	// 9. Cross-meshnet node access returns 404 (routes & devices).
	if rr := doReq(h, http.MethodPost, "/api/routes/approve", `{"node_id":99,"route":"10.99.0.0/24"}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusNotFound {
		t.Fatalf("cross-meshnet route approve = %d, want 404", rr.Code)
	}
	if rr := doReq(h, http.MethodPost, "/api/devices/disable", `{"node_id":99}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusNotFound {
		t.Fatalf("cross-meshnet device disable = %d, want 404", rr.Code)
	}

	// 10. Device approval & disable/enable, service confirmation, invites, and policy settings.
	if rr := doReq(h, http.MethodPost, "/api/devices/approve", `{"node_id":11}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK {
		t.Fatalf("device approve = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(h, http.MethodPost, "/api/devices/disable", `{"node_id":11}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK {
		t.Fatalf("device disable = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(h, http.MethodPost, "/api/devices/enable", `{"node_id":11}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK {
		t.Fatalf("device enable = %d %s", rr.Code, rr.Body.String())
	}
	rr = doReq(h, http.MethodPost, "/api/devices/mesh/disable", `{"node_id":11}`, sameOrigin, loginResp.CSRFToken, sessionCookie)
	var meshDevice coordclient.Node
	if err := json.Unmarshal(rr.Body.Bytes(), &meshDevice); rr.Code != http.StatusOK || err != nil || !meshDevice.MeshDisabled || meshDevice.Disabled {
		t.Fatalf("disable mesh only = %d %s", rr.Code, rr.Body.String())
	}
	rr = doReq(h, http.MethodPost, "/api/devices/mesh/enable", `{"node_id":11}`, sameOrigin, loginResp.CSRFToken, sessionCookie)
	meshDevice = coordclient.Node{}
	if err := json.Unmarshal(rr.Body.Bytes(), &meshDevice); rr.Code != http.StatusOK || err != nil || meshDevice.ID != 11 || meshDevice.MeshDisabled || meshDevice.Disabled {
		t.Fatalf("restore mesh = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(h, http.MethodPost, "/api/services/approve", `{"service_id":501}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK {
		t.Fatalf("service approve = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(h, http.MethodPost, "/api/services/unapprove", `{"service_id":501}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK {
		t.Fatalf("service unapprove = %d %s", rr.Code, rr.Body.String())
	}

	// Host alias approval & revocation.
	if rr := doReq(h, http.MethodPost, "/api/aliases/approve", `{"node_id":10,"host":"192.168.20.5"}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "100.96.0.1/32") {
		t.Fatalf("alias approve = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(h, http.MethodPost, "/api/aliases/revoke", `{"node_id":10,"host":"192.168.20.5/32"}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK {
		t.Fatalf("alias revoke = %d %s", rr.Code, rr.Body.String())
	}

	// Device rename, tags, and delete (cross-meshnet 404).
	if rr := doReq(h, http.MethodPost, "/api/devices/rename", `{"node_id":10,"name":"openwrt-lab"}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "openwrt-lab") {
		t.Fatalf("device rename = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(h, http.MethodPost, "/api/devices/tags", `{"node_id":10,"tags":["tag:router","tag:office"]}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "tag:router") {
		t.Fatalf("device tags = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(h, http.MethodPost, "/api/devices/delete", `{"node_id":99}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusNotFound {
		t.Fatalf("cross-meshnet delete = %d, want 404", rr.Code)
	}
	if rr := doReq(h, http.MethodPost, "/api/devices/delete", `{"node_id":11}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK {
		t.Fatalf("device delete = %d %s", rr.Code, rr.Body.String())
	}

	// Who an address belongs to, and removing a device with a say in that.
	coordAPI := fc
	coordAPI.mu.Lock()
	coordAPI.names = []map[string]any{{"name": "wiki.example", "state": "pending", "devices": []any{}, "since": "2026-01-02T03:04:05Z", "expected": "v1"}}
	coordAPI.mu.Unlock()
	if rr := doReq(h, http.MethodGet, "/api/endpoint-names", "", "", "", sessionCookie); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"expected":"v1"`) || !strings.Contains(rr.Body.String(), `"supported":true`) || !strings.Contains(rr.Body.String(), `"enforced_by":"2026-01-02T03:14:05Z"`) {
		t.Fatalf("endpoint names = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(h, http.MethodGet, "/api/endpoint-names", "", "", "", nil); rr.Code != http.StatusUnauthorized {
		t.Fatalf("endpoint names without a session = %d", rr.Code)
	}
	if rr := doReq(h, http.MethodPost, "/api/endpoint-names", `{"action":"confirm","name":"wiki.example","expected":"v1"}`, sameOrigin, "", sessionCookie); rr.Code != http.StatusForbidden {
		t.Fatalf("decision without a CSRF token = %d", rr.Code)
	}
	for body, want := range map[string]string{
		`{"action":"confirm","name":"wiki.example","expected":"v1"}`: `"ok":true`,
		`{"action":"confirm","name":"wiki.example","expected":"v0"}`: "name_changed",
		`{"action":"enforce"}`: "no_edge_asks",
	} {
		if rr := doReq(h, http.MethodPost, "/api/endpoint-names", body, sameOrigin, loginResp.CSRFToken, sessionCookie); !strings.Contains(rr.Body.String(), want) {
			t.Fatalf("%s = %d %s, want %s", body, rr.Code, rr.Body.String(), want)
		}
	}
	for _, how := range []string{"release_names", "revoke_key"} {
		coordAPI.mu.Lock()
		coordAPI.nodes[12] = &coordclient.Node{ID: 12, Meshnet: 1, Name: "lost"}
		coordAPI.oldCoord = true
		coordAPI.mu.Unlock()
		body := `{"node_id":12,"` + how + `":true}`
		// An older coordinator must not delete it and leave the rest out.
		if rr := doReq(h, http.MethodPost, "/api/devices/delete", body, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusNotFound {
			t.Fatalf("%s on an older coordinator = %d", how, rr.Code)
		}
		coordAPI.mu.Lock()
		kept := coordAPI.nodes[12] != nil
		coordAPI.oldCoord = false
		coordAPI.mu.Unlock()
		if !kept {
			t.Fatal("deleted all the same")
		}
		if rr := doReq(h, http.MethodPost, "/api/devices/delete", body, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK || !strings.Contains(coordAPI.removed, `"`+how+`":true`) {
			t.Fatalf("%s = %d %s", how, rr.Code, coordAPI.removed)
		}
	}

	// Admin-authored service create & delete.
	rrSvc := doReq(h, http.MethodPost, "/api/services/create", `{"node_id":10,"name":"pg","proto":"tcp","port":5432,"target":"127.0.0.1:5432"}`, sameOrigin, loginResp.CSRFToken, sessionCookie)
	if rrSvc.Code != http.StatusCreated {
		t.Fatalf("service create = %d %s", rrSvc.Code, rrSvc.Body.String())
	}
	var createdSvc coordclient.Service
	_ = json.Unmarshal(rrSvc.Body.Bytes(), &createdSvc)
	if rr := doReq(h, http.MethodPost, "/api/services/delete", `{"service_id":`+strconv.FormatInt(createdSvc.ID, 10)+`}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK {
		t.Fatalf("service delete = %d %s", rr.Code, rr.Body.String())
	}

	// ACL and connection audit routes are removed from self-hosted Manager (platform-only).
	if rr := doReq(h, http.MethodGet, "/api/acl", "", "", "", sessionCookie); rr.Code != http.StatusNotFound {
		t.Fatalf("GET /api/acl = %d, want 404", rr.Code)
	}
	if rr := doReq(h, http.MethodGet, "/api/connections", "", "", "", sessionCookie); rr.Code != http.StatusNotFound {
		t.Fatalf("GET /api/connections = %d, want 404", rr.Code)
	}

	// Multi-node & relay routes are platform-only (single built-in node in self-hosted mode).
	if rr := doReq(h, http.MethodGet, "/api/relays", "", "", "", sessionCookie); rr.Code != http.StatusNotFound {
		t.Fatalf("GET /api/relays = %d, want 404", rr.Code)
	}
	if rr := doReq(h, http.MethodGet, "/api/nodes", "", "", "", sessionCookie); rr.Code != http.StatusNotFound {
		t.Fatalf("GET /api/nodes = %d, want 404", rr.Code)
	}

	// Self-hosted endpoints & traffic.
	if rr := doReq(h, http.MethodGet, "/api/tunnels", "", "", "", sessionCookie); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "home-web") || !strings.Contains(rr.Body.String(), "edge.selfhosted.example:7000") {
		t.Fatalf("GET /api/tunnels = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(h, http.MethodPut, "/api/tunnels/settings", `{"enabled":false,"disabled_node_ids":[],"max_tunnels_per_node":10}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"max_tunnels_per_node":10`) {
		t.Fatalf("PUT /api/tunnels/settings = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(h, http.MethodPost, "/api/tunnels/device/disable", `{"node_id":10}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `[10]`) {
		t.Fatalf("POST /api/tunnels/device/disable = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(h, http.MethodPost, "/api/tunnels/device/enable", `{"node_id":10}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), `[10]`) {
		t.Fatalf("POST /api/tunnels/device/enable = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(h, http.MethodPost, "/api/tunnels/purge-offline", `{}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"removed":1`) {
		t.Fatalf("POST /api/tunnels/purge-offline = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(h, http.MethodPost, "/api/tunnels/delete", `{"node_id":10,"name":"home-web"}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK {
		t.Fatalf("POST /api/tunnels/delete = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(h, http.MethodGet, "/api/traffic?days=14&offset_min=480", "", "", "", sessionCookie); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"month_tunnel":65536`) {
		t.Fatalf("GET /api/traffic = %d %s", rr.Code, rr.Body.String())
	}

	// In-app password change rotates session and invalidates prior sessions.
	rrPw := doReq(h, http.MethodPost, "/api/auth/password", `{"current_password":"manager-secret-password","new_password":"new-manager-secret-pw"}`, sameOrigin, loginResp.CSRFToken, sessionCookie)
	if rrPw.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/password = %d %s", rrPw.Code, rrPw.Body.String())
	}
	oldCookie := sessionCookie
	for _, c := range rrPw.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessionCookie = c
		}
	}
	var pwResp struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(rrPw.Body.Bytes(), &pwResp)
	loginResp.CSRFToken = pwResp.CSRFToken
	if rr := doReq(h, http.MethodGet, "/api/overview", "", "", "", oldCookie); rr.Code != http.StatusUnauthorized {
		t.Fatalf("old cookie after password change = %d, want 401", rr.Code)
	}
	if rr := doReq(h, http.MethodPost, "/api/auth/sessions/revoke-others", `{}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/sessions/revoke-others = %d %s", rr.Code, rr.Body.String())
	}

	rr = doReq(h, http.MethodPost, "/api/invites", `{"max_uses":2,"expires_in_seconds":3600,"note":"openwrt"}`, sameOrigin, loginResp.CSRFToken, sessionCookie)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create invite = %d %s", rr.Code, rr.Body.String())
	}
	var invCreated struct {
		Invite    inviteItem `json:"invite"`
		Key       string     `json:"key"`
		InviteURL string     `json:"invite_url"`
		JoinCmd   string     `json:"join_cmd"`
		QRDataURL string     `json:"qr_data_url"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &invCreated); err != nil {
		t.Fatalf("decode invite: %v", err)
	}
	if invCreated.Key == "" || !strings.HasPrefix(invCreated.InviteURL, "calabi://join?") || !strings.Contains(invCreated.InviteURL, "fp=sha256") {
		t.Fatalf("unexpected invite response: %+v", invCreated)
	}
	const pngPrefix = "data:image/png;base64,"
	if !strings.HasPrefix(invCreated.QRDataURL, pngPrefix) {
		t.Fatalf("expected qr_data_url with png data URI prefix, got %q", invCreated.QRDataURL)
	}
	pngBytes, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(invCreated.QRDataURL, pngPrefix))
	if err != nil {
		t.Fatalf("decode qr_data_url base64: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(pngBytes))
	if err != nil || cfg.Width < 100 || cfg.Width != cfg.Height {
		t.Fatalf("invalid qr PNG config: cfg=%+v err=%v", cfg, err)
	}
	if rr := doReq(h, http.MethodPost, "/api/invites/revoke", `{"key_id":`+strconv.FormatInt(invCreated.Invite.ID, 10)+`}`, sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK {
		t.Fatalf("revoke invite = %d %s", rr.Code, rr.Body.String())
	}

	// Updating settings preserves fields not controlled by this form (AliasAddrBudget, ConnRecordsDisabled).
	rr = doReq(h, http.MethodPut, "/api/settings", `{"require_device_approval":true,"auto_approve_routes":true}`, sameOrigin, loginResp.CSRFToken, sessionCookie)
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT /api/settings = %d %s", rr.Code, rr.Body.String())
	}
	fc.mu.Lock()
	savedSet := fc.settings[1]
	fc.mu.Unlock()
	if !savedSet.RequireDeviceApproval || !savedSet.AutoApproveRoutes || savedSet.AliasAddrBudget != 512 || !savedSet.ConnRecordsDisabled {
		t.Fatalf("settings update clobbered unrelated fields: %+v", savedSet)
	}

	// 11. Upstream coordinator 401 becomes 502 (never falsely logs the browser out).
	fc.mu.Lock()
	fc.failAuth = true
	fc.mu.Unlock()
	rr = doReq(h, http.MethodGet, "/api/overview", "", "", "", sessionCookie)
	if rr.Code != http.StatusBadGateway || !bytes.Contains(rr.Body.Bytes(), []byte("coord_auth_failed")) {
		t.Fatalf("coord auth failure = %d %s, want 502 coord_auth_failed", rr.Code, rr.Body.String())
	}
	fc.mu.Lock()
	fc.failAuth = false
	fc.mu.Unlock()

	// 12. Manager restart keeps active sessions alive.
	hRestarted := buildManager()
	if rr := doReq(hRestarted, http.MethodGet, "/api/overview", "", "", "", sessionCookie); rr.Code != http.StatusOK {
		t.Fatalf("session after restart = %d, want 200", rr.Code)
	}

	// 13. Logout revokes the session immediately.
	if rr := doReq(hRestarted, http.MethodPost, "/api/auth/logout", "", sameOrigin, loginResp.CSRFToken, sessionCookie); rr.Code != http.StatusOK {
		t.Fatalf("logout = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(hRestarted, http.MethodGet, "/api/overview", "", "", "", sessionCookie); rr.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/overview after logout = %d, want 401", rr.Code)
	}
}
