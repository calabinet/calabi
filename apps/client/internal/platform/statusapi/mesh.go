package statusapi

// WireGuard mesh status for the PLATFORM daemon's :7400 console.
//
// The local/standalone daemon serves /v1/mesh from internal/localweb (a `mesh:`
// YAML block drives it). The platform daemon has no such block — it AUTO-ENROLLS
// from the control plane (see cmd/calabi/daemon_mesh_platform.go) and reports the
// resulting node state here, so the SAME embedded SPA (internal/status/ui) renders
// the mesh on both daemon kinds. Management (disable a node, ACL) stays in the web
// console; this surface is read-only status plus a local pause.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"strings"

	"github.com/calabinet/calabi/apps/client/internal/creds"
	"github.com/calabinet/calabi/apps/client/internal/mesh"
)

// MeshStatusSource is the platform daemon's live mesh state. The mesh
// enrollment controller implements it; nil = this daemon has no mesh subsystem
// wired (the endpoint 404s → the SPA shows "unavailable on this daemon").
type MeshStatusSource interface {
	// MeshStatus is the node's current mesh state. Enabled=false with
	// Paused=false means the org isn't enrolled (not entitled, or the platform
	// hasn't configured a coordinator) — the handler renders that as
	// 404/"unavailable". Paused=true means the operator stopped mesh locally
	// (MeshDown) — the handler returns it 200 so the SPA can offer a Start.
	MeshStatus() MeshStatus
	// MeshDown pauses local mesh participation (leaves the meshnet, stops
	// re-enrolling). Reversible via MeshUp. Idempotent. The org-wide kill switch
	// is the web console's node-disable.
	MeshDown() error
	// MeshUp resumes local mesh participation after a MeshDown: it clears the
	// pause and re-enrolls immediately (no wait for the next poll). Idempotent.
	MeshUp() error
	// Advertise reports this node's current subnet-router / exit-node role.
	Advertise() MeshAdvertise
	// MeshServices reports what this machine DECLARES it offers: entries from
	// the config/flag (marked FromConfig) plus any added from this console.
	MeshServices() []MeshServiceDecl
	// SetMeshServices replaces the CONSOLE-managed declarations and restarts
	// the session so the new set is re-declared. Config-sourced entries are
	// untouched — the file is their source of truth.
	SetMeshServices([]MeshServiceDecl) error
	// SetAdvertise updates the role (routes / exit-node) and restarts the mesh
	// session so the change takes effect. The caller persists it to creds first.
	SetAdvertise(MeshAdvertise) error
	// ProbeRelayLeg drives one segment of the relay path and reports what came
	// back (see MeshRelayProbe). relay names which link; empty means this node's
	// home relay. It measures the LIVE link rather than dialing its own, because
	// a second connection would need either an identity the coordinator has not
	// granted or this node's own key, and the relay hands a key to the newest
	// connection claiming it -- the probe would evict the link it came to measure.
	// oneWay drives the send direction alone (no return traffic), which is what
	// separates a slow network from the relay stalling its own read loop.
	ProbeRelayLeg(ctx context.Context, relay string, size int, rateMbps float64, seconds int, oneWay bool) (MeshRelayProbe, error)
}

// MeshAdvertise is this node's subnet-router / exit-node role — the editable part
// of the mesh page. Routes are the CIDRs it advertises as a subnet router;
// ExitNode advertises it AS an exit node; ExitPeer routes THIS node's default
// traffic through the named exit peer.
type MeshAdvertise struct {
	Routes []string `json:"routes"`
	// AliasRoutes accepts the retired field sent by older settings forms.
	AliasRoutes []string `json:"alias_routes,omitempty"`
	AliasHosts  []string `json:"alias_hosts,omitempty"`
	ExitNode    bool     `json:"advertise_exit_node"`
	ExitPeer    string   `json:"exit_node"`
	// --- the CONSUMER side: what this node accepts FROM peers ---
	//
	// AcceptRoutes is a POINTER so an omitted field means "leave unchanged". The
	// old console posts only the three fields above; without the pointer, every
	// save from an un-upgraded page would silently switch acceptance off.
	AcceptRoutes  *bool    `json:"accept_routes,omitempty"`
	RouteExcludes []string `json:"route_excludes,omitempty"`
	// BlockIncoming refuses every inbound CONNECTION to this machine, whatever
	// the org's access rules allow. Replies to conversations this machine started
	// still come back, so outbound use is unaffected.
	//
	// It is here, on the DEVICE, and not in the web console on purpose: it is the
	// one access-control decision that belongs to the person at the keyboard.
	// Everything else on the mesh — who may reach whom, which routes are live,
	// which services count — is an admin's. This is the receiver's own refusal,
	// and it holds even where the org has never written a rule. Pointer for the
	// same reason as AcceptRoutes: omitted means leave it alone.
	BlockIncoming *bool `json:"block_incoming,omitempty"`
}

