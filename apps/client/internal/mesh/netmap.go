// Package mesh is the calabi client's WireGuard mesh subsystem. It
// speaks ONLY pkg/mesh-proto (the intentionally-public coordination + relay
// contract) — never pkg/api — so it links cleanly into the self-hosted client
// (enforced by scripts/export-public.sh).
//
// The first slice was the control-plane plumbing — the netmap model
// (this file) and the coordinator client (coord.go). The DERP relay client and
// the WireGuard tun datapath (which need a real tun device / privileges, not
// exercisable in CI) came behind the Datapath seam after it.
package mesh

import (
	"encoding/hex"
	"fmt"
	"net/netip"
	"time"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
	meshpb "github.com/calabinet/calabi/pkg/mesh-proto/meshpb"
)

// PeerService is one service a peer offers: what to call it, and what to dial.
// Only confirmed services reach a client — the coordinator drops unapproved
// declarations before the netmap, the same place the ACL drops them.
type PeerService struct {
	Name  string
	Proto string
	Port  int
}

// Peer is one node the local node may reach, as resolved from a NetMap.
type Peer struct {
	RDPPin                                 string
	SameOwner                              bool
	RDPAccessAllowed                       bool
	RemoteLoginToPeer, RemoteLoginFromPeer []uint16
	DeclarationError                       string `json:"-"`
	FileTransfer                           *meshpb.FileTransferInfo
	NodeID                                 int64
	Name                                   string // MagicDNS label
	Services                               []PeerService
	OS                                     string // "windows" / "linux" / "darwin"; "" from an older node
	NodeKey                                meshproto.NodeKey
	DiscoKey                               meshproto.DiscoKey
	Overlay                                netip.Addr
	AllowedIPs                             []netip.Prefix
	SubnetAliases                          []SubnetAlias
	Endpoints                              []netip.AddrPort
	DERPHome                               string
}

// SubnetAlias is one real subnet behind this node and the unique prefix the mesh
// reaches it by — so that a consumer whose own LAN uses the same addresses can
// still reach it. Granted for every advertised route that can get one, not only
// for LANs known to collide, since nobody can see which ones do.
//
// Same size, always: host bits are positional, so alias .222 IS real .222. That
// is what makes the rewrite a single stateless rule instead of a table.
type SubnetAlias struct {
	Alias netip.Prefix
	Real  netip.Prefix
}

// NetMap is the client-side view of the meshnet: self + the ACL-filtered peers
// + the relay directory. Built from a meshpb.NetMap via FromNetMap.
type NetMap struct {
	FileTransferSupported bool
	Self                  Peer
	Peers                 []Peer
	DERP                  DERPMap
	// Filter is what THIS node enforces on inbound traffic, meaningful
	// only when FilterEnabled — see below.
	Filter []FilterRule
	// FilterEnabled says the coordinator compiled Filter authoritatively. When
	// false (an older coordinator that doesn't send one) the node must not filter
	// at all; when true, an EMPTY Filter means "nothing may reach me". The two
	// cases are indistinguishable from the list alone, and guessing either way is
	// an outage for the other.
	FilterEnabled bool
	// SubnetAliases are the stand-in prefixes the coordinator published for THIS
	// node's aliased subnet routes, sent only to this node. Peers see the alias
	// in this node's allowed-ips and never the real CIDR; this node needs both to
	// install the 1:1 rewrite between them. Empty for every node that is not an
	// aliased subnet router, which is nearly all of them.
	SubnetAliases []SubnetAlias
	// UnaliasedRoutes are this node's own routes that asked for a stand-in prefix
	// and did not get one (the org is at its alias budget, the subnet is too
	// large, or the pool is full). They publish under their real CIDR, so only
	// consumers whose own LAN collides with them lose access — silently, which is
	// why this is surfaced rather than left in the coordinator's log.
	UnaliasedRoutes []netip.Prefix
	// AliasBudgetAddrs / AliasUsedAddrs let the console say WHY: "your org's
	// budget is 256 addresses and all of it is in use", rather than "no alias".
	AliasBudgetAddrs int
	AliasUsedAddrs   int
	// RelayBandwidthKbps / RelayBandwidthBurstKbps is the rate this node holds
	// ITSELF to for traffic it sends over a PLATFORM relay. 0 = no self-limit,
	// which is what an older coordinator and every self-hosted one send.
	//
	// Self-limiting, not enforcement — the relay polices the same numbers. The
	// point is that pacing costs nothing while being policed costs a dropped
	// packet, and the TCP inside a WireGuard tunnel only learns a limit exists
	// by losing one. Direct (hole-punched) traffic is never counted against it.
	RelayBandwidthKbps      uint32
	RelayBandwidthBurstKbps uint32

	// RelayGrant is the coordinator's signed authorization for this node to use
	// relays. Opaque: the node hands the bytes to a relay, which verifies
	// them offline against the coordinator's public key. Empty from a coordinator
	// that doesn't issue grants — relays must then not require them.
	RelayGrant []byte
	// SelfServices is the coordinator's registry of the services registered on
	// THIS node, used for the self-check and to identify which custom
	// SSH or RDP ports the inbound login guard must enforce. It exists because the
	// registry is not only what this node declared: a manager can enter a
	// service in the console, and nothing else pushes that back down, so
	// without it such a service could never be observed at all.
	//
	// It grants nothing by itself. Empty from a coordinator that predates the field, in which
	// case the node checks its own declarations exactly as before.
	SelfServices []DeclaredService
}

