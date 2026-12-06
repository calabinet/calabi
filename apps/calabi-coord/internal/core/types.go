// Package core is the coordinator's deployment-agnostic brain: netmap computation,
// the store/policy/IPAM interfaces, and the domain types. It has ZERO
// control-plane dependencies (no pkg/api) — so this exact package is what the
// self-hosted coordinator ships. The platform build wraps these
// interfaces with multi-tenant / billing / SSO stores; the self-hosted build
// wires the in-memory / file-backed stubs in this file. See the wire_*.go seam
// in cmd/calabi-coord.
package core

import (
	"net/netip"
	"time"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// MeshnetID identifies a mesh network. It equals the org id: one org = one
// meshnet.
type MeshnetID int64

// RouteAlias pairs one advertised subnet with the unique prefix that stands in
// for it on the mesh. Same size, so host bits are positional: alias .222 IS real
// .222, which is what lets the subnet router rewrite with a single stateless
// NETMAP rule rather than a lookup table.
type RouteAlias struct {
	Real  netip.Prefix `json:"real"`
	Alias netip.Prefix `json:"alias"`
	// Host records an individually allocated IPv4 address. Older rows omit it
	// and retain the original prefix or grouped /24 reservation.
	Host bool `json:"host,omitempty"`
}

// Node is a device enrolled in a meshnet.
type Node struct {
	ID      int64
	Meshnet MeshnetID
	Name    string // MagicDNS label — what peers resolve; admin-settable (see nodename.go)
	// HostName is the name the NODE reports at registration (its hostname). It is
	// refreshed on every re-register and is only informational: it tells an admin
	// which machine a renamed node is, and it seeds Name for a fresh node.
	HostName string
	// NamePinned marks a name an admin set from the console. Registration then
	// stops overwriting Name with the node's hostname — otherwise the next daemon
	// reconnect (every restart) would silently undo the rename.
	NamePinned bool
	NodeKey    meshproto.NodeKey
	DiscoKey   meshproto.DiscoKey
	Overlay    netip.Addr       // allocated 100.64.x.x /32
	Endpoints  []netip.AddrPort // discovered candidate endpoints (local + STUN)
	DERPHome   string           // region code of the node's home relay
	// AdvertisedRoutes are the subnet-router CIDRs this node CLAIMS it can
	// forward to. A claim alone routes nothing.
	AdvertisedRoutes []netip.Prefix
	// ApprovedRoutes is the subset an admin allowed; only these ride in peers'
	// allowed_ips. Approving a route hands this node other nodes' traffic for
	// that CIDR, which is why it is an admin decision and not a node's own.
	ApprovedRoutes []netip.Prefix
	// RealRoutes publishes selected IPs/subranges within approved subnets alongside aliases.
	// Each target is forwarded by this node, and need not run a mesh client.
	// Only administrators may set this; clients still apply local-network protection.
	RealRoutes []netip.Prefix
	// SuppressedRealRoutes is computed for the netmap and is never stored.
	SuppressedRealRoutes []netip.Prefix
	// RoutesReviewed records that an admin has managed this node's routes at
	// least once. Until then the node keeps the pre-approval behaviour (claims
	// are honoured), so shipping approval doesn't cut every subnet router that
	// works today — see Coordinator.Register.
	RoutesReviewed bool
	// AliasedRoutes are the advertised CIDRs this node ASKS to be published under
	// a unique stand-in prefix instead of their own addresses. A request, like
	// AdvertisedRoutes: it takes approval to become RouteAliases.
	//
	// A current client asks for EVERY subnet it advertises unless its host cannot
	// install the 1:1 rewrite: whether a route collides with some consumer's LAN
	// is visible to nobody, so it is no longer a per-route guess.
	// The coordinator still
	// aliases only what is asked for, because the request doubles as the signal
	// that the node CAN rewrite: 1.7.1 and older never send it and cannot install
	// the rule, so aliasing their routes unasked would black-hole every one.
	AliasedRoutes      []netip.Prefix
	HostAliasRequests  []netip.Prefix
	ApprovedAliasHosts []netip.Prefix
	// RouteAliases is the allocation: the stand-in prefix this coordinator gave
	// each aliased route. Assigned when the route is both approved and requested,
	// released when either stops being true. Consumers receive the alias, plus
	// the real CIDR when enabled; the node receives both for the 1:1 rewrite.
	RouteAliases []RouteAlias
	// Services are what this node declares it offers. Populated when
	// a netmap / ACL evaluation is computed (see nodesWithServices) — NOT stored
	// on the node row; the registry is its own table.
	Services []Service
	// OwnerUserID is the human whose key enrolled this node (see Identity.UserID).
	// 0 for a node enrolled with an unattributed key. Refreshed on every
	// re-registration: whoever installed it last owns it.
	OwnerUserID int64
	// Tags group nodes for ACL selectors ("tag:server"). Two sources: the auth
	// key (self-hosted coord's config; the node NEVER self-asserts them) and an
	// admin setting them in the console. The platform's identity service
	// carries none, so on SaaS the console is the only source.
	Tags []string
	// TagsPinned means an admin set the tags here, so re-registration must not
	// overwrite them from the auth key. Without it every daemon restart would
	// wipe them on the platform build, where the key carries no tags at all —
	// the same trap NamePinned exists for.
	TagsPinned bool
	// DeviceFingerprint is the daemon's per-install id, SELF-REPORTED. It is a
	// display-only hint that lets the console link a mesh device to its client
	// record; nothing here or downstream authorizes on it. Empty when the
	// daemon has no device registration (self-hosted coord, standalone client).
	DeviceFingerprint string
	ClientType        string
	AppVersion        string
	CoreVersion       string
	// OS is the platform the daemon's runtime reported at registration
	// ("windows", "linux", "darwin"). Self-reported and display-only, like the
	// fingerprint above: it answers "which of these is the Windows box" and
	// nothing authorizes on it. Empty for nodes enrolled before it was
	// collected — a blank, never the word "unknown".
	OS string
	// BlockIncoming is the machine's OWN "refuse all inbound connections" switch,
	// as it last reported. A POINTER because there are three states and only two
	// of them are booleans: nil means the daemon never told us (too old, or never
	// re-registered since the field existed). Rendering nil as false would make
	// every un-upgraded machine claim, positively, that it accepts connections.
	//
	// Reported state ONLY. Enforcement lives in the node's own packet filter, on
	// purpose (it has to hold when the coordinator is unreachable and in orgs
	// that never wrote an ACL) — so clearing this here would not open a machine
	// up, it would only make the console lie.
	BlockIncoming *bool
	// ACLPortless is the capability from the latest registration. A nil value
	// leaves it untouched on declaration-only updates.
	ACLPortless *bool
	ACLICMP     *bool // nil preserves the last registered capability during device edits
	// Approved is device approval: a node enrolled while the meshnet
	// requires approval starts false and reaches nothing until an admin says yes.
	// Defaults TRUE everywhere else, so turning the switch on never retroactively
	// parks devices that already work.
	Approved bool
	// Disabled is an admin kill switch: a disabled node is dropped
	// from every peer's netmap and refused on (re)register, so it can neither be
	// reached nor rejoin until re-enabled. Set out-of-band by the admin surface,
	// never by the node itself; preserved across the node's re-enrollment.
	Disabled bool
	// MeshDisabled only suspends mesh participation on a self-hosted coordinator.
	MeshDisabled bool
	// EnrolledBy is what the node last enrolled with an auth key AS — the
	// principal Authenticator.Resolve named ("user:12", "apikey:34"; "" for a
	// self-hosted key, which names nobody). Re-registration by proof alone
	// (node_reauth) asks the Authenticator whether it still holds.
	EnrolledBy string
	// SignedOut marks a node whose device signed out: it may not re-register by
	// proof alone until it enrolls with an auth key again, which clears it.
	// The record, the address and the seat stay — signing back in is the same
	// device. Set by the node itself (SignOut), unlike Disabled.
	SignedOut bool
	CreatedAt time.Time
	LastSeen  time.Time
}

// NetMap is the ACL-filtered view of a meshnet handed to one node. Peers the
// ACL denies are simply absent (first isolation layer).
type NetMap struct {
	Self  Node
	Peers []Node
	DERP  DERPMap
	// PacketFilter is what Self enforces on INBOUND traffic: compiled
	// from the meshnet's ACL for this node specifically. The peer list above is
	// the host-level gate; this is the narrower port-level one behind it.
	PacketFilter []FilterRule
	RemoteLogins map[int64]RemoteLoginGrant
	// RelayGrant is Self's signed authorization to use relays, opaque to
	// everyone between here and the relay. Empty when this coordinator issues no
	// grants — relays must then not require them. See relaygrant.go.
	RelayGrant []byte
	// UnaliasedRoutes are Self's routes that asked for an alias, were approved,
	// and did NOT get one — because the meshnet is at its budget, the subnet is
	// too large to alias, or the platform pool is full.
	//
	// They are published under their real CIDR, so nothing is broken for the
	// consumers that do not collide with them; the ones that DO collide simply
	// cannot reach them, silently. That silence is the problem this field exists
	// to end: this node's operator is the only person who can act (ask an admin
	// to raise the budget, or advertise a narrower subnet), and until now the
	// only trace was a line in the coordinator's own log.
	//
	// Derived, never stored: "wanted" minus "allocated" is exactly the set.
	UnaliasedRoutes []netip.Prefix
	// AliasBudgetAddrs / AliasUsedAddrs are the meshnet's alias budget and what
	// it currently holds, in addresses. Sent so the node can say WHY rather than
	// just THAT — "your org's budget is 256 and all of it is in use" is
	// actionable; "no alias" is not.
	AliasBudgetAddrs int
	AliasUsedAddrs   int
	// RelayBandwidthKbps / RelayBandwidthBurstKbps is the rate this node should
	// hold ITSELF to over a platform relay.
	// 0 = no self-limit, which is what a self-hosted coordinator always sends.
	RelayBandwidthKbps      uint32
	RelayBandwidthBurstKbps uint32
	// MagicDNS records land here.
}

// DERPMap is the region->relay directory distributed to nodes.
type DERPMap struct {
	Regions []DERPRegion
}

// HasRegion reports whether the map contains a region with this code — the check
// that keeps a node from naming a relay the coordinator never published
// (see Coordinator.SetDERPHome).
func (m DERPMap) HasRegion(code string) bool {
	for _, r := range m.Regions {
		if r.Code == code {
			return true
		}
	}
	return false
}

// DERPRegion is one geographic relay region (reuses the edge fleet footprint).
type DERPRegion struct {
	Code  string // "lax", "sgp", ...
	Nodes []DERPNode
}

// DERPNode is a single calabi-derp relay endpoint.
type DERPNode struct {
	HostName string
	DERPPort int
	STUNPort int
	// TLS is how nodes reach DERPPort; the zero value is the plaintext protocol.
	TLS DERPTLS
}

// DERPTLS says a relay speaks TLS on its DERP port and how a node checks its
// certificate — the way it checks an edge.
// A node told a relay speaks TLS never falls back to plaintext, so a
// source sets it only for a relay it knows serves a certificate that check
// passes: the platform's relays and an organization's own ones say so in their
// registration (Platform); a self-hosted coordinator reads it off the relay the
// way it reads its edge (System or Pin).
type DERPTLS struct {
	// Trust is meshproto.RelayTrustPlatform, RelayTrustSystem or RelayTrustPin;
	// "" is plaintext.
	Trust string
	// Pins are meshproto.CertPin fingerprints, for RelayTrustPin.
	Pins []string
}

// Enabled reports whether nodes reach the relay over TLS.
func (t DERPTLS) Enabled() bool { return t.Trust != "" }

// Equal compares two descriptions, pins in order.
func (t DERPTLS) Equal(o DERPTLS) bool {
	if t.Trust != o.Trust || len(t.Pins) != len(o.Pins) {
		return false
	}
	for i := range t.Pins {
		if t.Pins[i] != o.Pins[i] {
			return false
		}
	}
	return true
}

// Equal compares two relay endpoints field by field.
func (n DERPNode) Equal(o DERPNode) bool {
	return n.HostName == o.HostName && n.DERPPort == o.DERPPort && n.STUNPort == o.STUNPort && n.TLS.Equal(o.TLS)
}
