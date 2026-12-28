// Package adminhttp is the coordinator's node-admin surface: list a
// meshnet's nodes and flip a node's disabled kill switch. It speaks ONLY core
// types, so every coordinator mounts it — a self-hosted one gets the same ops
// surface the platform uses.
//
// This is an INTERNAL ops API: bind it to a PRIVATE address
// (CALABI_COORD_MESH_ADMIN_ADDR). The handlers here carry NO authorization of
// their own — the tenant boundary is the meshnet id in the PATH, which the
// calling gateway (bff-console / bff-admin / bff-edge) fills in from the
// authenticated user. Per-user RBAC therefore remains the gateway's job.
//
// AUTHENTICATION, however, is no longer only the gateway's job: because
// whoever reaches this port is effectively an admin of EVERY meshnet, the
// caller must present a shared bearer token and coord refuses to start when
// the surface is enabled without one. See cmd/calabi-coord/meshadminauth.go
// (CALABI_COORD_MESH_ADMIN_TOKEN) — the gate wraps this mux from the outside, so
// nothing in this package needs to know about it.
package adminhttp

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/calabinet/calabi/apps/calabi-coord/internal/core"
)

// Notifier is the slice of core.Notifier the admin surface needs to push a fresh
// netmap after a change (so a disable takes effect immediately).
type Notifier interface{ Bump(core.MeshnetID) }

// New returns an http.Handler serving the node-admin routes.
func New(coord *core.Coordinator, notif Notifier, logger *slog.Logger) http.Handler {
	h := &handler{coord: coord, nodes: coord.Nodes, notif: notif, logger: logger}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin/endpoint-names", h.listEndpointNames)
	mux.HandleFunc("POST /admin/endpoint-names", h.endpointNameAction)
	mux.HandleFunc("GET /admin/performance", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(coord.Performance.Snapshot())
	})
	mux.HandleFunc("GET /admin/meshnets/{id}/nodes", h.listNodes)
	mux.HandleFunc("GET /admin/meshnets/{id}/usage", h.seatUsage)
	// Self-hosted endpoints (reverse tunnels reported by devices), configured
	// edge access points, endpoint settings/controls, and traffic summary for Calabi Manager.
	mux.HandleFunc("GET /admin/meshnets/{id}/tunnels", h.listTunnels)
	mux.HandleFunc("PUT /admin/meshnets/{id}/tunnels/settings", h.putEndpointSettings)
	mux.HandleFunc("POST /admin/meshnets/{id}/tunnels/nodes/{nodeID}/enable", h.setNodeEndpointsEnabled(true))
	mux.HandleFunc("POST /admin/meshnets/{id}/tunnels/nodes/{nodeID}/disable", h.setNodeEndpointsEnabled(false))
	mux.HandleFunc("POST /admin/meshnets/{id}/tunnels/delete", h.deleteTunnel)
	mux.HandleFunc("POST /admin/meshnets/{id}/tunnels/purge-offline", h.purgeOfflineTunnels)
	mux.HandleFunc("GET /admin/meshnets/{id}/traffic", h.getTrafficUsage)
	// Data-plane audit trail (who exchanged traffic with whom, by the hour).
	// NotImplemented when this deployment keeps none.
	mux.HandleFunc("GET /admin/meshnets/{id}/connections", h.listConnections)
	// Platform-wide retention for that trail, set by an operator.
	mux.HandleFunc("GET /admin/settings/conn-records", h.getConnRecordSettings)
	mux.HandleFunc("PUT /admin/settings/conn-records", h.putConnRecordSettings)
	mux.HandleFunc("GET /admin/meshnets/{id}/settings", h.getSettings)
	mux.HandleFunc("PUT /admin/meshnets/{id}/settings", h.putSettings)
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/approve", h.setApproved(true))
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/unapprove", h.setApproved(false))
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/disable", h.setMeshnetNodeDisabled(true, false))
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/enable", h.setMeshnetNodeDisabled(false, false))
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/mesh/disable", h.setMeshnetNodeDisabled(true, true))
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/mesh/enable", h.setMeshnetNodeDisabled(false, true))
	mux.HandleFunc("DELETE /admin/meshnets/{id}/nodes/{nodeID}", h.deleteNode)
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/remove", h.removeNode)
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/routes", h.approveRoutes)
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/routes/approve", h.setRouteApproval(true))
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/routes/revoke", h.setRouteApproval(false))
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/aliases/approve", h.setAliasHostApproval(true))
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/aliases/revoke", h.setAliasHostApproval(false))
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/name", h.renameMeshnetNode)
	mux.HandleFunc("POST /admin/nodes/{id}/name", h.renameNode)
	mux.HandleFunc("POST /admin/meshnets/{id}/nodes/{nodeID}/tags", h.setTags)
	mux.HandleFunc("POST /admin/nodes/{id}/disable", h.setDisabled(true))
	mux.HandleFunc("POST /admin/nodes/{id}/enable", h.setDisabled(false))
	// Per-org ACL editor. Every wired coordinator has a writable ACL
	// store, self-hosted included; a saved doc overrides CALABI_COORD_POLICY_FILE
	// for that meshnet. NotImplemented only when Coordinator.ACL is nil.
	mux.HandleFunc("GET /admin/meshnets/{id}/acl", h.getACL)
	mux.HandleFunc("PUT /admin/meshnets/{id}/acl", h.putACL)
	// Pre-save impact + "why can/can't A reach B".
	// Declared services: what each node OFFERS, registered by a human.
	mux.HandleFunc("POST /admin/meshnets/{id}/services/{svcID}/approve", h.setServiceApproved(true))
	mux.HandleFunc("POST /admin/meshnets/{id}/services/{svcID}/unapprove", h.setServiceApproved(false))
	// Console-authored services: an admin entering one IS the
	// authorization, so it is created confirmed and a device can never modify or
	// shadow it. Delete only applies to console rows — see core.DeleteConsoleService.
	mux.HandleFunc("POST /admin/meshnets/{id}/services", h.createService)
	mux.HandleFunc("DELETE /admin/meshnets/{id}/services/{svcID}", h.deleteService)
	mux.HandleFunc("GET /admin/meshnets/{id}/acl/revisions", h.listACLRevisions)
	mux.HandleFunc("POST /admin/meshnets/{id}/acl/preview", h.previewACL)
	mux.HandleFunc("POST /admin/meshnets/{id}/acl/check", h.checkAccess)
	// Self-hosted relays: the org registers a calabi-derp it runs itself.
	// The meshnet in the path is the tenant boundary — the gateway sets it from
	// the caller's org, never from a body.
	mux.HandleFunc("GET /admin/meshnets/{id}/relays", h.listRelays)
	mux.HandleFunc("POST /admin/meshnets/{id}/relays", h.registerRelay)
	// PUT is the idempotent upsert a merged edge/relay node self-registers with
	// (edge/derp merge). POST stays strict (409 on duplicate) for the console.
	mux.HandleFunc("PUT /admin/meshnets/{id}/relays", h.upsertRelay)
	mux.HandleFunc("POST /admin/meshnets/{id}/relays/{relayID}/enable", h.setRelayEnabled(true))
	mux.HandleFunc("POST /admin/meshnets/{id}/relays/{relayID}/disable", h.setRelayEnabled(false))
	mux.HandleFunc("DELETE /admin/meshnets/{id}/relays/{relayID}", h.deleteRelay)
	// Auth keys a self-hosted coordinator mints (invites, authkeys.go). 404 on a
	// coordinator whose credentials come from an identity service.
	mux.HandleFunc("GET /admin/tls", h.listenerTLS)
	mux.HandleFunc("GET /admin/meshnets/{id}/authkeys", h.listAuthKeys)
	mux.HandleFunc("POST /admin/meshnets/{id}/authkeys", h.createAuthKey)
	mux.HandleFunc("DELETE /admin/meshnets/{id}/authkeys/{keyID}", h.revokeAuthKey)
	return mux
}