// MeshServiceDecl is one service this machine declares on the mesh.
//
// FromConfig marks entries that came from --mesh-service / the config file: the
// console shows them but cannot remove them, because the file would re-declare
// them at the next restart anyway. There is deliberately no "approved" field —
// the daemon knows what it CLAIMED, not what an admin decided; that decision
// lives in the web console.
type MeshServiceDecl struct {
	Name  string `json:"name"`
	Proto string `json:"proto"`
	Port  int    `json:"port"`
	// Target is what THIS machine dials to reach the application, e.g.
	// "127.0.0.1:5432" or a box on its LAN. Empty means 127.0.0.1:<port>.
	// Opening Port in the packet filter does nothing if the app is bound to
	// loopback only, which is why the two are separate.
	Target     string `json:"target,omitempty"`
	Note       string `json:"note,omitempty"`
	FromConfig bool   `json:"from_config,omitempty"`
	// FromConsole marks a service a manager registered in the WEB console. This
	// machine learns of it from the netmap and self-checks it like any other,
	// but it is not this machine's to edit or remove — the console owns it, and
	// persisting it here would create a second row claiming the same name.
	FromConsole bool `json:"from_console,omitempty"`
	// Approved reports whether the coordinator currently includes this service
	// in the node's confirmed netmap SelfServices.
	Approved bool `json:"approved,omitempty"`
	// The machine's own last self-check. Checked=false means it could not
	// test — a udp service, or no observation yet — which is NOT a failure, and
	// the UI must not render it as one.
	//
	// TargetOK && !MeshOK is the case worth having a local view for at all: the
	// app answers where this machine dials it but not on the address peers use,
	// i.e. it is bound to 127.0.0.1. The person who can fix that is standing at
	// this machine.
	Checked  bool `json:"checked,omitempty"`
	TargetOK bool `json:"target_ok,omitempty"`
	MeshOK   bool `json:"mesh_ok,omitempty"`
}

// MeshStatus is the JSON shape for GET /v1/mesh. Mirrors localweb.MeshStatus
// field-for-field (plus Paused) so one SPA type (api/types.ts MeshStatus) serves
// both daemons.
type MeshStatus struct {
	EnrollmentError string `json:"enrollment_error,omitempty"` // stable registration refusal code
	Enabled         bool   `json:"enabled"`
	Up              bool   `json:"up"`
	Paused          bool   `json:"paused,omitempty"` // stopped locally via MeshDown; Start re-enrolls
	Coord           string `json:"coord,omitempty"`
	Relay           string `json:"relay,omitempty"`
	// DerpHome is the region code this node is homed on ("self-…" = the org's own
	// relay); Relay is the address. Lets the overview flag "中继节点：自建".
	DerpHome string `json:"derp_home,omitempty"`
	// RelayRTTMicros is the round trip to that home relay in microseconds (0
	// until its link has answered). This node to ITS relay; each peer's own
	// figure is to the relay carrying that peer, usually a different one.
	RelayRTTMicros int64  `json:"relay_rtt_micros,omitempty"`
	Name           string `json:"name,omitempty"`
	Overlay        string `json:"overlay,omitempty"`
	// OrgID is the org (== meshnet) the RUNNING session enrolled into — not the
	// org the daemon is currently authenticated as. They differ for the moment
	// between an org switch and the re-enrollment, which is exactly when the
	// operator most needs to see it.
	OrgID int64      `json:"org_id,omitempty"`
	Peers []MeshPeer `json:"peers"`
	// SubnetAliases contains active legacy and individual host mappings.
	SubnetAliases []MeshSubnetAlias `json:"subnet_aliases,omitempty"`
	// UnaliasedRoutes contains approved requests waiting for an address.
	UnaliasedRoutes []string `json:"unaliased_routes,omitempty"`
	// AliasBudgetAddrs / AliasUsedAddrs explain WHY, in addresses (a /24 is 256).
	AliasBudgetAddrs int `json:"alias_budget_addrs,omitempty"`
	AliasUsedAddrs   int `json:"alias_used_addrs,omitempty"`
	// PublishedRoutes are this node's OWN routes the coordinator is routing to it
	// right now, named by the prefixes it advertised ("0.0.0.0/0" for an approved
	// exit device). An advertised route missing from here reaches nobody yet — on
	// the platform it is waiting for an admin — and the node's own settings read
	// exactly the same either way, which is why this is reported.
	//
	// Only meaningful with NetmapSeen: before the first netmap an empty list means
	// "not told yet", not "nothing approved".
	PublishedRoutes []string `json:"published_routes,omitempty"`
	NetmapSeen      bool     `json:"netmap_seen,omitempty"`
	// Datapath is this node's own packet accounting — where traffic goes missing
	// (see MeshDatapath). Always emitted, zeroed while the mesh is down.
	Datapath MeshDatapath `json:"datapath"`
}