// FilterRule allows traffic from any of SrcCIDRs to any of DstPorts on THIS
// node. The coordinator compiles the meshnet's ACL into these per
// node; the node enforces them on inbound traffic — the receiver's own copy of
// the rules is the one a compromised sender cannot argue with.
type FilterRule struct {
	SrcCIDRs []netip.Prefix
	DstPorts []PortRange
}

// PortRange is an inclusive span for one protocol ("tcp", "udp", or "" = any).
type PortRange struct {
	First uint16
	Last  uint16
	Proto string
}

// filterFromProto converts the wire filter, SKIPPING malformed entries the same
// way peers are skipped. A rule we can't parse must not silently widen access,
// so a rule with no usable source or no usable port is dropped entirely rather
// than kept as a partial (and therefore broader) rule.
func filterFromProto(in []*meshpb.FilterRule) []FilterRule {
	out := make([]FilterRule, 0, len(in))
	for _, r := range in {
		var fr FilterRule
		for _, c := range r.GetSrcCidrs() {
			pfx, err := netip.ParsePrefix(c)
			if err != nil {
				continue
			}
			fr.SrcCIDRs = append(fr.SrcCIDRs, pfx)
		}
		for _, p := range r.GetDstPorts() {
			if p.GetFirst() > 65535 || p.GetLast() > 65535 || p.GetLast() < p.GetFirst() {
				continue
			}
			fr.DstPorts = append(fr.DstPorts, PortRange{
				First: uint16(p.GetFirst()), Last: uint16(p.GetLast()), Proto: p.GetProto(),
			})
		}
		if len(fr.SrcCIDRs) == 0 || len(fr.DstPorts) == 0 {
			continue
		}
		out = append(out, fr)
	}
	return out
}

// DERPMap is the relay directory (region -> relay nodes).
type DERPMap struct {
	Regions []DERPRegion
}

// DERPRegion groups relays by geography.
type DERPRegion struct {
	Code  string
	Nodes []DERPNode
}

// DERPNode is one relay endpoint.
type DERPNode struct {
	HostName string
	DERPPort int
	STUNPort int
	// TLS is how to reach DERPPort; the zero value is the plaintext protocol.
	TLS RelayTLS
}

// RelayTLS is what the relay map says about reaching a relay over TLS
// (meshpb.DERPNodeTLS): the trust to check its certificate with —
// meshproto.RelayTrustPlatform, RelayTrustSystem or RelayTrustPin — and, for a
// pin, the fingerprints. The zero value is plaintext. A relay marked TLS is
// dialed over TLS only, and left alone when its trust cannot be applied here
// (relayTLSConfig): falling back to plaintext would hand whoever blocks the TLS
// a downgrade.
type RelayTLS struct {
	Trust string
	Pins  []string
}

// Enabled reports whether the relay is to be reached over TLS.
func (t RelayTLS) Enabled() bool { return t.Trust != "" }