type handler struct {
	coord  *core.Coordinator
	nodes  core.NodeStore
	notif  Notifier
	logger *slog.Logger
}

// serviceView is one declared service in the admin JSON.
type serviceView struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Proto string `json:"proto"`
	Port  int    `json:"port"`
	// Target is what the DEVICE dials to reach the app; empty = 127.0.0.1:<port>.
	// Distinct from Port, which is what mesh peers dial on the overlay address —
	// an app bound to loopback answers the first and not the second.
	Target string `json:"target"`
	Note   string `json:"note"`
	// What the NODE ITSELF last observed. health_checked=false means
	// nothing has been reported — NOT that the service is broken. The pair
	// target_ok=true, mesh_ok=false is the loopback-only case: the app answers
	// where the machine dials it, but not on the address peers use.
	HealthChecked bool `json:"health_checked"`
	TargetOK      bool `json:"target_ok"`
	MeshOK        bool `json:"mesh_ok"`
	// Approved gates ACL visibility; a node declaration starts false.
	Approved bool `json:"approved"`
	// Source is "node" (the machine's config declares it — a claim) or "console"
	// (an admin entered it — an authorization). It decides what the UI may offer:
	// a console row can be deleted, a node row can only be un-confirmed, because
	// deleting one just brings it back on the machine's next registration.
	Source string `json:"source"`
}

// nodeView is the JSON shape of a node in the admin list.
type nodeView struct {
	ID      int64  `json:"id"`
	Meshnet int64  `json:"meshnet"`
	Name    string `json:"name"`
	// HostName is what the node reports at registration; NamePinned says the
	// name above was set by an admin (so the hostname no longer drives it).
	// Together they let the console show "which machine is this, really".
	HostName   string `json:"host_name"`
	NamePinned bool   `json:"name_pinned"`
	AccessMode string `json:"access_mode,omitempty"`
	// TagsPinned: an admin set the tags, so the daemon no longer overwrites them.
	TagsPinned bool `json:"tags_pinned"`
	// OwnerUserID is the human whose key enrolled the node (0 = unattributed).
	OwnerUserID int64 `json:"owner_user_id"`
	// OS is the platform the daemon reported ("windows"/"linux"/"darwin").
	// Self-reported and display-only; empty for nodes enrolled before it was
	// collected.
	OS                       string `json:"os,omitempty"`
	ClientType               string `json:"client_type,omitempty"`
	AppVersion               string `json:"app_version,omitempty"`
	CoreVersion              string `json:"core_version,omitempty"`
	EndpointRecentlyReported bool   `json:"endpoint_recently_reported,omitempty"`
	// BlockIncoming is the machine's own "refuse all inbound connections" switch
	// as it last reported. Absent = the daemon never said (too old), which the
	// console must render as nothing rather than as "accepts connections".
	BlockIncoming *bool `json:"block_incoming,omitempty"`
	// DeviceFingerprint is the daemon's self-reported per-install id; the BFF
	// resolves it against the org's devices to offer a link. Display only.
	DeviceFingerprint string `json:"device_fingerprint"`
	// Approved is device approval: false = enrolled but reaching nothing.
	Approved bool   `json:"approved"`
	Overlay  string `json:"overlay"`
	// Services are what this node declares it offers (never discovered).
	Services []serviceView `json:"services"`
	// Online is the node's LIVE connection state (holds a control stream), from
	// core.Presence — distinct from Disabled (the admin kill switch) and LastSeen.
	Online       bool     `json:"online"`
	Disabled     bool     `json:"disabled"`
	MeshDisabled bool     `json:"mesh_disabled,omitempty"`
	Tags         []string `json:"tags"`
	DERPHome     string   `json:"derp_home"`
	// AdvertisedRoutes is what the node CLAIMS; ApprovedRoutes is what an admin
	// allowed (and therefore what the mesh actually routes here). RoutesReviewed
	// false means nobody has managed them yet, and claims are being honoured.
	AdvertisedRoutes   []string `json:"advertised_routes"`
	ApprovedRoutes     []string `json:"approved_routes"`
	RealRoutes         []string `json:"real_routes,omitempty"`
	HostAliasRequests  []string `json:"host_alias_requests,omitempty"`
	ApprovedAliasHosts []string `json:"approved_alias_hosts,omitempty"`
	RoutesReviewed     bool     `json:"routes_reviewed"`
	// RouteAliases is the stand-in prefix each approved route is actually
	// PUBLISHED as. Peers reach the subnet there and not at its real address, so
	// without this the console shows the one address that does not work — it
	// existed only in the netmap, which is to say only on the publishing machine
	// itself, and the person who has to type it is on a different machine.
	RouteAliases []routeAliasView `json:"route_aliases,omitempty"`
	// AliasAddrs is how much of the shared alias pool this node holds, in
	// addresses. Counted HERE and not by each caller: host routes out of one /24
	// share a block, so the honest number is per allocated BLOCK, and that rule
	// belongs beside the allocator (core.AliasSpend) rather than reimplemented in
	// every console that wants to total it up.
	AliasAddrs int    `json:"alias_addrs,omitempty"`
	LastSeen   string `json:"last_seen"`
	// CreatedAt is when this node joined the mesh. Exposed so a console can
	// order and age a device list by something meaningful — the row id was
	// standing in for it, which reads as an internal number and sorts right
	// only by accident.
	CreatedAt string `json:"created_at,omitempty"`
}