// MeshSubnetAlias is one subnet behind THIS node and the unique prefix the mesh
// reaches it by. Shown because nobody can dial an address they cannot see: the
// alias scheme deliberately asks a person to use a different address than the
// one written on the machine, so the mapping has to be somewhere they look.
type MeshSubnetAlias struct {
	Alias string `json:"alias"`
	Real  string `json:"real"`
}

// MeshPeerService is one service a peer offers, as the netmap reported it.
// Confirmed services only — the coordinator drops unapproved declarations
// before they reach a client.
type MeshPeerService struct {
	Name  string `json:"name"`
	Proto string `json:"proto"`
	Port  int    `json:"port"`
}

// MeshPeer is one peer's live WireGuard state.
type MeshPeer struct {
	PublicKey string `json:"public_key"`
	// Name is the peer's MagicDNS label, joined in from the netmap. Empty when
	// the netmap has not been seen yet (a peer read straight off WireGuard
	// before the first netmap) — the console falls back to the key then.
	Name string `json:"name,omitempty"`
	// Services is what this peer offers, joined in from the netmap alongside the
	// name. Empty is a real answer ("declares nothing"), not a missing one.
	Services []MeshPeerService `json:"services,omitempty"`
	// OS is the peer's platform as it reported at registration. Empty from a
	// node that enrolled before it was collected — show nothing, not "unknown".
	OS               string            `json:"os,omitempty"`
	AllowedIPs       []string          `json:"allowed_ips"`
	SubnetAliases    []MeshSubnetAlias `json:"subnet_aliases,omitempty"`
	LastHandshakeSec int64             `json:"last_handshake_sec"`
	RxBytes          int64             `json:"rx_bytes"`
	TxBytes          int64             `json:"tx_bytes"`
	// Path is "direct" when hole punching found a working peer-to-peer path,
	// "relay" when traffic goes through the relay. Endpoint carries the direct
	// UDP address in the former case.
	Path     string `json:"path,omitempty"`
	Endpoint string `json:"endpoint,omitempty"`
	// RTTMicros is the direct path's round-trip in microseconds (0 over the
	// relay). "direct" says only that the relay is out of the picture — this says
	// whether the path is any good, which for two machines on one LAN is the
	// difference between the LAN and a hairpin through the ISP.
	RTTMicros int64 `json:"rtt_micros,omitempty"`
	// RelayRTTMicros is the round trip to the RELAY carrying this peer, in
	// microseconds; 0 when the path is direct or the link has not answered. ONE
	// LEG (this node to that relay), never end-to-end to the peer — a separate
	// field from RTTMicros on purpose, because they are different quantities and
	// one field would make the shorter measurement look like the better path.
	RelayRTTMicros int64 `json:"relay_rtt_micros,omitempty"`
	// RelayRegion is the region code of the relay carrying this peer — the PEER'S
	// home relay, which is often not this node's own. "self-…" = the org's own
	// relay, anything else the platform's; empty when the path is direct.
	RelayRegion string `json:"relay_region,omitempty"`
}