// Equal compares two descriptions, pins in order.
func (t RelayTLS) Equal(o RelayTLS) bool {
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

// FromNetMap converts the wire NetMap into the client model. It fails only if
// self is unusable (missing, or an unparseable node key / overlay); individual
// malformed peer entries are SKIPPED (best-effort) rather than dropping the
// whole map, so one bad row can't sever the mesh.
func FromNetMap(pb *meshpb.NetMap) (NetMap, error) {
	return fromNetMap(pb, true)
}

func fromNetMap(pb *meshpb.NetMap, withPeers bool) (NetMap, error) {
	if pb == nil || pb.GetSelf() == nil {
		return NetMap{}, fmt.Errorf("mesh: netmap has no self")
	}
	self, err := peerFromProto(pb.GetSelf())
	if err != nil {
		return NetMap{}, fmt.Errorf("mesh: self: %w", err)
	}
	nm := NetMap{
		FileTransferSupported: pb.GetFileTransferSupported(),
		Self:                  self,
		DERP:                  derpFromProto(pb.GetDerpMap()),
		Filter:                filterFromProto(pb.GetPacketFilter()),
		FilterEnabled:         pb.GetFilterEnabled(),
		RelayGrant:            pb.GetRelayGrant(),

		RelayBandwidthKbps:      pb.GetRelayBandwidthKbps(),
		RelayBandwidthBurstKbps: pb.GetRelayBandwidthBurstKbps(),
	}
	for _, ps := range pb.GetSelfServices() {
		if ps.GetName() == "" {
			continue // a nameless entry can't be reported against; drop it
		}
		nm.SelfServices = append(nm.SelfServices, DeclaredService{
			Name:   ps.GetName(),
			Proto:  ps.GetProto(),
			Port:   int(ps.GetPort()),
			Target: ps.GetTarget(),
			Note:   ps.GetNote(),
		})
	}
	for _, pa := range pb.GetSubnetAliases() {
		alias, aerr := netip.ParsePrefix(pa.GetAlias())
		real, rerr := netip.ParsePrefix(pa.GetReal())
		// Both halves or neither: half a mapping would install a rewrite to
		// nowhere, which is worse than not aliasing that subnet at all. Same
		// sizes for the same reason the coordinator allocates them that way — a
		// mismatched pair cannot be expressed as a 1:1 rewrite.
		if aerr != nil || rerr != nil || alias.Bits() != real.Bits() {
			continue
		}
		nm.SubnetAliases = append(nm.SubnetAliases, SubnetAlias{Alias: alias.Masked(), Real: real.Masked()})
	}
	for _, raw := range pb.GetUnaliasedRoutes() {
		if p, err := netip.ParsePrefix(raw); err == nil {
			nm.UnaliasedRoutes = append(nm.UnaliasedRoutes, p.Masked())
		}
	}
	nm.AliasBudgetAddrs = int(pb.GetAliasBudgetAddrs())
	nm.AliasUsedAddrs = int(pb.GetAliasUsedAddrs())
	if withPeers && len(pb.Peers) > 0 {
		nm.Peers = make([]Peer, 0, len(pb.Peers))
	}
	for _, pp := range pb.GetPeers() {
		if !withPeers {
			break
		}
		p, err := peerFromProto(pp)
		if err != nil {
			continue // skip malformed peer, keep the rest
		}
		nm.Peers = append(nm.Peers, p)
	}
	return nm, nil
}

// netMapConverter belongs to a single Watch stream. The decoder keeps unchanged
// peer messages by identity; reuse their parsed, read-only values without key /
// IP parsing on every delta. Only the latest graph is retained. Callback maps
// and their nested slices are read-only, and updates never mutate old maps.
type netMapConverter struct {
	wire  []*meshpb.Peer
	peers []Peer
}

func (c *netMapConverter) convert(pb *meshpb.NetMap) (NetMap, error) {
	nm, err := fromNetMap(pb, false)
	if err != nil {
		return NetMap{}, err
	}
	if len(pb.Peers) > 0 {
		nm.Peers = make([]Peer, 0, len(pb.Peers))
	}
	w, m := 0, 0
	for _, p := range pb.Peers {
		// Sequenced decoder output is sorted and validated. Malformed peers
		// remain skipped, so advance wire and parsed cursors independently.
		for w < len(c.wire) && c.wire[w].NodeId < p.NodeId {
			w++
		}
		for m < len(c.peers) && c.peers[m].NodeID < p.NodeId {
			m++
		}
		if w < len(c.wire) && c.wire[w] == p && m < len(c.peers) && c.peers[m].NodeID == p.NodeId && p.FileTransfer == nil {
			nm.Peers = append(nm.Peers, c.peers[m])
			continue
		}
		// File transfer authorization is time-dependent even for an unchanged
		// protobuf. Always revalidate it, including expiry and key binding.
		parsed, err := peerFromProto(p)
		if err == nil {
			nm.Peers = append(nm.Peers, parsed)
		}
	}
	c.wire, c.peers = pb.Peers, nm.Peers
	return nm, nil
}

func peerFromProto(pp *meshpb.Peer) (Peer, error) {
	nk, err := meshproto.ParseNodeKey(pp.GetNodeKey())
	if err != nil {
		return Peer{}, fmt.Errorf("node_key: %w", err)
	}
	p := Peer{SameOwner: pp.GetSameOwner(), RDPAccessAllowed: pp.GetRdpAccessAllowed(), NodeID: pp.GetNodeId(), Name: pp.GetName(), NodeKey: nk, DERPHome: pp.GetDerpHome(), OS: pp.GetOs()}
	for _, port := range pp.GetRemoteLoginToPeer() {
		if port > 0 && port <= 65535 {
			p.RemoteLoginToPeer = append(p.RemoteLoginToPeer, uint16(port))
		}
	}
	for _, port := range pp.GetRemoteLoginFromPeer() {
		if port > 0 && port <= 65535 {
			p.RemoteLoginFromPeer = append(p.RemoteLoginFromPeer, uint16(port))
		}
	}
	if (p.SameOwner || p.RDPAccessAllowed || len(p.RemoteLoginToPeer) > 0) && p.OS == "windows" && len(pp.GetRdpCertificateSha256()) == 32 {
		p.RDPPin = hex.EncodeToString(pp.GetRdpCertificateSha256())
	}
	// A malformed optional declaration disables only file transfer, never mesh.
	if _, err := meshproto.VerifyFileTransfer(nk, pp.GetFileTransfer(), time.Now()); err == nil {
		p.FileTransfer = cloneFileTransfer(pp.GetFileTransfer())
	} else if pp.GetFileTransfer() != nil {
		p.DeclarationError = err.Error()
	}
	for _, sv := range pp.GetServices() {
		if sv.GetName() == "" {
			continue // a nameless service selects nothing; don't render a blank row
		}
		p.Services = append(p.Services, PeerService{
			Name: sv.GetName(), Proto: sv.GetProto(), Port: int(sv.GetPort()),
		})
	}

	// disco_key is optional: a node from before hole punching has none.
	if dk := pp.GetDiscoKey(); dk != "" {
		if k, err := meshproto.ParseDiscoKey(dk); err == nil {
			p.DiscoKey = k
		}
	}
	if oa := pp.GetOverlayAddr(); oa != "" {
		addr, err := netip.ParseAddr(oa)
		if err != nil {
			return Peer{}, fmt.Errorf("overlay_addr %q: %w", oa, err)
		}
		p.Overlay = addr
	}
	for _, cidr := range pp.GetAllowedIps() {
		pfx, err := netip.ParsePrefix(cidr)
		if err != nil {
			return Peer{}, fmt.Errorf("allowed_ip %q: %w", cidr, err)
		}
		p.AllowedIPs = append(p.AllowedIPs, pfx)
	}
	for _, pa := range pp.GetSubnetAliases() {
		alias, aerr := netip.ParsePrefix(pa.GetAlias())
		real, rerr := netip.ParsePrefix(pa.GetReal())
		if aerr != nil || rerr != nil || alias.Bits() != real.Bits() {
			continue
		}
		p.SubnetAliases = append(p.SubnetAliases, SubnetAlias{Alias: alias.Masked(), Real: real.Masked()})
	}
	for _, ep := range pp.GetEndpoints() {
		ap, err := netip.ParseAddrPort(ep)
		if err != nil {
			continue // endpoints are hints; skip unparseable ones
		}
		p.Endpoints = append(p.Endpoints, ap)
	}
	return p, nil
}

func derpFromProto(pb *meshpb.DERPMap) DERPMap {
	var out DERPMap
	if pb == nil {
		return out
	}
	for _, r := range pb.GetRegions() {
		reg := DERPRegion{Code: r.GetCode()}
		for _, n := range r.GetNodes() {
			dn := DERPNode{
				HostName: n.GetHostName(),
				DERPPort: int(n.GetDerpPort()),
				STUNPort: int(n.GetStunPort()),
			}
			if t := n.GetTls(); t != nil {
				// An entry that says TLS with no trust named is still TLS: it
				// must not read as plaintext. relayTLSConfig refuses it.
				dn.TLS = RelayTLS{Trust: t.GetTrust(), Pins: append([]string(nil), t.GetPins()...)}
				if dn.TLS.Trust == "" {
					dn.TLS.Trust = relayTrustUnnamed
				}
			}
			reg.Nodes = append(reg.Nodes, dn)
		}
		out.Regions = append(out.Regions, reg)
	}
	return out
}