// routeAliasView is one real→alias mapping.
type routeAliasView struct {
	Real  string `json:"real"`
	Alias string `json:"alias"`
	Host  bool   `json:"host,omitempty"`
}

func (h *handler) listNodes(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad meshnet id", http.StatusBadRequest)
		return
	}
	nodes, err := h.nodes.ListMeshnet(r.Context(), core.MeshnetID(id))
	if err != nil {
		http.Error(w, "list nodes: "+err.Error(), http.StatusInternalServerError)
		return
	}
	ids := make([]int64, len(nodes))
	for i, n := range nodes {
		ids[i] = n.ID
	}
	online := h.coord.Presence.Online(ids) // nil-safe (empty set)
	// Declared services, grouped per node. A registry read failure degrades to
	// "no services" rather than failing the node list — the list is what an
	// operator needs to act on a node at all.
	byNode := map[int64][]serviceView{}
	if svcs, err := h.coord.ServicesFor(r.Context(), core.MeshnetID(id)); err != nil {
		h.logger.Warn("list services failed; node list will show none", "meshnet", id, "err", err)
	} else {
		for _, s := range svcs {
			v := serviceView{
				ID: s.ID, Name: s.Name, Proto: s.Proto, Port: s.Port, Target: s.Target, Note: s.Note,
				Approved: s.Approved, Source: s.Source,
			}
			// Only an ONLINE node's observation is current. The tracker keeps the
			// last report with nothing to invalidate it, so an offline node still
			// holds whatever it said before it dropped — surfacing that would show
			// a green "reachable" for a machine that is gone. Presence is the
			// authority on "is this current"; when the node is offline we render
			// the service as unobserved (health_checked=false), the same honest
			// "—" as a node that has never reported. It re-appears within one
			// reporting interval after the node reconnects.
			if online[s.NodeID] {
				if hh, ok := h.coord.ServiceHealth.Get(s.NodeID, s.Name); ok {
					v.HealthChecked, v.TargetOK, v.MeshOK = true, hh.TargetOK, hh.MeshOK
				}
			}
			byNode[s.NodeID] = append(byNode[s.NodeID], v)
		}
	}
	recentEndpoint := map[int64]bool{}
	if r.URL.Query().Get("endpoint_activity") == "1" && h.coord.Tunnels != nil {
		tunnels, err := h.coord.Tunnels.ListTunnels(r.Context(), core.MeshnetID(id))
		if err != nil {
			h.logger.Warn("list endpoint activity failed", "meshnet", id, "err", err)
		} else {
			cutoff := time.Now().Add(-core.TunnelReportFresh)
			for _, tunnel := range tunnels {
				if tunnel.ReportedAt.After(cutoff) {
					recentEndpoint[tunnel.NodeID] = true
				}
			}
		}
	}
	out := make([]nodeView, 0, len(nodes))
	for _, n := range nodes {
		v := toView(n, online[n.ID])
		v.Services = byNode[n.ID]
		v.EndpointRecentlyReported = recentEndpoint[n.ID]
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

// seatUsage reports a meshnet's mesh-node seat accounting: seats used
// (active nodes), disabled (parked, not consuming a seat), total, and the plan's
// seat allowance — the source the account/billing view reflects.
func (h *handler) seatUsage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad meshnet id", http.StatusBadRequest)
		return
	}
	u, err := h.coord.SeatUsage(r.Context(), core.MeshnetID(id))
	if err != nil {
		http.Error(w, "seat usage: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, u)
}

// connRecordView is one stored hour between a pair of devices. Node IDS, not
// names: names change and the caller (bff-console) already has the device list
// to join against, so duplicating them here would be a second copy that can
// disagree with the first.
//
// There is no endpoint field and there must never be one — see
// core/connrecord.go for why that line is what lets this exist as history.
type connRecordView struct {
	SrcNodeID int64  `json:"src_node_id"`
	DstNodeID int64  `json:"dst_node_id"`
	Hour      string `json:"hour"` // RFC3339 UTC, truncated to the hour
	BytesTx   int64  `json:"bytes_tx"`
	BytesRx   int64  `json:"bytes_rx"`
	Path      string `json:"path,omitempty"`
}

// listConnections returns a meshnet's connection records, newest hour first.
// Query: ?from=<rfc3339>&to=<rfc3339>&limit=<n>&nodes=<id,id,…>. All optional.
//
// `nodes` keeps only rows with one of those devices at either end — the gateway
// uses it for the "my own devices" view a plain member gets, so that the limit
// bounds THEIR rows rather than the org's. It is a narrowing convenience, never
// the access decision: the caller here is already inside the org boundary (the
// meshnet is in the path, set from the caller's org by the gateway).
func (h *handler) listConnections(w http.ResponseWriter, r *http.Request) {
	if h.coord.ConnRecords == nil {
		http.Error(w, "connection records are not kept on this deployment", http.StatusNotImplemented)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad meshnet id", http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	parseTime := func(k string) (time.Time, bool) {
		raw := strings.TrimSpace(q.Get(k))
		if raw == "" {
			return time.Time{}, true
		}
		t, perr := time.Parse(time.RFC3339, raw)
		return t, perr == nil
	}
	from, okFrom := parseTime("from")
	to, okTo := parseTime("to")
	if !okFrom || !okTo {
		http.Error(w, "from/to must be RFC3339", http.StatusBadRequest)
		return
	}
	limit := 0
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, perr := strconv.Atoi(raw)
		if perr != nil || n < 1 {
			http.Error(w, "limit must be a positive integer", http.StatusBadRequest)
			return
		}
		limit = n
	}
	var nodeIDs []int64
	if raw := strings.TrimSpace(q.Get("nodes")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			n, perr := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
			if perr != nil || n <= 0 {
				http.Error(w, "nodes must be a comma-separated list of node ids", http.StatusBadRequest)
				return
			}
			nodeIDs = append(nodeIDs, n)
		}
	}
	rows, err := h.coord.ConnRecords.ListConnRecords(r.Context(), core.MeshnetID(id), core.ConnRecordQuery{
		From: from, To: to, NodeIDs: nodeIDs, Limit: limit,
	})
	if err != nil {
		http.Error(w, "list connections: "+err.Error(), http.StatusInternalServerError)
		return
	}
	out := make([]connRecordView, 0, len(rows))
	for _, x := range rows {
		out = append(out, connRecordView{
			SrcNodeID: x.SrcNodeID,
			DstNodeID: x.DstNodeID,
			Hour:      x.Hour.UTC().Format(time.RFC3339),
			BytesTx:   x.BytesTx,
			BytesRx:   x.BytesRx,
			Path:      x.Path,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// connRecordSettingsView is the operator-facing retention setting. enabled says
// whether this deployment keeps a trail at all — the console needs to tell "we
// keep none" apart from "the window is short", which are different answers to
// an auditor.
type connRecordSettingsView struct {
	Enabled       bool `json:"enabled"`
	RetentionDays int  `json:"retention_days"`
	MinDays       int  `json:"min_days"`
	MaxDays       int  `json:"max_days"`
}

func (h *handler) getConnRecordSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, connRecordSettingsView{
		Enabled:       h.coord.ConnRecords != nil,
		RetentionDays: h.coord.ConnRecordRetentionDays(r.Context()),
		MinDays:       core.MinConnRecordRetentionDays,
		MaxDays:       core.MaxConnRecordRetentionDays,
	})
}

// putConnRecordSettings stores the retention, CLAMPED. The console limits the
// input too, but that is a courtesy to whoever is typing; this is the rule, and
// it is what a curl against the admin surface meets.
func (h *handler) putConnRecordSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RetentionDays int `json:"retention_days"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		http.Error(w, "bad body: "+err.Error(), http.StatusBadRequest)
		return
	}
	stored, err := h.coord.SetConnRecordRetentionDays(r.Context(), in.RetentionDays)
	if err != nil {
		http.Error(w, "store retention: "+err.Error(), http.StatusNotImplemented)
		return
	}
	writeJSON(w, http.StatusOK, connRecordSettingsView{
		Enabled:       h.coord.ConnRecords != nil,
		RetentionDays: stored,
		MinDays:       core.MinConnRecordRetentionDays,
		MaxDays:       core.MaxConnRecordRetentionDays,
	})
}

// aclEnvelope is the GET/PUT shape: the document plus whether one is stored
// (so the console can seed a fresh editor with a default when exists=false).
type aclEnvelope struct {
	Exists bool           `json:"exists"`
	Policy core.ACLPolicy `json:"policy"`
}

// getACL returns a meshnet's stored ACL doc (or exists=false + an empty doc).
func (h *handler) getACL(w http.ResponseWriter, r *http.Request) {
	if h.coord.ACL == nil {
		http.Error(w, "acl editing not supported on this build", http.StatusNotImplemented)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad meshnet id", http.StatusBadRequest)
		return
	}
	doc, ok, err := h.coord.ACL.GetACL(r.Context(), core.MeshnetID(id))
	if err != nil {
		http.Error(w, "get acl: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, aclEnvelope{Exists: ok, Policy: doc})
}

// putACL validates and stores a meshnet's ACL doc, then bumps the meshnet so
// every node re-pulls its (now re-filtered) netmap. A malformed or semantically
// invalid doc is a 400 with the reason — the edit is rejected, the old policy
// stands.
func (h *handler) putACL(w http.ResponseWriter, r *http.Request) {
	if h.coord.ACL == nil {
		http.Error(w, "acl editing not supported on this build", http.StatusNotImplemented)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad meshnet id", http.StatusBadRequest)
		return
	}
	var doc core.ACLPolicy
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		http.Error(w, "parse acl: "+err.Error(), http.StatusBadRequest)
		return
	}
	// One write path (core.SaveACL): validate, store, then record the revision —
	// history that a caller could bypass would not be worth having. The actor is
	// whoever the BFF says is calling (X-Calabi-Actor); this port is internal and
	// the BFF is its authenticated front door.
	if err := h.coord.SaveACL(r.Context(), core.MeshnetID(id), doc, r.Header.Get("X-Calabi-Actor")); err != nil {
		if errors.Is(err, core.ErrInvalidACL) {
			http.Error(w, "invalid acl: "+err.Error(), http.StatusBadRequest)
			return
		}
		http.Error(w, "save acl: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.notif.Bump(core.MeshnetID(id))
	h.logger.Info("admin set meshnet acl", "meshnet", id, "rules", len(doc.ACLs), "groups", len(doc.Groups))
	writeJSON(w, http.StatusOK, aclEnvelope{Exists: true, Policy: doc})
}

// renameNode sets a node's MagicDNS name. The name is what peers resolve, so
// coord validates it as a DNS label and enforces uniqueness within the meshnet
// (core.RenameNode); an invalid or taken name is a 400 and the old name stands.
// On success the meshnet is bumped so peers re-pull and MagicDNS follows.
func (h *handler) renameNode(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad node id", http.StatusBadRequest)
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		http.Error(w, "parse body: "+err.Error(), http.StatusBadRequest)
		return
	}
	node, err := h.coord.RenameNode(r.Context(), id, body.Name)
	switch {
	case errors.Is(err, core.ErrNodeNotFound):
		http.Error(w, "node not found", http.StatusNotFound)
		return
	case errors.Is(err, core.ErrInvalidNodeName), errors.Is(err, core.ErrNodeNameTaken):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case err != nil:
		http.Error(w, "rename node: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.notif.Bump(node.Meshnet)
	writeJSON(w, http.StatusOK, toView(node, h.coord.Presence.IsOnline(node.ID)))
}

// getSettings / putSettings expose a meshnet's org-level switches. Turning
// device approval on grandfathers the existing fleet (core.UpdateSettings).
func (h *handler) getSettings(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad meshnet id", http.StatusBadRequest)
		return
	}
	set, err := h.coord.SettingsFor(r.Context(), core.MeshnetID(id))
	if err != nil {
		http.Error(w, "read settings: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, set)
}

func (h *handler) putSettings(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad meshnet id", http.StatusBadRequest)
		return
	}
	var in core.MeshnetSettings
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		http.Error(w, "parse body: "+err.Error(), http.StatusBadRequest)
		return
	}
	err = h.coord.UpdateSettings(r.Context(), core.MeshnetID(id), in)
	h.notif.Bump(core.MeshnetID(id)) // settings may commit before a later purge/grandfather error
	if err != nil {
		http.Error(w, "save settings: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, in)
}

// setApproved flips one device's approval and re-pushes the meshnet: approving
// makes the node visible to peers (and them to it) immediately.
func (h *handler) setApproved(approved bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		meshnet, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.Error(w, "bad meshnet id", http.StatusBadRequest)
			return
		}
		nodeID, err := strconv.ParseInt(r.PathValue("nodeID"), 10, 64)
		if err != nil {
			http.Error(w, "bad node id", http.StatusBadRequest)
			return
		}
		node, err := h.coord.SetNodeApproved(r.Context(), core.MeshnetID(meshnet), nodeID, approved)
		if errors.Is(err, core.ErrNodeNotFound) {
			http.Error(w, "node not found in this meshnet", http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, "set approved: "+err.Error(), http.StatusInternalServerError)
			return
		}
		h.notif.Bump(node.Meshnet)
		writeJSON(w, http.StatusOK, toView(node, h.coord.Presence.IsOnline(node.ID)))
	}
}

// deleteNode removes a device from the meshnet and re-pushes it, so peers drop
// it right away. Scoped to the meshnet in the path (which the BFF pins to the
// caller's org), so another org's node id 404s.
func (h *handler) deleteNode(w http.ResponseWriter, r *http.Request) {
	h.deleteNodeWith(w, r, core.RemoveNodeOptions{})
}

func (h *handler) deleteNodeWith(w http.ResponseWriter, r *http.Request, opt core.RemoveNodeOptions) {
	meshnet, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad meshnet id", http.StatusBadRequest)
		return
	}
	nodeID, err := strconv.ParseInt(r.PathValue("nodeID"), 10, 64)
	if err != nil {
		http.Error(w, "bad node id", http.StatusBadRequest)
		return
	}
	err = h.coord.RemoveNode(r.Context(), core.MeshnetID(meshnet), nodeID, opt)
	h.notif.Bump(core.MeshnetID(meshnet)) // earlier service removals may have committed even if node deletion failed
	if errors.Is(err, core.ErrNodeNotFound) {
		http.Error(w, "node not found in this meshnet", http.StatusNotFound)
		return
	}
	if errors.Is(err, core.ErrNamesNeedDB) {
		http.Error(w, err.Error(), http.StatusNotImplemented)
		return
	}
	if err != nil {
		http.Error(w, "delete node: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// setServiceApproved confirms (or un-confirms) a service a node declared, then
// re-pushes the meshnet: confirming makes "svc:" rules start matching it.
func (h *handler) setServiceApproved(approved bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		meshnet, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.Error(w, "bad meshnet id", http.StatusBadRequest)
			return
		}
		svcID, err := strconv.ParseInt(r.PathValue("svcID"), 10, 64)
		if err != nil {
			http.Error(w, "bad service id", http.StatusBadRequest)
			return
		}
		svc, err := h.coord.SetServiceApproved(r.Context(), core.MeshnetID(meshnet), svcID, approved)
		if errors.Is(err, core.ErrServiceNotFound) {
			http.Error(w, "service not found in this meshnet", http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, "set service approved: "+err.Error(), http.StatusInternalServerError)
			return
		}
		h.notif.Bump(core.MeshnetID(meshnet))
		writeJSON(w, http.StatusOK, serviceView{
			ID: svc.ID, Name: svc.Name, Proto: svc.Proto, Port: svc.Port, Target: svc.Target, Note: svc.Note,
			Approved: svc.Approved, Source: svc.Source,
		})
	}
}

type createServiceRequest struct {
	NodeID int64  `json:"node_id"`
	Name   string `json:"name"`
	Proto  string `json:"proto"`
	Port   int    `json:"port"`
	Target string `json:"target"`
	Note   string `json:"note"`
}

// createService records a service an admin entered.
func (h *handler) createService(w http.ResponseWriter, r *http.Request) {
	meshnet, ok := meshnetFromPath(w, r)
	if !ok {
		return
	}
	var body createServiceRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	svc, err := h.coord.CreateConsoleService(r.Context(), meshnet, body.NodeID, body.Name, body.Proto, body.Port, body.Target, body.Note)
	switch {
	case errors.Is(err, core.ErrNodeNotFound):
		http.Error(w, "node not found in this meshnet", http.StatusNotFound)
		return
	case errors.Is(err, core.ErrServiceExists):
		http.Error(w, err.Error(), http.StatusConflict)
		return
	case errors.Is(err, core.ErrInvalidService):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case err != nil:
		http.Error(w, "create service: "+err.Error(), http.StatusInternalServerError)
		return
	}
	// A confirmed service changes what "svc:" rules resolve to, so push it.
	h.notif.Bump(meshnet)
	writeJSON(w, http.StatusCreated, serviceView{
		ID: svc.ID, Name: svc.Name, Proto: svc.Proto, Port: svc.Port, Target: svc.Target, Note: svc.Note,
		Approved: svc.Approved, Source: svc.Source,
	})
}

// deleteService removes an admin-authored service. A device-declared one is
// refused with an explanation rather than deleted and silently recreated.
func (h *handler) deleteService(w http.ResponseWriter, r *http.Request) {
	meshnet, ok := meshnetFromPath(w, r)
	if !ok {
		return
	}
	svcID, err := strconv.ParseInt(r.PathValue("svcID"), 10, 64)
	if err != nil {
		http.Error(w, "bad service id", http.StatusBadRequest)
		return
	}
	err = h.coord.DeleteConsoleService(r.Context(), meshnet, svcID)
	switch {
	case errors.Is(err, core.ErrServiceNotFound):
		http.Error(w, "service not found in this meshnet", http.StatusNotFound)
		return
	case errors.Is(err, core.ErrInvalidService):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case err != nil:
		http.Error(w, "delete service: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.notif.Bump(meshnet)
	w.WriteHeader(http.StatusNoContent)
}

// setTags replaces a node's ACL tags. Tags are an authorization input, so this
// is an admin-only surface (a node may never assert its own) and the meshnet in
// the path is the tenant boundary.
func (h *handler) setTags(w http.ResponseWriter, r *http.Request) {
	meshnet, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad meshnet id", http.StatusBadRequest)
		return
	}
	nodeID, err := strconv.ParseInt(r.PathValue("nodeID"), 10, 64)
	if err != nil {
		http.Error(w, "bad node id", http.StatusBadRequest)
		return
	}
	var body struct {
		Tags []string `json:"tags"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		http.Error(w, "parse body: "+err.Error(), http.StatusBadRequest)
		return
	}
	node, err := h.coord.SetNodeTags(r.Context(), core.MeshnetID(meshnet), nodeID, body.Tags)
	switch {
	case errors.Is(err, core.ErrNodeNotFound):
		http.Error(w, "node not found in this meshnet", http.StatusNotFound)
		return
	case errors.Is(err, core.ErrInvalidNodeTag):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case err != nil:
		http.Error(w, "set tags: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.notif.Bump(node.Meshnet)
	writeJSON(w, http.StatusOK, toView(node, h.coord.Presence.IsOnline(node.ID)))
}

// approveRoutes sets which of a node's claimed subnet routes the mesh will route
// to it. Approving a CIDR hands this node other nodes' traffic for it, so it is
// an admin decision — and one that can only pick from what the node claims.
func (h *handler) approveRoutes(w http.ResponseWriter, r *http.Request) {
	meshnet, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad meshnet id", http.StatusBadRequest)
		return
	}
	nodeID, err := strconv.ParseInt(r.PathValue("nodeID"), 10, 64)
	if err != nil {
		http.Error(w, "bad node id", http.StatusBadRequest)
		return
	}
	var body struct {
		Approved   []string  `json:"approved"`
		RealRoutes *[]string `json:"real_routes,omitempty"`
		AliasHosts *[]string `json:"approved_alias_hosts,omitempty"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		http.Error(w, "parse body: "+err.Error(), http.StatusBadRequest)
		return
	}
	routes := make([]netip.Prefix, 0, len(body.Approved))
	for _, raw := range body.Approved {
		pfx, err := netip.ParsePrefix(raw)
		if err != nil {
			http.Error(w, "route "+raw+": "+err.Error(), http.StatusBadRequest)
			return
		}
		routes = append(routes, pfx)
	}
	parseTargets := func(input *[]string) (*[]netip.Prefix, error) {
		if input == nil {
			return nil, nil
		}
		parsed := make([]netip.Prefix, 0, len(*input))
		for _, raw := range *input {
			p, err := netip.ParsePrefix(raw)
			if err != nil {
				return nil, fmt.Errorf("invalid route target: %s", raw)
			}
			parsed = append(parsed, p.Masked())
		}
		return &parsed, nil
	}
	real, err := parseTargets(body.RealRoutes)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	hosts, err := parseTargets(body.AliasHosts)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// The store can commit approved_routes before alias persistence fails.
	// Invalidate even on error so cached permission cannot outlive that write.
	node, err := h.coord.ReviewRoutes(r.Context(), core.MeshnetID(meshnet), nodeID, routes, real, hosts)
	h.notif.Bump(core.MeshnetID(meshnet))
	switch {
	case errors.Is(err, core.ErrNodeNotFound):
		http.Error(w, "node not found in this meshnet", http.StatusNotFound)
		return
	case errors.Is(err, core.ErrRouteNotAdvertised):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case err != nil:
		http.Error(w, "approve routes: "+err.Error(), http.StatusInternalServerError)
		return
	}
	// Peers must re-pull: approving changes their allowed_ips for this node.
	writeJSON(w, http.StatusOK, toView(node, h.coord.Presence.IsOnline(node.ID)))
}

// setRouteApproval atomically approves or revokes a single route on a node so
// concurrent single-route actions do not overwrite each other's decisions.
func (h *handler) setRouteApproval(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		meshnet, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.Error(w, "bad meshnet id", http.StatusBadRequest)
			return
		}
		nodeID, err := strconv.ParseInt(r.PathValue("nodeID"), 10, 64)
		if err != nil {
			http.Error(w, "bad node id", http.StatusBadRequest)
			return
		}
		var body struct {
			Route string `json:"route"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			http.Error(w, "parse body: "+err.Error(), http.StatusBadRequest)
			return
		}
		pfx, err := netip.ParsePrefix(strings.TrimSpace(body.Route))
		if err != nil {
			http.Error(w, "route "+body.Route+": "+err.Error(), http.StatusBadRequest)
			return
		}
		node, err := h.coord.SetRouteApproval(r.Context(), core.MeshnetID(meshnet), nodeID, pfx, approve)
		h.notif.Bump(core.MeshnetID(meshnet))
		switch {
		case errors.Is(err, core.ErrNodeNotFound):
			http.Error(w, "node not found in this meshnet", http.StatusNotFound)
			return
		case errors.Is(err, core.ErrRouteNotAdvertised):
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		case err != nil:
			http.Error(w, "set route approval: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, toView(node, h.coord.Presence.IsOnline(node.ID)))
	}
}

// setAliasHostApproval atomically approves or revokes a single requested host
// alias (/32) on a node in the pinned meshnet.
func (h *handler) setAliasHostApproval(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		meshnet, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.Error(w, "bad meshnet id", http.StatusBadRequest)
			return
		}
		nodeID, err := strconv.ParseInt(r.PathValue("nodeID"), 10, 64)
		if err != nil {
			http.Error(w, "bad node id", http.StatusBadRequest)
			return
		}
		var body struct {
			Host string `json:"host"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			http.Error(w, "parse body: "+err.Error(), http.StatusBadRequest)
			return
		}
		raw := strings.TrimSpace(body.Host)
		var pfx netip.Prefix
		if strings.Contains(raw, "/") {
			pfx, err = netip.ParsePrefix(raw)
		} else {
			var addr netip.Addr
			addr, err = netip.ParseAddr(raw)
			if err == nil && addr.Is4() {
				pfx = netip.PrefixFrom(addr, 32)
			} else if err == nil {
				err = errors.New("host alias target must be IPv4")
			}
		}
		if err != nil || !pfx.IsValid() || !pfx.Addr().Is4() || pfx.Bits() != 32 {
			http.Error(w, "host "+body.Host+": must be an IPv4 host or /32 prefix", http.StatusBadRequest)
			return
		}
		node, err := h.coord.SetAliasHostApproval(r.Context(), core.MeshnetID(meshnet), nodeID, pfx, approve)
		h.notif.Bump(core.MeshnetID(meshnet))
		switch {
		case errors.Is(err, core.ErrNodeNotFound):
			http.Error(w, "node not found in this meshnet", http.StatusNotFound)
			return
		case errors.Is(err, core.ErrRouteNotAdvertised):
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		case err != nil:
			http.Error(w, "set alias host approval: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, toView(node, h.coord.Presence.IsOnline(node.ID)))
	}
}

// renameMeshnetNode is the meshnet-scoped version of renameNode.
func (h *handler) renameMeshnetNode(w http.ResponseWriter, r *http.Request) {
	meshnet, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad meshnet id", http.StatusBadRequest)
		return
	}
	nodeID, err := strconv.ParseInt(r.PathValue("nodeID"), 10, 64)
	if err != nil {
		http.Error(w, "bad node id", http.StatusBadRequest)
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		http.Error(w, "parse body: "+err.Error(), http.StatusBadRequest)
		return
	}
	node, err := h.coord.RenameNodeInMeshnet(r.Context(), core.MeshnetID(meshnet), nodeID, body.Name)
	switch {
	case errors.Is(err, core.ErrNodeNotFound):
		http.Error(w, "node not found in this meshnet", http.StatusNotFound)
		return
	case errors.Is(err, core.ErrInvalidNodeName), errors.Is(err, core.ErrNodeNameTaken):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case err != nil:
		http.Error(w, "rename node: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.notif.Bump(node.Meshnet)
	writeJSON(w, http.StatusOK, toView(node, h.coord.Presence.IsOnline(node.ID)))
}

func (h *handler) listACLRevisions(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad meshnet id", http.StatusBadRequest)
		return
	}
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	revs, err := h.coord.ACLRevisionsFor(r.Context(), core.MeshnetID(id), limit)
	if err != nil {
		http.Error(w, "list acl revisions: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if revs == nil {
		revs = []core.ACLRevision{}
	}
	writeJSON(w, http.StatusOK, revs)
}

// previewACL reports what saving this doc WOULD change, against
// what the meshnet runs on right now. Deliberately does NOT validate the doc:
// the most valuable preview is of the doc we refuse to save (zero rules), where
// the answer — "this cuts all N connections" — is the explanation for the
// refusal. Validation still guards the actual write.
func (h *handler) previewACL(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad meshnet id", http.StatusBadRequest)
		return
	}
	var doc core.ACLPolicy
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		http.Error(w, "parse acl: "+err.Error(), http.StatusBadRequest)
		return
	}
	diff, err := h.coord.PreviewACL(r.Context(), core.MeshnetID(id), doc)
	if errors.Is(err, core.ErrInvalidACL) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, "preview acl: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, diff)
}

// checkAccess answers one src→dst question, naming the rule that decided it.
// An absent "policy" asks about the LIVE policy; sending one asks about a draft
// the admin hasn't saved yet.
func (h *handler) checkAccess(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad meshnet id", http.StatusBadRequest)
		return
	}
	var body struct {
		Src       string          `json:"src"`
		Dst       string          `json:"dst"`
		Policy    *core.ACLPolicy `json:"policy"`
		Transport *struct {
			Protocol string `json:"protocol"`
			Port     int    `json:"port"`
		} `json:"transport"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		http.Error(w, "parse body: "+err.Error(), http.StatusBadRequest)
		return
	}
	var got core.AccessCheck
	if body.Transport == nil {
		got, err = h.coord.CheckAccess(r.Context(), core.MeshnetID(id), body.Src, body.Dst, body.Policy)
	} else {
		got, err = h.coord.CheckPortAccess(r.Context(), core.MeshnetID(id), body.Src, body.Dst, body.Policy, body.Transport.Protocol, body.Transport.Port)
	}
	if errors.Is(err, core.ErrInvalidAccessPort) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if errors.Is(err, core.ErrNodeNotFound) {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "check access: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, got)
}

// setDisabled returns a handler that flips the kill switch to `disabled`. On
// success it bumps the node's meshnet so peers (and the node itself) re-pull
// their netmap right away.
func (h *handler) setDisabled(disabled bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.Error(w, "bad node id", http.StatusBadRequest)
			return
		}
		// Load first so we know the meshnet to notify (and to 404 cleanly).
		node, err := h.nodes.Get(r.Context(), id)
		if err != nil {
			if errors.Is(err, core.ErrNodeNotFound) {
				http.Error(w, "node not found", http.StatusNotFound)
				return
			}
			http.Error(w, "get node: "+err.Error(), http.StatusInternalServerError)
			return
		}
		defer h.coord.EndpointChanges.Notify()
		if err := h.nodes.SetDisabled(r.Context(), id, disabled); err != nil {
			http.Error(w, "set disabled: "+err.Error(), http.StatusInternalServerError)
			return
		}
		h.notif.Bump(node.Meshnet)
		h.logger.Info("admin set node disabled", "node_id", id, "meshnet", node.Meshnet, "disabled", disabled)
		node.Disabled = disabled
		writeJSON(w, http.StatusOK, toView(node, h.coord.Presence.IsOnline(node.ID)))
	}
}