// handleMesh serves GET /v1/mesh. Read-only (loopback bind = trust boundary).
func (s *Server) handleMesh(w http.ResponseWriter, _ *http.Request) {
	if s.cfg.Mesh == nil {
		writeError(w, http.StatusNotFound, "mesh not available on this daemon")
		return
	}
	st := s.cfg.Mesh.MeshStatus()
	if !st.Enabled && !st.Paused {
		// Not enrolled AND not locally paused. This used to be a 404 as well, and
		// the SPA — which only reads the status code — rendered it as "this daemon
		// does not support mesh". But EVERY daemon passes through this state at
		// boot: MeshStatus reports Enabled=false until the enrollment poll lands,
		// and that poll is on a 30s ticker, so a first attempt that misses leaves
		// the console telling the user their build has no mesh for half a minute.
		//
		// 503 says the difference the 404 could not: the endpoint exists, this
		// daemon does mesh, it just has no answer YET. Retry-After carries the
		// poll interval so the caller does not have to guess it.
		w.Header().Set("Retry-After", "30")
		writeError(w, http.StatusServiceUnavailable, "mesh not enrolled yet on this daemon")
		return
	}
	if st.Peers == nil {
		st.Peers = []MeshPeer{}
	}
	writeJSON(w, http.StatusOK, st)
}

// handleMeshDown serves POST /v1/mesh/down (local-token gated in Register): pause
// this node's mesh participation. Reversible with POST /v1/mesh/up.
func (s *Server) handleMeshDown(w http.ResponseWriter, _ *http.Request) {
	if s.cfg.Mesh == nil {
		writeError(w, http.StatusNotFound, "mesh not available on this daemon")
		return
	}
	if err := s.cfg.Mesh.MeshDown(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "down"})
}

// handleMeshUp serves POST /v1/mesh/up (local-token gated): resume mesh after a
// MeshDown — clear the pause and re-enroll immediately.
func (s *Server) handleMeshUp(w http.ResponseWriter, _ *http.Request) {
	if s.cfg.Mesh == nil {
		writeError(w, http.StatusNotFound, "mesh not available on this daemon")
		return
	}
	if err := s.cfg.Mesh.MeshUp(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "up"})
}

// subnetRouterSupported answers "can this build actually forward?". It is a
// variable, not a direct call, so a test can pin the answer: the handler must
// behave identically on a Windows dev box and on the Linux CI, and the host's
// GOOS is exactly the kind of hidden input that makes a test pass in one place
// and fail in the other.
var subnetRouterSupported = mesh.SubnetRouterSupported

// newAdvertisementRefused reports whether a requested role change must be turned
// down because this node cannot forward, and why.
//
// Advertising a subnet route is a promise to OTHER machines: they install a route
// pointing here and send traffic into it. Off Linux the daemon has no forwarding
// or NAT backend (mesh.EnableSubnetRouter is a stub), so that promise is a
// blackhole — the peers' packets enter the tun and die, and, being a route, it
// also takes those destinations away from whatever path used to carry them.
// Strictly worse than never advertising.
//
// The rule is "no NEW advertisement", not "no advertisement". Turning a role OFF,
// or saving an unrelated tab while an existing one stays exactly as it is, must
// always go through: a node configured by --advertise-routes or the config file
// (the deliberate escape hatch for an operator who wired up forwarding by hand)
// would otherwise be locked out of the console entirely, unable even to retract
// what it advertises. Pure, so the decision is testable on any OS — including the
// Linux CI where SubnetRouterSupported() is true.
func newAdvertisementRefused(canForward bool, cur, want MeshAdvertise) (string, bool) {
	if canForward {
		return "", false
	}
	had := make(map[string]bool, len(cur.Routes))
	for _, r := range cur.Routes {
		if p, err := netip.ParsePrefix(strings.TrimSpace(r)); err == nil {
			had[p.Masked().String()] = true
		}
	}
	for _, r := range want.Routes {
		p, err := netip.ParsePrefix(strings.TrimSpace(r))
		if err != nil || had[p.Masked().String()] {
			continue // unparseable is the caller's business; unchanged is fine
		}
		return "this device cannot forward traffic (subnet routing is Linux-only), " +
			"so it cannot advertise " + p.Masked().String() + " — peers would route to a dead end", true
	}
	if want.ExitNode && !cur.ExitNode {
		return "this device cannot forward traffic (exit nodes are Linux-only), " +
			"so it cannot offer itself as an exit node", true
	}
	return "", false
}

