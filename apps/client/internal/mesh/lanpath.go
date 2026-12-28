package mesh

import (
	"net"
	"net/netip"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/hostnet"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// lanpath.go — when is a peer's private address really "the LAN"?
//
// A private address that answers proves neither that the peer is nearby nor that
// the packet stayed off the mesh. With accept-routes on, a peer's office address
// is routed into the tun, reaches the peer through its site's subnet router and
// answers perfectly well; behind a gateway that runs the mesh, the same happens
// without this machine having any such route. So the preference for LAN paths is
// given on evidence, not on the shape of the address:
//
//   - The OS must not send the address into our tun (viaTunnel, and the route
//     table in probeRoutes.tunneled). Otherwise it is not probed at all.
//   - It lies in a subnet this machine is attached to AND the peer itself
//     reported it. A source address we merely saw may be a router's SNAT.
//   - Or both ends leave through the same public address, i.e. sit behind one NAT
//     (a home with several routed subnets).
//
// Two sites that use the same numbers (both 192.168.1.0/24) need no rule: the
// probe reaches whatever local machine owns that address, which cannot answer it
// because a pong is authenticated with the peer's key.
type lanClass uint8

const (
	lanNone   lanClass = iota // public, or a private address with no sign of being local
	lanLikely                 // one of the two signs above
	lanSure                   // attached subnet and the same public address
)

const (
	// lanRetryInterval is how often an attached-subnet endpoint is tried while
	// traffic runs over a non-LAN path. One try a minute left a phone, whose first
	// answer after Wi-Fi power save is slow or lost, on the hairpin for minutes.
	lanRetryInterval = 15 * time.Second
	// A LAN endpoint that answers too slowly to be adopted gets a short burst, so
	// that it is judged awake (ARP resolved, radio up) like the path it competes
	// with, which carries traffic and is measured warm.
	lanTrialAnswers = 4
	lanTrialWindow  = 2 * time.Second
	// lanSettledSlack is how much slower than the current path a lanSure endpoint
	// may be after a full burst. Kept below privateToPublicFloor, the threshold for
	// leaving a LAN path, so the two cannot alternate.
	lanSettledSlack = 20 * time.Millisecond
)

// lanTrial is one such burst.
type lanTrial struct {
	ep       netip.AddrPort
	until    time.Time
	answered int
	best     time.Duration
}

func (t lanTrial) wants(ep netip.AddrPort, now time.Time) bool {
	return t.ep == ep && t.answered < lanTrialAnswers && now.Before(t.until)
}

// lanView is what classification needs from the last netmap. Immutable, so the
// prober can read it under its own lock without taking the scheduler's.
type lanView struct {
	subnets []netip.Prefix
	peers   map[meshproto.DiscoKey]map[netip.Addr]bool // addresses each peer reported
}

func isPublicV4(a netip.Addr) bool {
	return a.Is4() && a.IsGlobalUnicast() && !a.IsPrivate() &&
		!netip.MustParsePrefix(meshOverlayCIDR).Contains(a)
}

// classify reports how sure we are that ep reaches the peer over the local network.
func (s *probeScheduler) classify(key meshproto.DiscoKey, ep netip.AddrPort) lanClass {
	addr := ep.Addr().Unmap()
	v := s.lan.Load()
	if !addr.IsPrivate() || v == nil {
		return lanNone
	}
	reported := v.peers[key]
	class := lanNone
	if reported[addr] && inAnyPrefix(addr, v.subnets) {
		class++
	}
	if s.ownEndpoints != nil {
		for _, own := range s.ownEndpoints() {
			if a := own.Addr().Unmap(); isPublicV4(a) && reported[a] {
				class++
				break
			}
		}
	}
	return class
}

// onAttachedSubnet reports whether the peer reported ep inside a subnet this
// machine is attached to.
func (s *probeScheduler) onAttachedSubnet(key meshproto.DiscoKey, ep netip.AddrPort) bool {
	v := s.lan.Load()
	addr := ep.Addr().Unmap()
	return v != nil && addr.IsPrivate() && v.peers[key][addr] && inAnyPrefix(addr, v.subnets)
}

// classify without a scheduler (legacy probing) has only the address to go by.
func (p *discoProber) classify(key meshproto.DiscoKey, ep netip.AddrPort) lanClass {
	if p.scheduler != nil {
		return p.scheduler.classify(key, ep)
	}
	if ep.Addr().IsPrivate() {
		return lanLikely
	}
	return lanNone
}

// tryLAN counts one answer from a LAN endpoint that is competing with a non-LAN
// path. It returns the best round-trip of the burst so far and whether the burst
// is complete. Callers hold p.mu.
func (p *discoProber) tryLAN(peer meshproto.DiscoKey, ep netip.AddrPort, rtt time.Duration, now time.Time) (time.Duration, bool) {
	t := p.trials[peer]
	if t.ep != ep || !now.Before(t.until) {
		t = lanTrial{ep: ep, until: now.Add(lanTrialWindow), best: rtt}
	}
	t.answered++
	t.best = min(t.best, rtt)
	if p.trials == nil {
		p.trials = make(map[meshproto.DiscoKey]lanTrial)
	}
	p.trials[peer] = t
	return t.best, t.answered >= lanTrialAnswers
}

// osRoutesInto asks the OS which source address it would use to reach addr, and
// reports whether that is the tun's own: if so the packet would enter the mesh.
// Connecting a UDP socket is a route lookup; nothing is sent.
func osRoutesInto(overlay, addr netip.Addr) bool {
	if !overlay.IsValid() || !addr.IsValid() {
		return false
	}
	c, err := hostnet.Dialer().Dial("udp", netip.AddrPortFrom(addr.Unmap(), 9).String())
	if err != nil {
		return false // unreachable: the real send reports it
	}
	defer c.Close()
	la, ok := c.LocalAddr().(*net.UDPAddr)
	return ok && la.AddrPort().Addr().Unmap() == overlay
}