// setMeshnetNodeDisabled is the meshnet-scoped version of setDisabled, refusing
// cross-meshnet node IDs with 404 so self-hosted admin frontends stay pinned
// to their single meshnet.
func (h *handler) setMeshnetNodeDisabled(disabled, meshOnly bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if meshOnly && !h.coord.SelfHosted() {
			http.NotFound(w, r)
			return
		}
		meshnet, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.Error(w, "bad meshnet id", http.StatusBadRequest)
			return
		}
		nodeID, err := strconv.ParseInt(r.PathValue("nodeID"), 10, 64)
		if err != nil {
			http.Error(w, "bad node id", http.StatusBadRequest)
			return
		}
		node, err := h.nodes.Get(r.Context(), nodeID)
		if err != nil {
			if errors.Is(err, core.ErrNodeNotFound) {
				http.Error(w, "node not found in this meshnet", http.StatusNotFound)
				return
			}
			http.Error(w, "get node: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if node.Meshnet != core.MeshnetID(meshnet) {
			http.Error(w, "node not found in this meshnet", http.StatusNotFound)
			return
		}
		if meshOnly {
			err = h.nodes.SetMeshDisabled(r.Context(), nodeID, disabled)
			node.MeshDisabled = disabled
		} else {
			defer h.coord.EndpointChanges.Notify()
			err = h.nodes.SetDisabled(r.Context(), nodeID, disabled)
			node.Disabled = disabled
		}
		if errors.Is(err, core.ErrNodeNotFound) {
			http.Error(w, "node not found in this meshnet", http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, "set disabled: "+err.Error(), http.StatusInternalServerError)
			return
		}
		h.notif.Bump(node.Meshnet)
		h.logger.Info("admin set node disabled", "node_id", nodeID, "meshnet", node.Meshnet, "disabled", disabled, "mesh_only", meshOnly)
		writeJSON(w, http.StatusOK, toView(node, h.coord.Presence.IsOnline(node.ID)))
	}
}