// handleMeshAdvertiseGet serves GET /v1/mesh/advertise: the node's current
// subnet-router / exit-node role, plus forwarding_supported (true only where the
// daemon can actually forward — see newAdvertisementRefused for what the console
// does with it).
func (s *Server) handleMeshAdvertiseGet(w http.ResponseWriter, _ *http.Request) {
	if s.cfg.Mesh == nil {
		writeError(w, http.StatusNotFound, "mesh not available on this daemon")
		return
	}
	adv := s.cfg.Mesh.Advertise()
	if adv.Routes == nil {
		adv.Routes = []string{}
	}
	// The consumer side lives in creds, not in the advertise state: it is this
	// machine's own stance, not something it announces to the meshnet.
	accept, excludes, blockIncoming := false, []string{}, false
	if c, err := creds.Load(); err == nil && c != nil {
		if c.MeshAcceptRoutes != nil {
			accept = *c.MeshAcceptRoutes
		}
		if c.MeshRouteExcludes != nil {
			excludes = c.MeshRouteExcludes
		}
		if c.MeshBlockIncoming != nil {
			blockIncoming = *c.MeshBlockIncoming
		}
	}
	out := map[string]any{
		"routes":              adv.Routes,
		"alias_hosts":         append([]string{}, adv.AliasHosts...),
		"advertise_exit_node": adv.ExitNode,
		"exit_node":           adv.ExitPeer,
		// Two capabilities, not two settings. forwarding_supported is whether this
		// host can forward at all; alias_supported is whether it can install the
		// 1:1 rewrite that every published route now gets. Neither is a choice —
		// there is no "alias_routes" here any more, because the subset an operator
		// used to pick was a prediction about OTHER people's LANs that they had no
		// way to make. The assigned mapping is read back from /v1/mesh.
		"forwarding_supported": subnetRouterSupported(),
		"accept_routes":        accept,
		"route_excludes":       excludes,
		"block_incoming":       blockIncoming,
	}
	// alias_supported is OMITTED when the daemon could not find out, which the SPA
	// already reads as "no answer" and draws nothing for — the same shape an older
	// daemon that never sent the field produces.
	//
	// Sending `false` for "could not find out" is the bug this replaces: a machine
	// with a live NETMAP rule in PREROUTING was shown "this machine cannot install
	// alias rules", because the probe ran head-on into the daemon's own iptables
	// work and read the lost race as a missing kernel feature.
	if support, _ := mesh.SubnetAliasSupport(s.logger); support != mesh.AliasSupportUnknown {
		out["alias_supported"] = support == mesh.AliasSupportYes
	}
	writeJSON(w, http.StatusOK, out)
}

