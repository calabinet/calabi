package mesh

import (
	"net/netip"
	"sort"
	"strings"
	"time"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// meshKeepalive keeps NAT bindings warm on relayed/direct peer links.
const meshKeepalive = 25 * time.Second

// WGPeer is the desired WireGuard configuration for one peer.
type WGPeer struct {
	PublicKey meshproto.NodeKey
	// DiscoKey is the peer's hole-punching identity. The datapath needs
	// it to map WireGuard's node key onto the disco key the DISCO prober files
	// validated direct paths under. Zero for a peer that advertises none — such a
	// peer stays relay-only.
	DiscoKey   meshproto.DiscoKey
	AllowedIPs []netip.Prefix
	// Endpoint is the direct UDP address to reach the peer. ZERO in DERP-only
	// mode: traffic goes via the relay keyed by PublicKey until hole
	// punching discovers a direct path and fills this in.
	Endpoint            netip.AddrPort
	DERPHome            string
	PersistentKeepalive time.Duration
}

// WGConfig is the full desired tun/WireGuard state derived from a NetMap. The
// datapath owns the private key; only the public identity travels here.
type WGConfig struct {
	// Legacy name: this is the 3389 source allow-set, including explicit
	// self-hosted RDP grants. It must not be used as an ownership assertion.
	RDPOwners         []netip.Addr
	SSHOwners         []netip.Addr
	RemoteLoginPorts  []uint16
	RemoteLoginGrants []remoteLoginGrant
	NodeKey           meshproto.NodeKey
	OverlayAddr       netip.Addr
	Peers             []WGPeer
	// ExitNode, when non-zero, is the peer this node routes its DEFAULT traffic
	// through (full-tunnel). It's a LOCAL choice (never from the
	// coordinator): the consumer opts in to one advertised exit node. Zero = no
	// exit node — advertised 0.0.0.0/0 routes are then ignored, never auto-used.
	//
	// Whoever sets it must name a peer whose AllowedIPs below carry 0.0.0.0/0
	// (exitOffer). The datapath installs the full-tunnel routes on this field
	// alone and gives WireGuard the default route from the peer's allowed-ips
	// alone; a peer named here without one is every internet-bound packet routed
	// into the tun and dropped.
	ExitNode meshproto.NodeKey
	// RelayByRegion resolves a DERP region code to the relay address serving it.
	// The datapath needs it twice: to reach a peer via THAT peer's
	// home relay, and to keep its own home link on the relay its own region
	// resolves to. Empty for a deployment whose map carries no usable relay.
	RelayByRegion map[string]string
	// SubnetAliases are the stand-in prefixes the coordinator published for THIS
	// node's own subnet routes. The datapath does not route on them — the rewrite
	// is the kernel's — but it carries them so Snapshot can report the mapping.
	// Nobody can use an alias they cannot see: the whole scheme asks a person to
	// dial a different address than the one written on the machine.
	SubnetAliases []SubnetAlias
	// UnaliasedRoutes / AliasBudgetAddrs / AliasUsedAddrs are reported state for
	// the console: which of this node's own routes could not get a stand-in
	// prefix, and the org's budget picture that explains why.
	UnaliasedRoutes  []SubnetAlias
	AliasBudgetAddrs int
	AliasUsedAddrs   int
	// PublishedRoutes are THIS node's own routes the coordinator is routing to it
	// right now, as the real prefixes it advertised (selfPublishedRoutes). Reported
	// state like the three above: an advertised route that is absent here is
	// waiting for approval, and the node's own configuration cannot show that.
	PublishedRoutes []netip.Prefix
	// Filter / FilterEnabled are the node's INBOUND packet filter,
	// straight from the netmap. FilterEnabled false = the coordinator doesn't
	// compile filters, so nothing is filtered.
	Filter        []FilterRule
	FilterEnabled bool
	// BlockIncoming is this MACHINE'S OWN refusal of all inbound connections —
	// a local choice, never from the coordinator, like ExitNode above. It rides
	// in the config rather than being set once on the datapath because a session
	// restart builds a fresh datapath, and a switch that quietly forgot itself on
	// reconnect would be worse than no switch. See PacketFilter.shields.
	BlockIncoming bool
	// SelfRelay is the address of this node's own home relay (RelayByRegion of the
	// node's home region) — where peers relay to reach it, so it must be the link
	// this node listens on. Empty leaves the bootstrap relay in place.
	SelfRelay string
	// RelayGrant is the coordinator's relay authorization, straight from the
	// netmap. It rides on the config for the same reason the filter does:
	// SetConfig receives the FULL desired state on every netmap update, which is
	// exactly the cadence a grant needs to be refreshed at.
	RelayGrant []byte
	// RelayTLS lists, by address, the relays the map marks TLS and how to check
	// each one's certificate (relaytls.go). Every other relay is plaintext.
	RelayTLS map[string]RelayTLS
	// RelayPlatformTrust says this node's coordinator is calabi.net, the only one
	// whose "platform" relay trust it accepts. Not from the netmap — the netmap
	// is what it constrains — but from how the controller checked the
	// coordinator (Controller.PlatformRelays).
	RelayPlatformTrust bool
	// RelayBandwidthKbps / RelayBandwidthBurstKbps is the self-limit for traffic
	// this node sends over a PLATFORM relay. 0 = none. Rides on the config for
	// the same reason the grant does: it is desired state, refreshed whole on
	// every netmap. See relayrate.go.
	RelayBandwidthKbps      uint32
	RelayBandwidthBurstKbps uint32
}

// BuildWGConfig maps a NetMap onto the desired WG state. Pure + deterministic so
// the datapath can diff-and-apply. In DERP-only mode peer Endpoints stay zero;
// once endpoints are present the first is taken as the direct-path hint.
func BuildWGConfig(nm NetMap) WGConfig {
	cfg := WGConfig{NodeKey: nm.Self.NodeKey, OverlayAddr: nm.Self.Overlay}
	service, standard := meshproto.RemoteLoginService(nm.Self.OS)
	if standard != 0 {
		cfg.RemoteLoginPorts = append(cfg.RemoteLoginPorts, standard)
		for _, declaration := range nm.SelfServices {
			if nm.Self.OS == "darwin" {
				break // the Mac agent listens on its fixed port only
			}
			if declaration.Name == service && declaration.Proto == "tcp" && declaration.Port > 0 && declaration.Port <= 65535 {
				cfg.RemoteLoginPorts = append(cfg.RemoteLoginPorts, uint16(declaration.Port))
			}
		}
	}
	for _, p := range nm.Peers {
		if (p.SameOwner || p.RDPAccessAllowed) && p.Overlay.Is4() {
			cfg.RDPOwners = append(cfg.RDPOwners, p.Overlay)
		}
		if p.SameOwner && p.Overlay.Is4() {
			cfg.SSHOwners = append(cfg.SSHOwners, p.Overlay)
		}
		if p.Overlay.Is4() {
			for _, port := range p.RemoteLoginFromPeer {
				cfg.RemoteLoginGrants = append(cfg.RemoteLoginGrants, remoteLoginGrant{p.Overlay, port})
			}
		}
	}
	cfg.Filter, cfg.FilterEnabled = nm.Filter, nm.FilterEnabled
	cfg.RelayGrant = nm.RelayGrant
	cfg.RelayBandwidthKbps, cfg.RelayBandwidthBurstKbps = nm.RelayBandwidthKbps, nm.RelayBandwidthBurstKbps
	cfg.SubnetAliases = nm.SubnetAliases
	for _, r := range nm.UnaliasedRoutes {
		// Reuse the pair type with an empty Alias: "this real prefix, no alias".
		cfg.UnaliasedRoutes = append(cfg.UnaliasedRoutes, SubnetAlias{Real: r})
	}
	cfg.AliasBudgetAddrs, cfg.AliasUsedAddrs = nm.AliasBudgetAddrs, nm.AliasUsedAddrs
	cfg.PublishedRoutes = selfPublishedRoutes(nm)
	cfg.RelayByRegion = relayAddrsByRegion(nm.DERP)
	cfg.RelayTLS = relayTLSByAddr(nm.DERP)
	cfg.SelfRelay = cfg.RelayByRegion[nm.Self.DERPHome]
	for _, p := range nm.Peers {
		wp := WGPeer{
			PublicKey:           p.NodeKey,
			DiscoKey:            p.DiscoKey,
			AllowedIPs:          ownOverlayOnly(p),
			DERPHome:            p.DERPHome,
			PersistentKeepalive: meshKeepalive,
		}
		if len(p.Endpoints) > 0 {
			wp.Endpoint = p.Endpoints[0]
		}
		cfg.Peers = append(cfg.Peers, wp)
	}
	return cfg
}

// meshNodePoolCIDR is the half of the overlay range the coordinator allocates
// NODE addresses from (calabi-coord/internal/core/ipam.go overlayNodePool). The
// other half, 100.96.0.0/11, is the subnet-alias pool and is legitimately
// carried by a subnet router's peer entry — so this is deliberately narrower
// than meshOverlayCIDR.
const meshNodePoolCIDR = "100.64.0.0/11"

// ownOverlayOnly strips any allowed-ip inside the node pool that is not this
// peer's OWN address.
//
// Defence in depth. The coordinator now refuses to
// publish a route inside its own address space, but the consequence of getting
// it wrong lands here and is severe: WireGuard allowed-ips are exclusive, so a
// peer that carries another node's overlay /32 takes over that address on this
// machine — traffic meant for a colleague's device arrives at, and can be
// answered by, whoever claimed it. A node's own /32 is the only reason a peer
// entry should ever mention the node pool, and that is cheap to check here,
// against a netmap from ANY coordinator (older, self-hosted, or compromised).
func ownOverlayOnly(p Peer) []netip.Prefix {
	if !p.Overlay.IsValid() {
		// No overlay address on the peer entry (an older coordinator, or a
		// netmap shape that predates it): we cannot tell a legitimate self
		// address from a claimed one, and stripping both would take the peer
		// off the mesh. Leave it alone — the coordinator-side refusal is the
		// primary control; this is defence in depth.
		return p.AllowedIPs
	}
	pool := netip.MustParsePrefix(meshNodePoolCIDR)
	kept := make([]netip.Prefix, 0, len(p.AllowedIPs))
	for _, aip := range p.AllowedIPs {
		// An exit device's default route overlaps the pool only by containing
		// everything. It cannot take a peer's /32 (WireGuard routes by longest
		// prefix), and the datapath hands it to WireGuard only for the exit this
		// node chose. Stripping it here broke every exit device on every client
		// from 2026-09-10 until this exemption.
		if isDefaultRoute(aip) {
			kept = append(kept, aip)
			continue
		}
		if pool.Overlaps(aip) && !(aip.Addr() == p.Overlay && aip.Bits() == aip.Addr().BitLen()) {
			continue
		}
		kept = append(kept, aip)
	}
	return kept
}

// ResolveExitNode maps a local exit-node selection (a peer name or an overlay
// IP, e.g. "office" or "100.64.0.2") to that peer's node key, so the datapath
// can single out which peer carries the default route. Empty selection, or one
// that matches no peer, yields the zero key (no exit node). Never matches self.
// It finds the peer and nothing more: whether that peer is an exit device right
// now is exitOffer's question.
func ResolveExitNode(nm NetMap, sel string) meshproto.NodeKey {
	sel = strings.TrimSpace(sel)
	if sel == "" {
		return meshproto.NodeKey{}
	}
	byIP, _ := netip.ParseAddr(sel) // ok if it fails; then we match by name only
	for _, p := range nm.Peers {
		if p.Name == sel || (byIP.IsValid() && p.Overlay == byIP) {
			return p.NodeKey
		}
	}
	return meshproto.NodeKey{}
}

// exitOffer reports what the peer this node chose as its exit device offers in
// cfg: whether it can be used as one, and which default routes it carries
// ("none" for none), for the log.
//
// Being in the netmap does not make a peer an exit device. It is one for as long
// as the coordinator publishes a default route for it, which on the platform is
// for as long as an admin approves one — and revoking the approval removes the
// route and leaves the peer. The route that counts is IPv4's: the full tunnel
// captures IPv4 only (splitDefaultV4), so a peer left with ::/0 alone can take
// nothing of what the exit routes would send it.
//
// Read from cfg — the allowed-ips the datapath is about to be handed — and not
// from the netmap, so a default route lost anywhere between the two reads as
// "not offered" rather than as a full tunnel with no peer at the far end of it.
func exitOffer(cfg WGConfig, exit meshproto.NodeKey) (usable bool, offered string) {
	var defaults []string
	for _, p := range cfg.Peers {
		if !p.PublicKey.Equal(exit) {
			continue
		}
		for _, aip := range p.AllowedIPs {
			if !isDefaultRoute(aip) {
				continue
			}
			if aip.Addr().Is4() {
				usable = true
			}
			defaults = append(defaults, aip.String())
		}
	}
	if len(defaults) == 0 {
		return false, "none"
	}
	return usable, strings.Join(defaults, ",")
}

// droppedRoute records an advertised subnet that selectSubnetRoutes declined to
// route into the mesh because it is EQUAL TO or CONTAINED IN a local network
// (see localSubnetWins) — surfaced as a WARN so the operator can see WHY a
// peer's subnet isn't reachable (local wins).
type droppedRoute struct {
	Advertised netip.Prefix
	Local      netip.Prefix
	Peer       meshproto.NodeKey
}

// RoutePolicy is this node's CONSUMER-side stance on the subnet routes its peers
// advertise. Advertising is the publisher's decision and approval is the org
// admin's; this is the third party neither of them speaks for — the machine whose
// kernel routing table the route actually lands in.
//
// It exists because accepting a route is not free: a prefix covering a host that
// also TALKS to this node hijacks the return path for those connections (the
// reply goes into the tun, the far side's cryptokey routing drops it, and the
// connection times out silently). Whether that trade is worth it is a question
// only the receiving machine can answer.
type RoutePolicy struct {
	// Accept installs peers' advertised subnet routes. Off means this node joins
	// the mesh for peer-to-peer traffic only — the overlay always works.
	Accept bool
	// Excludes are prefixes to refuse even when Accept is on: the surgical case,
	// where one advertised prefix collides with this machine's traffic and the
	// rest are wanted. A route is refused if it is EQUAL TO or CONTAINED IN an
	// exclude, so excluding 192.168.1.0/24 also refuses a 192.168.1.22/32 inside
	// it — the operator named a region of address space, not a literal string.
	Excludes []netip.Prefix
}

// RefusedRoute is one advertised prefix this node declined, for logging.
type RefusedRoute struct {
	Prefix netip.Prefix
	Peer   meshproto.NodeKey
	Reason string
}

// refuses reports whether the policy declines prefix p, and why.
func (rp RoutePolicy) refuses(p netip.Prefix) (string, bool) {
	if !rp.Accept {
		return "this node is not accepting subnet routes", true
	}
	for _, ex := range rp.Excludes {
		// Contains-or-equal: an exclude names a region of address space. Comparing
		// only for equality would let a /32 inside an excluded /24 slip through,
		// which is exactly the shape that caused trouble in the first place.
		if ex.Overlaps(p) && ex.Bits() <= p.Bits() {
			return "excluded by this node's route policy (" + ex.String() + ")", true
		}
	}
	return "", false
}

// applyRoutePolicy strips peers' advertised SUBNET routes from cfg according to
// rp, returning the filtered config and what it refused.
//
// Two kinds of allowed-ip are NEVER filtered, whatever the policy says:
//
//   - overlay addresses — that is how a peer is reached at all, and refusing them
//     would silently leave the node in a mesh it cannot talk on.
//   - the default route (0.0.0.0/0) — that is the EXIT NODE mechanism, and using
//     an exit node is already this node's own explicit opt-in (ExitNode). A
//     consumer-side switch about OTHER people's subnets has no business
//     overriding a choice this machine made for itself.
//
// Filtering here rather than at the OS-route layer is deliberate: a refused
// prefix is then absent from WireGuard's allowed-ips, so this node will neither
// send to it nor accept packets from it. Half-refusing (no OS route but still in
// allowed-ips) would leave a peer able to source traffic from that range.
func applyRoutePolicy(cfg WGConfig, rp RoutePolicy) (WGConfig, []RefusedRoute) {
	if rp.Accept && len(rp.Excludes) == 0 {
		return cfg, nil // nothing to do — the common case, no allocation
	}
	// Only node overlay addresses (100.64.0.0/11) are exempt; stand-in subnet
	// aliases (100.96.0.0/11) are subnet routes and must follow Accept/Excludes.
	nodePool := netip.MustParsePrefix(meshNodePoolCIDR)
	var refused []RefusedRoute
	peers := make([]WGPeer, 0, len(cfg.Peers))
	for _, p := range cfg.Peers {
		kept := make([]netip.Prefix, 0, len(p.AllowedIPs))
		for _, aip := range p.AllowedIPs {
			if nodePool.Contains(aip.Addr()) || isDefaultRoute(aip) {
				kept = append(kept, aip)
				continue
			}
			if why, no := rp.refuses(aip); no {
				refused = append(refused, RefusedRoute{Prefix: aip, Peer: p.PublicKey, Reason: why})
				continue
			}
			kept = append(kept, aip)
		}
		p.AllowedIPs = kept
		peers = append(peers, p)
	}
	cfg.Peers = peers
	return cfg, refused
}

// selectSubnetRoutes decides which of the peers' advertised allowed-ips get an OS
// route at the tun. It drops three kinds: overlay /32s (already covered
// by the meshOverlayCIDR route), default routes (0.0.0.0/0 — handled by the exit
// step, never a plain tun route), and — the local-wins rule — any advertisement
// naming address space this machine is already directly attached to, whether that
// is the whole local subnet or one host inside it.
//
// The last case reads simply: nothing a peer says should send traffic into
// WireGuard for an address reachable on this machine's own wire. See
// localSubnetWins for why the host-inside-our-LAN half was added, what it costs
// on client-isolated links, and why it leaves the alias mechanism alone.
//
// A BROADER advertisement (192.168.0.0/16 against a local /24) is still kept:
// the local subnet does not cover it, and longest-prefix match means it never
// wins for local addresses anyway. Pure + deterministic so it can be unit-tested.
func selectSubnetRoutes(peers []WGPeer, overlay netip.Prefix, locals []netip.Prefix) (keep []netip.Prefix, dropped []droppedRoute) {
	seen := map[netip.Prefix]bool{}
	for _, p := range peers {
		for _, aip := range p.AllowedIPs {
			if overlay.Contains(aip.Addr()) || isDefaultRoute(aip) || seen[aip] {
				continue
			}
			if l, ok := localSubnetWins(aip, locals); ok {
				dropped = append(dropped, droppedRoute{Advertised: aip, Local: l, Peer: p.PublicKey})
				continue
			}
			seen[aip] = true
			keep = append(keep, aip)
		}
	}
	return keep, dropped
}

// diffSubnetRoutes reports the OS route changes that move the table from the set
// this datapath installed last time (have) to the one the current netmap selects
// (want): add is want minus have, del is have minus want.
//
// The del half is the point. When a peer stops advertising a CIDR — unpublished,
// or an admin revoked the approval — the peer write has already dropped it from
// WireGuard's allowed-ips. A route left pointing at the tun then BLACKHOLES that
// subnet: packets enter the device and no peer claims them, rather than falling
// back to the physical link. Before this diff existed the route survived until
// the tun went down, so only a client restart cleared it.
//
// Only prefixes WE installed are ever removed — that is the whole reason for
// carrying `have`. Scanning the OS table for routes that merely LOOK like mesh
// routes would delete the operator's own static ones. It also means a prefix
// selectSubnetRoutes DROPPED (covered by a local network) can never be deleted
// here: it never entered `have`, so this can't withdraw the machine's own LAN out
// from under it. (That parenthetical now covers a host inside a local network as
// well as a whole identical one — same rule, wider reach.) Pure + deterministic so it can be unit-tested.
func diffSubnetRoutes(have, want []netip.Prefix) (add, del []netip.Prefix) {
	inWant := make(map[netip.Prefix]bool, len(want))
	for _, p := range want {
		inWant[p] = true
	}
	inHave := make(map[netip.Prefix]bool, len(have))
	for _, p := range have {
		inHave[p] = true
	}
	for _, p := range want {
		if !inHave[p] {
			inHave[p] = true // also dedupes a prefix repeated within want
			add = append(add, p)
		}
	}
	for _, p := range have {
		if !inWant[p] {
			del = append(del, p)
		}
	}
	return add, del
}

// nextSubnetState returns the set to record as installed after an apply, given
// what the netmap wants and whether each OS batch actually succeeded.
//
// It has to be pessimistic in BOTH directions, or one transient OS failure
// becomes permanent: the next apply diffs against this value, and a state that
// lies about what happened produces an empty diff and never retries.
//
//   - a failed DELETE keeps its prefixes in the state, so the next netmap tries
//     the withdrawal again (deleting an already-gone route is tolerated per-OS);
//   - a failed ADD drops its prefixes from the state, so the next netmap tries
//     the install again (adding an existing route is likewise tolerated).
//
// A partially-applied batch is fine under both rules, since every per-OS call is
// idempotent in the direction it is retried.
func nextSubnetState(want, add, del []netip.Prefix, addOK, delOK bool) []netip.Prefix {
	skip := make(map[netip.Prefix]bool, len(add))
	if !addOK {
		for _, p := range add {
			skip[p] = true
		}
	}
	out := make([]netip.Prefix, 0, len(want)+len(del))
	for _, p := range want {
		if !skip[p] {
			out = append(out, p)
		}
	}
	if !delOK {
		// del is have-minus-want, so these cannot duplicate anything above.
		out = append(out, del...)
	}
	return out
}

// refusedFingerprint collapses a refusal set into a comparable string, so the
// controller logs a policy decision when it CHANGES rather than on every netmap
// re-push. Order is the peer iteration order, which is stable for an unchanged
// netmap — a reorder costs one extra log line, never a missed one.
// aliasFingerprint identifies a set of subnet aliases, so the netmap callback
// can tell "the coordinator re-sent the same thing" from "the mapping changed"
// without comparing slices at every push.
func aliasFingerprint(as []SubnetAlias) string {
	if len(as) == 0 {
		return ""
	}
	parts := make([]string, 0, len(as))
	for _, a := range as {
		parts = append(parts, a.Alias.String()+"->"+a.Real.String())
	}
	sort.Strings(parts) // order from the wire is not guaranteed; the SET is what matters
	return strings.Join(parts, ";")
}

func refusedFingerprint(rs []RefusedRoute) string {
	if len(rs) == 0 {
		return ""
	}
	var b strings.Builder
	for _, r := range rs {
		b.WriteString(r.Peer.String())
		b.WriteByte('|')
		b.WriteString(r.Prefix.String())
		b.WriteByte(';')
	}
	return b.String()
}

// droppedFingerprint is a stable identity for a set of local-wins drops, so the
// datapath can log the set when it CHANGES rather than on every netmap push.
//
// Sorted, because the order comes from the peer list and the coordinator does
// not promise one — an unsorted join would "change" whenever two peers swapped
// places and re-log a set that is in fact identical.
func droppedFingerprint(dropped []droppedRoute) string {
	if len(dropped) == 0 {
		return ""
	}
	parts := make([]string, 0, len(dropped))
	for _, dr := range dropped {
		parts = append(parts, dr.Advertised.String()+"<"+dr.Local.String()+"@"+dr.Peer.String())
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}