func platformAccessMode(principal string) string {
	kind, rawID, ok := strings.Cut(principal, ":")
	id, err := strconv.ParseInt(rawID, 10, 64)
	if !ok || err != nil || id <= 0 {
		return ""
	}
	switch kind {
	case "user":
		return "login"
	case "apikey":
		return "agent"
	default:
		return ""
	}
}

func toView(n *core.Node, online bool) nodeView {
	v := nodeView{
		ID:                n.ID,
		Meshnet:           int64(n.Meshnet),
		Name:              n.Name,
		HostName:          n.HostName,
		NamePinned:        n.NamePinned,
		AccessMode:        platformAccessMode(n.EnrolledBy),
		TagsPinned:        n.TagsPinned,
		OwnerUserID:       n.OwnerUserID,
		OS:                n.OS,
		ClientType:        n.ClientType,
		AppVersion:        n.AppVersion,
		CoreVersion:       n.CoreVersion,
		BlockIncoming:     n.BlockIncoming,
		DeviceFingerprint: n.DeviceFingerprint,
		Approved:          n.Approved,
		Online:            online && !n.MeshDisabled,
		Disabled:          n.Disabled,
		MeshDisabled:      n.MeshDisabled,
		Tags:              n.Tags,
		DERPHome:          n.DERPHome,
	}
	if n.Overlay.IsValid() {
		v.Overlay = n.Overlay.String()
	}
	if !n.LastSeen.IsZero() {
		v.LastSeen = n.LastSeen.Format("2006-01-02T15:04:05Z07:00")
	}
	if !n.CreatedAt.IsZero() {
		v.CreatedAt = n.CreatedAt.Format("2006-01-02T15:04:05Z07:00")
	}
	for _, rt := range n.AdvertisedRoutes {
		v.AdvertisedRoutes = append(v.AdvertisedRoutes, rt.String())
	}
	for _, rt := range core.SelectedRealRoutes(n.RealRoutes, n.ApprovedRoutes) {
		v.RealRoutes = append(v.RealRoutes, rt.String())
	}
	for _, rt := range n.ApprovedRoutes {
		v.ApprovedRoutes = append(v.ApprovedRoutes, rt.String())
	}
	if v.ApprovedRoutes == nil {
		v.ApprovedRoutes = []string{}
	}
	for _, host := range n.HostAliasRequests {
		v.HostAliasRequests = append(v.HostAliasRequests, host.String())
	}
	for _, host := range n.ApprovedAliasHosts {
		v.ApprovedAliasHosts = append(v.ApprovedAliasHosts, host.String())
	}
	for _, ra := range core.ActiveRouteAliases(n) {
		v.RouteAliases = append(v.RouteAliases, routeAliasView{Real: ra.Real.String(), Alias: ra.Alias.String(), Host: ra.Host})
	}
	v.AliasAddrs = core.AliasSpend(n.RouteAliases)
	v.RoutesReviewed = n.RoutesReviewed
	if v.Services == nil {
		v.Services = []serviceView{}
	}
	return v
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