// handleMeshAdvertiseSet serves POST /v1/mesh/advertise (local-token gated): set
// the node's subnet-router / exit-node role. It validates the CIDRs, persists to
// creds (so the choice survives a restart), then restarts the mesh session so the
// new advertisement takes effect. NOT agent-blocked — this is data-plane routing
// config, like edge-region, not identity.
func (s *Server) handleMeshAdvertiseSet(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Mesh == nil {
		writeError(w, http.StatusNotFound, "mesh not available on this daemon")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	var in MeshAdvertise
	if err := json.Unmarshal(body, &in); err != nil {
		writeError(w, http.StatusBadRequest, "parse: "+err.Error())
		return
	}
	// Normalize + validate the CIDRs (masked to their network); reject garbage so
	// a typo surfaces here, not as a silent no-op at enroll time.
	routes := make([]string, 0, len(in.Routes))
	for _, raw := range in.Routes {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		// mesh.ParseRoute, not netip.ParsePrefix: it also takes a bare address as
		// a host route and refuses anything wider than a /24, which is the same
		// rule the CLI and the config file get. The message it returns is written
		// to be read by the person who typed the route.
		p, perr := mesh.ParseRoute(raw)
		if perr != nil {
			writeError(w, http.StatusBadRequest, "invalid route: "+perr.Error())
			return
		}
		routes = append(routes, p.String())
	}
	adv := MeshAdvertise{Routes: routes, ExitNode: in.ExitNode, ExitPeer: strings.TrimSpace(in.ExitPeer)}
	adv.AliasHosts, err = mesh.AliasHostConfig(in.AliasHosts, s.cfg.Mesh.Advertise().AliasHosts, routes)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Refuse to take on a forwarding role this platform cannot honour. Checked
	// here and not only in the SPA: the switch being greyed out is a courtesy to
	// the person reading the page, this is the actual rule.
	if why, no := newAdvertisementRefused(subnetRouterSupported(), s.cfg.Mesh.Advertise(), adv); no {
		writeError(w, http.StatusBadRequest, why)
		return
	}

	// Persist to creds so the role survives a daemon restart.
	cfg, _ := creds.Load()
	if cfg == nil {
		cfg = &creds.Config{}
	}
	cfg.MeshAdvertiseRoutes = routes
	cfg.MeshAliasHosts = adv.AliasHosts
	cfg.MeshAdvertiseExitNode = adv.ExitNode
	cfg.MeshExitNode = adv.ExitPeer
	// Consumer side. Both are "leave unchanged" when omitted, so a save from a
	// page that predates these fields can't flip them.
	if in.AcceptRoutes != nil {
		v := *in.AcceptRoutes
		cfg.MeshAcceptRoutes = &v
	}
	if in.BlockIncoming != nil {
		v := *in.BlockIncoming
		cfg.MeshBlockIncoming = &v
	}
	if in.RouteExcludes != nil {
		excludes := make([]string, 0, len(in.RouteExcludes))
		for _, raw := range in.RouteExcludes {
			raw = strings.TrimSpace(raw)
			if raw == "" {
				continue
			}
			// ParseExclude, not ParseRoute: a bare address is still a host route
			// here, but the publish width limit deliberately does NOT apply —
			// naming a whole /16 to keep OUT of this machine's routing table is
			// cheap and reasonable, and costs the alias pool nothing.
			p, perr := mesh.ParseExclude(raw)
			if perr != nil {
				writeError(w, http.StatusBadRequest, "invalid excluded route: "+perr.Error())
				return
			}
			excludes = append(excludes, p.String())
		}
		cfg.MeshRouteExcludes = excludes
	}
	if err := creds.Save(cfg); err != nil {
		writeError(w, http.StatusInternalServerError, "persist: "+err.Error())
		return
	}
	if err := s.cfg.Mesh.SetAdvertise(adv); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	acceptOut := false
	if cfg.MeshAcceptRoutes != nil {
		acceptOut = *cfg.MeshAcceptRoutes
	}
	// acceptOut, not cfg.MeshAcceptRoutes: that one is a *bool, and slog prints a
	// pointer as its address — this line logged `accept_routes=0x1dd02ce109ac` for
	// the whole life of the field, i.e. it recorded nothing about the one setting
	// it exists to record.
	s.logger.Info("mesh advertise updated", "routes", routes, "exit_node", adv.ExitNode, "exit_peer", adv.ExitPeer,
		"accept_routes", acceptOut, "route_excludes", cfg.MeshRouteExcludes)
	excludesOut := cfg.MeshRouteExcludes
	if excludesOut == nil {
		excludesOut = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"routes":               routes,
		"advertise_exit_node":  adv.ExitNode,
		"exit_node":            adv.ExitPeer,
		"forwarding_supported": subnetRouterSupported(),
		"accept_routes":        acceptOut,
		"route_excludes":       excludesOut,
	})
}

// handleNetCheck runs an on-demand NAT and local/public IP diagnostic for the
// platform daemon. Stage 1 probes our own Edge STUN servers from the live DERP
// map; Stage 2 may use public RFC 5780 STUN servers only on this explicit
// user-triggered call to refine Cone NAT into NAT1/NAT2/NAT3.
func (s *Server) handleNetCheck(w http.ResponseWriter, r *http.Request) {
	var overlay string
	var stunServers []string
	var natStunServers []string
	if s.cfg.Mesh != nil {
		st := s.cfg.Mesh.MeshStatus()
		overlay = st.Overlay
		if src, ok := s.cfg.Mesh.(interface{ STUNServers() []string }); ok {
			stunServers = src.STUNServers()
		}
		if src, ok := s.cfg.Mesh.(interface{ NATStunServers() []string }); ok {
			natStunServers = src.NATStunServers()
		}
	}
	writeJSON(w, http.StatusOK, mesh.CheckNAT(r.Context(), mesh.NATCheckOptions{
		OverlayIP:       overlay,
		STUNServers:     stunServers,
		RFC5780Servers:  natStunServers,
		AllowPublicSTUN: true,
	}))
}
