package mesh

import (
	"context"
	"net/netip"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

const (
	probeIdle                     = time.Minute
	probeCandidateLimit           = 32
	probeAdvertisedLimit          = 24 // leave room for authenticated NAT source learning
	probePrivateBeforePublicLimit = 4  // try normal LAN adapters before public, without stalling behind 20+ virtual bridges
	callMeMaybeInitialDelay       = time.Second
	callMeMaybeRecvCooldown       = 10 * time.Second
	pingBoostCooldown             = 10 * time.Second
	// rebindAfterSyncAttempts is how many consecutive CallMeMaybe rounds an
	// active relayed peer must exhaust without establishing ANY direct path on
	// this device before we rotate magicSock's local UDP port.
	rebindAfterSyncAttempts = 4
	rebindCooldownDesktop   = 5 * time.Minute
	rebindCooldownMobile    = 10 * time.Minute
)

// probeScheduler owns periodic discovery. Only authenticated, decrypted inner
// packets (and local outbound packets) extend activity; transport keepalives do
// not. The forwarding path uses an immutable route table and atomic timestamps.
type probeScheduler struct {
	p               *discoProber
	mu              sync.Mutex
	peers           map[meshproto.DiscoKey]*scheduledPeer
	order           []meshproto.DiscoKey
	cursor          int
	lowCursor       int
	syncCursor      int
	rate            float64
	burst           float64
	tokens          float64
	refill          time.Time
	highTokens      float64
	lowTokens       float64
	syncRate        float64
	syncBurst       float64
	syncTokens      float64
	syncRefill      time.Time
	syncMaxInterval time.Duration
	wake            chan struct{}
	routes          atomic.Pointer[probeRoutes]
	sent            atomic.Uint64
	failed          atomic.Uint64
	limited         atomic.Uint64
	highSent        atomic.Uint64
	lowSent         atomic.Uint64
	maxWaitNs       atomic.Uint64
	retries         atomic.Uint64
	timeouts        atomic.Uint64
	confirmed       atomic.Uint64
	runs            atomic.Uint64
	syncSent        atomic.Uint64
	syncRecv        atomic.Uint64
	syncLimited     atomic.Uint64
	rebinds         atomic.Uint64
	paused          atomic.Bool
	rebindCooldown  time.Duration
	lastRebind      time.Time
	onSocketStuck   func()
	replyCursor     int
	replyPending    int
	replyTokens     float64
	replyRefill     time.Time
	replyStats      probeReplyStats
	reply           func(meshproto.DiscoKey, discoTxID, netip.AddrPort) error
	// send is replaced only by deterministic tests, before the scheduler runs.
	send         func(meshproto.DiscoKey, netip.AddrPort) error
	sendSync     func(meshproto.DiscoKey, []netip.AddrPort) error
	ownEndpoints func() []netip.AddrPort
	localSubnets func() []netip.Prefix
	subnets      []netip.Prefix
	lan          atomic.Pointer[lanView]
}

type scheduledPeer struct {
	key           meshproto.DiscoKey
	active        atomic.Int64
	candidates    []probeCandidate
	lastSend      time.Time
	lastActive    time.Time
	remoteUntil   time.Time
	remoteNext    time.Time
	pingBoostNext time.Time
	syncSince     time.Time
	syncNext      time.Time
	syncAttempt   int
	syncRecvNext  time.Time
	primary       netip.AddrPort
	replies       []queuedProbeReply
	replyTokens   float64
	replyRefill   time.Time
}

type probeCandidate struct {
	ep       netip.AddrPort
	next     time.Time
	attempt  int
	learned  bool
	queuedAt time.Time
}

type probeRoutes struct {
	exact    map[netip.Addr]*scheduledPeer
	prefixes map[netip.Prefix]*scheduledPeer
	bits     []int
	// locals are the subnets this machine was attached to when these routes were
	// chosen. An advertised prefix inside one gets no OS route (localSubnetWins)
	// though it stays in AllowedIPs, and a broader one loses to it by prefix length.
	locals []netip.Prefix
}

func newProbeScheduler(p *discoProber, rate int) *probeScheduler {
	burst := 10
	syncRate := 10.0
	syncBurst := 5.0
	syncMax := time.Minute
	rebindCooldown := rebindCooldownDesktop
	if rate <= 20 {
		burst = 5
		syncRate = 5.0
		syncBurst = 3.0
		syncMax = 2 * time.Minute
		rebindCooldown = rebindCooldownMobile
	}
	s := &probeScheduler{
		p:               p,
		peers:           make(map[meshproto.DiscoKey]*scheduledPeer),
		rate:            float64(rate),
		burst:           float64(burst),
		tokens:          float64(burst),
		syncRate:        syncRate,
		syncBurst:       syncBurst,
		syncTokens:      syncBurst,
		syncMaxInterval: syncMax,
		rebindCooldown:  rebindCooldown,
		wake:            make(chan struct{}, 1),
	}
	s.send = p.sendProbe
	s.reply = func(key meshproto.DiscoKey, tx discoTxID, from netip.AddrPort) error {
		return p.ms.sendDisco(from, key, discoMessage{Type: discoPong, Tx: tx, Src: from})
	}
	if p != nil && p.ms != nil {
		s.ownEndpoints = p.ms.AdvertisedEndpoints
	}
	s.highTokens = s.burst * .8
	s.lowTokens = s.burst * .2
	return s
}

func (s *probeScheduler) setSyncSender(fn func(meshproto.DiscoKey, []netip.AddrPort) error) {
	s.mu.Lock()
	s.sendSync = fn
	s.mu.Unlock()
	if fn != nil {
		s.signal()
	}
}

func (s *probeScheduler) setSocketStuckHandler(fn func()) {
	s.mu.Lock()
	s.onSocketStuck = fn
	s.mu.Unlock()
}

func (s *probeScheduler) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// update changes candidates without restarting unchanged peers or trusting stale
// paths. In particular, grant refreshes and endpoint ordering are not events.
func (s *probeScheduler) update(peers []Peer) {
	var subnets []netip.Prefix
	if s.localSubnets != nil {
		subnets = s.localSubnets()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subnets = subnets
	view := &lanView{subnets: subnets, peers: make(map[meshproto.DiscoKey]map[netip.Addr]bool, len(peers))}
	for _, peer := range peers {
		addrs := make(map[netip.Addr]bool, len(peer.Endpoints))
		for _, ep := range peer.Endpoints {
			addrs[ep.Addr().Unmap()] = true
		}
		view.peers[peer.DiscoKey] = addrs
	}
	s.lan.Store(view)
	keep := make(map[meshproto.DiscoKey]bool, len(peers))
	for _, peer := range peers {
		key := peer.DiscoKey
		if key.IsZero() {
			continue
		}
		keep[key] = true
		sp := s.peer(key)
		rawEps := make([]netip.AddrPort, 0, len(peer.Endpoints))
		for _, ep := range peer.Endpoints {
			if ep.IsValid() && !s.isTunnelRouted(ep.Addr()) {
				rawEps = append(rawEps, ep)
			}
		}
		eps := boundedProbeEndpoints(rawEps, subnets)
		next := make([]probeCandidate, 0, min(len(eps), probeCandidateLimit))
		for _, ep := range eps {
			if !ep.IsValid() || (len(next) > 0 && next[len(next)-1].ep == ep) {
				continue
			}
			c := probeCandidate{ep: ep}
			for _, old := range sp.candidates {
				if old.ep == ep {
					c = old
					c.learned = false
					break
				}
			}
			next = append(next, c)
			if len(next) == probeCandidateLimit {
				break
			}
		}
		// A topology refresh must not restart discovery of live learned paths.
		for _, old := range sp.candidates {
			if !old.learned || len(next) >= probeCandidateLimit || s.isTunnelRouted(old.ep.Addr()) {
				continue
			}
			duplicate := false
			for _, c := range next {
				if c.ep == old.ep {
					duplicate = true
					break
				}
			}
			if !duplicate {
				next = append(next, old)
			}
		}
		sp.candidates = next
	}
	for key := range s.peers {
		if !keep[key] {
			s.replyPending -= len(s.peers[key].replies)
			delete(s.peers, key)
		}
	}
	s.order = s.order[:0]
	for key := range s.peers {
		s.order = append(s.order, key)
	}
	sort.Slice(s.order, func(i, j int) bool { return s.order[i].String() < s.order[j].String() })
	// Retire removed peers immediately, even if an old pong arrives afterwards.
	s.p.mu.Lock()
	for key := range s.p.paths {
		if !keep[key] {
			delete(s.p.paths, key)
		}
	}
	for key := range s.p.learned {
		if !keep[key] {
			delete(s.p.learned, key)
		}
	}
	for key := range s.p.trials {
		if !keep[key] {
			delete(s.p.trials, key)
		}
	}
	for tx, pp := range s.p.pending {
		if !keep[pp.peer] {
			delete(s.p.pending, tx)
		}
	}
	s.p.mu.Unlock()
	s.signal()
}

func inAnyPrefix(addr netip.Addr, prefixes []netip.Prefix) bool {
	if !addr.IsValid() || len(prefixes) == 0 {
		return false
	}
	addr = addr.Unmap()
	for _, p := range prefixes {
		if p.IsValid() && p.Contains(addr) {
			return true
		}
	}
	return false
}

func sortEndpointsByFamily(eps []netip.AddrPort) {
	sort.Slice(eps, func(i, j int) bool {
		if eps[i].Addr().Is6() != eps[j].Addr().Is6() {
			return !eps[i].Addr().Is6()
		}
		return eps[i].Compare(eps[j]) < 0
	})
}

// Preserve both LAN and public families even on hosts with many virtual
// adapters, while ordering same-subnet and normal private LAN endpoints ahead
// of public endpoints so same-LAN peers do not probe hairpinned public IPs first.
func boundedProbeEndpoints(input []netip.AddrPort, localSubnets []netip.Prefix) []netip.AddrPort {
	seen := make(map[netip.AddrPort]bool, len(input))
	var sameSubnet, otherPriv, public []netip.AddrPort
	for _, ep := range input {
		if !ep.IsValid() || ep.Port() == 0 {
			continue
		}
		ep = netip.AddrPortFrom(ep.Addr().Unmap(), ep.Port())
		if seen[ep] {
			continue
		}
		seen[ep] = true
		switch {
		case !ep.Addr().IsPrivate():
			public = append(public, ep)
		case inAnyPrefix(ep.Addr(), localSubnets):
			sameSubnet = append(sameSubnet, ep)
		default:
			otherPriv = append(otherPriv, ep)
		}
	}
	sortEndpointsByFamily(sameSubnet)
	sortEndpointsByFamily(otherPriv)
	sortEndpointsByFamily(public)

	selected := make(map[netip.AddrPort]bool, min(len(seen), probeAdvertisedLimit))
	var selSame, selOther, selPub []netip.AddrPort
	total := 0
	add := func(ep netip.AddrPort, dst *[]netip.AddrPort) {
		if total >= probeAdvertisedLimit || selected[ep] {
			return
		}
		selected[ep] = true
		*dst = append(*dst, ep)
		total++
	}
	addFirstByFamily := func(src []netip.AddrPort, dst *[]netip.AddrPort) {
		var hasV4, hasV6 bool
		for _, ep := range src {
			if ep.Addr().Is6() {
				if !hasV6 {
					add(ep, dst)
					hasV6 = true
				}
			} else if !hasV4 {
				add(ep, dst)
				hasV4 = true
			}
		}
	}

	// 1. Reserve quota so virtual adapters can never hide same-subnet LAN or
	//    public IPv4/IPv6 endpoints.
	sameReserve := min(len(sameSubnet), max(0, probeAdvertisedLimit-4))
	for _, ep := range sameSubnet[:sameReserve] {
		add(ep, &selSame)
	}
	addFirstByFamily(public, &selPub)
	addFirstByFamily(otherPriv, &selOther)

	// 2. Fill remaining budget up to probeAdvertisedLimit.
	for _, ep := range sameSubnet {
		add(ep, &selSame)
	}
	for _, ep := range public {
		add(ep, &selPub)
	}
	for _, ep := range otherPriv {
		add(ep, &selOther)
	}

	// 3. Emit in probe priority order: same-subnet LAN first, then up to
	//    probePrivateBeforePublicLimit other private endpoints, then public,
	//    then any overflow private adapters.
	sortEndpointsByFamily(selSame)
	sortEndpointsByFamily(selOther)
	sortEndpointsByFamily(selPub)
	frontOther := min(len(selOther), probePrivateBeforePublicLimit)
	out := make([]netip.AddrPort, 0, total)
	out = append(out, selSame...)
	out = append(out, selOther[:frontOther]...)
	out = append(out, selPub...)
	out = append(out, selOther[frontOther:]...)
	return out
}

func mergeCallMeMaybeCandidates(existing, added []probeCandidate, localSubnets []netip.Prefix) []probeCandidate {
	var addSame, addOther, addPub []probeCandidate
	for _, c := range added {
		switch {
		case !c.ep.Addr().IsPrivate():
			addPub = append(addPub, c)
		case inAnyPrefix(c.ep.Addr(), localSubnets):
			addSame = append(addSame, c)
		default:
			addOther = append(addOther, c)
		}
	}
	var exSame, exOther, exPub []probeCandidate
	for _, c := range existing {
		switch {
		case !c.ep.Addr().IsPrivate():
			exPub = append(exPub, c)
		case inAnyPrefix(c.ep.Addr(), localSubnets):
			exSame = append(exSame, c)
		default:
			exOther = append(exOther, c)
		}
	}
	other := make([]probeCandidate, 0, len(addOther)+len(exOther))
	other = append(other, addOther...)
	other = append(other, exOther...)
	frontOther := min(len(other), probePrivateBeforePublicLimit)

	out := make([]probeCandidate, 0, len(existing)+len(added))
	out = append(out, addSame...)
	out = append(out, exSame...)
	out = append(out, other[:frontOther]...)
	out = append(out, addPub...)
	out = append(out, exPub...)
	out = append(out, other[frontOther:]...)
	return out
}

func (s *probeScheduler) peer(key meshproto.DiscoKey) *scheduledPeer {
	sp := s.peers[key]
	if sp == nil {
		sp = &scheduledPeer{key: key}
		s.peers[key] = sp
	}
	return sp
}

// setRoutes receives the same allowed-ips and exit selection as WireGuard,
// after the controller's route policy. Longest-prefix matching also covers
// subnet aliases and return traffic from an exit device.
func (s *probeScheduler) setRoutes(cfg WGConfig) {
	var locals []netip.Prefix
	if s.localSubnets != nil {
		locals = s.localSubnets()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r := &probeRoutes{exact: make(map[netip.Addr]*scheduledPeer), prefixes: make(map[netip.Prefix]*scheduledPeer), locals: locals}
	bits := map[int]bool{}
	for _, peer := range cfg.Peers {
		if peer.DiscoKey.IsZero() {
			continue
		}
		sp := s.peer(peer.DiscoKey)
		for _, prefix := range peer.AllowedIPs {
			if !prefix.IsValid() {
				continue
			}
			if isDefaultRoute(prefix) && !peer.PublicKey.Equal(cfg.ExitNode) {
				continue
			}
			prefix = prefix.Masked()
			if prefix.Bits() == prefix.Addr().BitLen() {
				r.exact[prefix.Addr()] = sp
			} else {
				r.prefixes[prefix] = sp
				bits[prefix.Bits()] = true
			}
		}
	}
	for b := range bits {
		r.bits = append(r.bits, b)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(r.bits)))
	s.routes.Store(r)

	// Prune any existing candidates or active direct paths that are now routed
	// through the WireGuard tunnel (e.g. after enabling accept-routes for a
	// peer's LAN subnet), preventing tunnel-in-tunnel routing loops.
	pruned := false
	for _, sp := range s.peers {
		kept := sp.candidates[:0]
		for _, c := range sp.candidates {
			if r.tunneled(c.ep.Addr()) {
				pruned = true
				continue
			}
			kept = append(kept, c)
		}
		sp.candidates = kept
	}
	s.p.mu.Lock()
	for key, pathState := range s.p.paths {
		if r.tunneled(pathState.ep.Addr()) {
			delete(s.p.paths, key)
			pruned = true
		}
	}
	for tx, pp := range s.p.pending {
		if r.tunneled(pp.ep.Addr()) {
			delete(s.p.pending, tx)
			pruned = true
		}
	}
	for key, m := range s.p.learned {
		for ep := range m {
			if r.tunneled(ep.Addr()) {
				delete(m, ep)
				pruned = true
			}
		}
		if len(m) == 0 {
			delete(s.p.learned, key)
		}
	}
	s.p.mu.Unlock()
	if pruned {
		s.signal()
	}
}

// tunneled reports whether addr is reached through a specific (non-default)
// WireGuard route: overlay /32, alias prefix, or accepted subnet route. An address
// on a network this machine is attached to is not, whatever peers advertise —
// otherwise publishing a LAN would stop two machines on it from using it.
func (r *probeRoutes) tunneled(addr netip.Addr) bool {
	if r == nil || !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	if !netip.MustParsePrefix(meshOverlayCIDR).Contains(addr) && inAnyPrefix(addr, r.locals) {
		return false
	}
	if r.exact[addr] != nil {
		return true
	}
	for _, bits := range r.bits {
		if bits <= 0 || bits > addr.BitLen() {
			continue
		}
		if r.prefixes[netip.PrefixFrom(addr, bits).Masked()] != nil {
			return true
		}
	}
	return false
}

// isTunnelRouted reports whether probing addr would route UDP packets back into
// the WireGuard tunnel (overlay or accepted subnet routes) instead of the underlay.
func (s *probeScheduler) isTunnelRouted(addr netip.Addr) bool {
	if s == nil {
		return false
	}
	return s.routes.Load().tunneled(addr)
}

func (s *probeScheduler) observe(addr netip.Addr) {
	r := s.routes.Load()
	if r == nil {
		return
	}
	sp := r.exact[addr]
	if sp == nil {
		for _, bits := range r.bits {
			if bits > addr.BitLen() {
				continue
			}
			if sp = r.prefixes[netip.PrefixFrom(addr, bits).Masked()]; sp != nil {
				break
			}
		}
	}
	if sp != nil {
		now := time.Now().UnixNano()
		// Coalesce hot traffic to one atomic store and wake per second per peer.
		old := sp.active.Load()
		if now-old >= int64(time.Second) && sp.active.CompareAndSwap(old, now) {
			if old == 0 || now-old > int64(probeIdle) {
				s.signal()
			}
		}
	}
}

func (s *probeScheduler) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sp := range s.peers {
		sp.replies = nil
		sp.remoteUntil = time.Time{}
		sp.remoteNext = time.Time{}
		sp.pingBoostNext = time.Time{}
		sp.syncSince = time.Time{}
		sp.syncNext = time.Time{}
		sp.syncAttempt = 0
		sp.syncRecvNext = time.Time{}
		for i := range sp.candidates {
			sp.candidates[i].next = time.Time{}
			sp.candidates[i].attempt = 0
			sp.candidates[i].queuedAt = time.Time{}
		}
	}
	s.replyPending = 0
	s.p.mu.Lock()
	clear(s.p.paths)
	clear(s.p.pending)
	clear(s.p.learned)
	clear(s.p.trials)
	s.p.mu.Unlock()
	s.signal()
}

// A known peer's authenticated ping may be its first handshake attempt while
// the relay is unavailable, or a breakthrough from an active peer whose NAT
// pinhole just opened. Idle peers get a bounded 5s reverse discovery window
// once per minute; active relayed peers immediately boost probing back to the
// observed source address (subject to pingBoostCooldown). Pings never extend
// genuine business activity.
func (s *probeScheduler) request(key meshproto.DiscoKey, from netip.AddrPort) {
	s.requestFromAt(key, from, time.Now())
}

func (s *probeScheduler) requestAt(key meshproto.DiscoKey, now time.Time) {
	s.requestFromAt(key, netip.AddrPort{}, now)
}

func (s *probeScheduler) requestFromAt(key meshproto.DiscoKey, from netip.AddrPort, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sp := s.peers[key]
	if sp == nil || s.paused.Load() {
		return
	}
	stamp := sp.active.Load()
	business := stamp != 0 && now.Sub(time.Unix(0, stamp)) <= probeIdle
	if business {
		if !from.IsValid() || now.Before(sp.pingBoostNext) {
			return
		}
		s.p.mu.Lock()
		pathState, valid := s.p.paths[key]
		valid = valid && now.Sub(pathState.confirmed) <= pathTTL
		s.p.mu.Unlock()
		if valid {
			return
		}
		sp.pingBoostNext = now.Add(pingBoostCooldown)
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		if s.isTunnelRouted(from.Addr()) {
			return
		}
		boosted := false
		for i := range sp.candidates {
			if sp.candidates[i].ep == from {
				sp.candidates[i].next = time.Time{}
				sp.candidates[i].attempt = 0
				sp.candidates[i].queuedAt = time.Time{}
				boosted = true
				break
			}
		}
		if !boosted && len(sp.candidates) < probeCandidateLimit {
			sp.candidates = append(sp.candidates, probeCandidate{ep: from, learned: true})
		}
		s.signal()
		return
	}
	if now.Before(sp.remoteNext) {
		return
	}
	sp.remoteUntil = now.Add(5 * time.Second)
	sp.remoteNext = now.Add(time.Minute)
	for i := range sp.candidates {
		sp.candidates[i].next = time.Time{}
		sp.candidates[i].attempt = 0
		sp.candidates[i].queuedAt = time.Time{}
	}
	s.signal()
}

// handleCallMeMaybe aligns this node's UDP hole-punching window with a peer's
// relay-borne CallMeMaybe trigger. Subject to per-peer cooldown to prevent
// bidirectional storms; never extends genuine business activity.
func (s *probeScheduler) handleCallMeMaybe(key meshproto.DiscoKey, eps []netip.AddrPort) {
	s.handleCallMeMaybeAt(key, eps, time.Now())
}

func (s *probeScheduler) handleCallMeMaybeAt(key meshproto.DiscoKey, eps []netip.AddrPort, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.paused.Load() {
		s.syncLimited.Add(1)
		return
	}
	sp := s.peers[key]
	if sp == nil || now.Before(sp.syncRecvNext) {
		s.syncLimited.Add(1)
		return
	}
	s.syncRecv.Add(1)
	sp.syncRecvNext = now.Add(callMeMaybeRecvCooldown)
	// Suppress an immediate redundant CallMeMaybe back to the same peer.
	if sp.syncNext.Before(sp.syncRecvNext) {
		sp.syncNext = sp.syncRecvNext
	}
	stamp := sp.active.Load()
	business := stamp != 0 && now.Sub(time.Unix(0, stamp)) <= probeIdle
	if !business {
		until := now.Add(5 * time.Second)
		if sp.remoteUntil.Before(until) {
			sp.remoteUntil = until
		}
	}
	if len(eps) > 0 {
		s.p.mu.Lock()
		m := s.p.learned[key]
		var prepended []probeCandidate
		for _, ep := range eps {
			if !ep.IsValid() || ep.Port() == 0 {
				continue
			}
			ep = netip.AddrPortFrom(ep.Addr().Unmap(), ep.Port())
			if s.isTunnelRouted(ep.Addr()) {
				continue
			}
			exists := false
			for _, c := range sp.candidates {
				if c.ep == ep {
					exists = true
					break
				}
			}
			for _, c := range prepended {
				if c.ep == ep {
					exists = true
					break
				}
			}
			if !exists && len(sp.candidates)+len(prepended) < probeCandidateLimit {
				if m == nil {
					m = make(map[netip.AddrPort]time.Time)
					s.p.learned[key] = m
				}
				if _, ok := m[ep]; ok || len(m) < probeCandidateLimit {
					m[ep] = now
					prepended = append(prepended, probeCandidate{ep: ep, learned: true})
				}
			}
		}
		s.p.mu.Unlock()
		if len(prepended) > 0 {
			sp.candidates = mergeCallMeMaybeCandidates(sp.candidates, prepended, s.subnets)
		}
	}
	for i := range sp.candidates {
		sp.candidates[i].next = time.Time{}
		sp.candidates[i].attempt = 0
		sp.candidates[i].queuedAt = time.Time{}
	}
	s.signal()
}

// hasValidDirectPathLocked reports whether ANY peer currently holds a fresh
// direct path. Rotating magicSock's local UDP port is only allowed when zero
// peers are direct, so a single unreachable peer never disrupts live direct
// streams to other peers. Caller holds s.mu.
func (s *probeScheduler) hasValidDirectPathLocked(now time.Time) bool {
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	for _, pathState := range s.p.paths {
		if now.Sub(pathState.confirmed) <= pathTTL {
			return true
		}
	}
	return false
}

// maybeSendSync sends bounded relay-borne CallMeMaybe triggers for active
// peers that are still on the relay, so both ends open NAT3 pinholes in the
// same round-trip instead of drifting asynchronously across 5-minute backoffs.
// Returns a non-nil callback to invoke after releasing s.mu when repeated sync
// attempts indicate the local UDP port/NAT mapping itself may be wedged.
// Caller holds s.mu.
func (s *probeScheduler) maybeSendSync(now time.Time) func() {
	if s.sendSync == nil {
		return nil
	}
	if s.syncRefill.IsZero() {
		s.syncRefill = now
	}
	elapsed := max(0, now.Sub(s.syncRefill).Seconds())
	s.syncTokens = min(s.syncBurst, s.syncTokens+elapsed*s.syncRate)
	s.syncRefill = now

	stuckPeer := false
	for n := 0; n < len(s.order); n++ {
		if s.syncCursor >= len(s.order) {
			s.syncCursor = 0
		}
		sp := s.peers[s.order[s.syncCursor]]
		s.syncCursor++

		stamp := sp.active.Load()
		business := stamp != 0 && now.Sub(time.Unix(0, stamp)) <= probeIdle
		s.p.mu.Lock()
		pathState, valid := s.p.paths[sp.key]
		valid = valid && now.Sub(pathState.confirmed) <= pathTTL
		s.p.mu.Unlock()

		if !business || valid {
			sp.syncSince = time.Time{}
			sp.syncNext = time.Time{}
			sp.syncAttempt = 0
			continue
		}
		if sp.syncAttempt >= rebindAfterSyncAttempts {
			stuckPeer = true
		}
		if sp.syncSince.IsZero() {
			sp.syncSince = now
			sp.syncNext = now.Add(callMeMaybeInitialDelay)
			sp.syncAttempt = 0
			continue
		}
		if now.Before(sp.syncNext) {
			continue
		}
		if s.syncTokens < 1 {
			s.syncLimited.Add(1)
			s.syncCursor--
			break
		}
		s.syncTokens--
		var eps []netip.AddrPort
		if s.ownEndpoints != nil {
			eps = s.ownEndpoints()
		}
		if err := s.sendSync(sp.key, eps); err == nil {
			s.syncSent.Add(1)
		}
		// Reset our own candidate backoff in lockstep with the peer receiving
		// CallMeMaybe so both sides send fresh probes in the same NAT window.
		for i := range sp.candidates {
			sp.candidates[i].next = time.Time{}
			sp.candidates[i].attempt = 0
			sp.candidates[i].queuedAt = time.Time{}
		}
		syncBackoff := []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute}
		delay := syncBackoff[min(sp.syncAttempt, len(syncBackoff)-1)]
		if s.syncMaxInterval > 0 && delay > s.syncMaxInterval {
			delay = s.syncMaxInterval
		}
		slot := int((uint32(sp.key[0])+uint32(sp.key[1])*7+uint32(sp.syncAttempt)*13)%21) - 10
		jitter := time.Duration(slot) * delay / 100
		sp.syncNext = now.Add(delay + jitter)
		sp.syncAttempt++
		if sp.syncAttempt >= rebindAfterSyncAttempts {
			stuckPeer = true
		}
	}
	if stuckPeer && s.onSocketStuck != nil && !s.hasValidDirectPathLocked(now) {
		if s.lastRebind.IsZero() || now.Sub(s.lastRebind) >= s.rebindCooldown {
			s.lastRebind = now
			s.rebinds.Add(1)
			return s.onSocketStuck
		}
	}
	return nil
}

// step is shared by the real clock loop and deterministic capacity tests.
// The round-robin cursor persists across ticks, so a failing or busy peer cannot
// monopolise a device's budget. No goroutine or queued job is created per peer.
func (s *probeScheduler) step(now time.Time) {
	s.runs.Add(1)
	s.mu.Lock()
	if s.paused.Load() {
		s.mu.Unlock()
		return
	}
	s.drainPongs(now)
	onStuck := s.maybeSendSync(now)
	if s.refill.IsZero() {
		s.refill = now
	}
	s.tokens = min(s.burst, s.tokens+max(0, now.Sub(s.refill).Seconds())*s.rate)
	elapsed := max(0, now.Sub(s.refill).Seconds())
	s.highTokens = min(s.burst*.8, s.highTokens+elapsed*s.rate*.8)
	s.lowTokens = min(s.burst*.2, s.lowTokens+elapsed*s.rate*.2)
	s.refill = now
	for priority := 0; priority < 2; priority++ {
		budget, cursor := &s.highTokens, &s.cursor
		if priority == 1 {
			budget, cursor = &s.lowTokens, &s.lowCursor
		}
		for n := 0; n < len(s.order); n++ {
			if *cursor >= len(s.order) {
				*cursor = 0
			}
			sp := s.peers[s.order[*cursor]]
			*cursor++
			stamp := sp.active.Load()
			business := stamp != 0 && now.Sub(time.Unix(0, stamp)) <= probeIdle
			if !business && !now.Before(sp.remoteUntil) {
				continue
			}
			active := time.Unix(0, stamp)
			if business && (sp.lastActive.IsZero() || active.Sub(sp.lastActive) > probeIdle) {
				for i := range sp.candidates {
					sp.candidates[i].next = time.Time{}
					sp.candidates[i].attempt = 0
					sp.candidates[i].queuedAt = time.Time{}
				}
			}
			if business {
				sp.lastActive = active
			}
			if !sp.lastSend.IsZero() && now.Sub(sp.lastSend) < time.Second/3 {
				continue
			}
			s.p.mu.Lock()
			pathState, valid := s.p.paths[sp.key]
			valid = valid && now.Sub(pathState.confirmed) <= pathTTL
			s.p.mu.Unlock()
			trial := s.p.trials[sp.key]
			path := pathState.ep
			onLAN := valid && s.classify(sp.key, path) != lanNone
			if valid {
				sp.primary = path
			} else if sp.primary.IsValid() {
				for i := range sp.candidates {
					if sp.candidates[i].ep == sp.primary {
						// Use zero time (not now) so the former primary is never ranked
						// behind idle-reset candidates whose next is time.Time{}.
						sp.candidates[i].next = time.Time{}
						sp.candidates[i].attempt = 0
						sp.candidates[i].queuedAt = now
					}
				}
				sp.primary = netip.AddrPort{}
			}
			// Authenticated learned addresses support symmetric NAT, but are bounded.
			learned := s.p.learnedFor(sp.key)
			kept := sp.candidates[:0]
			for _, c := range sp.candidates {
				keep := !c.learned
				for _, ep := range learned {
					if c.ep == ep {
						keep = true
						break
					}
				}
				if keep {
					kept = append(kept, c)
				}
			}
			sp.candidates = kept
			for _, ep := range learned {
				found := false
				for _, c := range sp.candidates {
					if c.ep == ep {
						found = true
						break
					}
				}
				if !found && len(sp.candidates) < probeCandidateLimit {
					sp.candidates = append(sp.candidates, probeCandidate{ep: ep, learned: true})
				}
			}
			chosen := -1
			for i := range sp.candidates {
				c := sp.candidates[i]
				if valid && c.ep == path && c.next.After(pathState.confirmed.Add(probeInterval)) {
					c.next = pathState.confirmed.Add(probeInterval)
					sp.candidates[i].next = c.next
				}
				trying := valid && trial.wants(c.ep, now)
				if trying {
					c.next, c.queuedAt = now, now
					sp.candidates[i].queuedAt = now
				}
				if now.Before(c.next) {
					continue
				}
				if c.queuedAt.IsZero() {
					c.queuedAt = c.next
					if c.queuedAt.IsZero() {
						c.queuedAt = now
					}
					sp.candidates[i].queuedAt = c.queuedAt
				}
				low := c.attempt >= 3 && !(valid && c.ep == path) && !trying
				if low != (priority == 1) {
					continue
				}
				if chosen < 0 || c.next.Before(sp.candidates[chosen].next) {
					chosen = i
				}
				if valid && c.ep == path || trying {
					chosen = i
					break
				}
			}
			if chosen < 0 {
				continue
			}
			if s.tokens < 1 || *budget < 1 {
				s.limited.Add(1)
				// Retry this peer first after refill. Advancing here can repeatedly
				// skip every other peer when each timer tick refills one token.
				*cursor--
				break
			}
			s.tokens--
			*budget--
			c := &sp.candidates[chosen]
			queuedAt := c.queuedAt
			if wait := now.Sub(queuedAt); wait > 0 {
				s.recordMaxWait(uint64(wait))
			}
			if c.attempt > 0 {
				s.retries.Add(1)
			}
			err := s.send(sp.key, c.ep)
			s.sent.Add(1)
			if priority == 0 {
				s.highSent.Add(1)
			} else {
				s.lowSent.Add(1)
			}
			if err != nil {
				s.failed.Add(1)
			}
			sp.lastSend = now
			c.queuedAt = time.Time{}
			if valid && c.ep == path {
				c.attempt = 0
				c.next = now.Add(probeInterval)
			} else {
				backoff := []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute}
				i := min(c.attempt, len(backoff)-1)
				delay := backoff[i]
				if valid && (path.Addr().IsPrivate() || !c.ep.Addr().IsPrivate() || c.attempt >= 3) {
					delay = time.Minute
				}
				if valid && !onLAN && s.onAttachedSubnet(sp.key, c.ep) {
					delay = min(backoff[i], lanRetryInterval)
				}
				// Deterministic per-peer, per-attempt jitter avoids aligned fleet-wide
				// retries while breaking fixed beat frequencies between NAT3 peers.
				slot := int((uint32(sp.key[0])+uint32(sp.key[1])*7+uint32(c.attempt)*13)%21) - 10
				jitter := time.Duration(slot) * delay / 100
				c.next = now.Add(delay + jitter)
				c.attempt++
			}
		}
	}
	// Reap once per scheduler turn, rather than once per emitted ping.
	s.p.reapPending(now)
	s.p.reapLearned(now)
	s.mu.Unlock()
	if onStuck != nil {
		onStuck()
	}
}

func (s *probeScheduler) recordMaxWait(n uint64) {
	for old := s.maxWaitNs.Load(); n > old; old = s.maxWaitNs.Load() {
		if s.maxWaitNs.CompareAndSwap(old, n) {
			return
		}
	}
}

func (s *probeScheduler) run(ctx context.Context) {
	t := time.NewTimer(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
			s.step(time.Now())
		case <-t.C:
			s.step(time.Now())
		}
		delay := s.nextDelay(time.Now())
		if !t.Stop() {
			select {
			case <-t.C:
			default:
			}
		}
		t.Reset(delay)
	}
}

// Sleep until useful work is due. An active phone must not poll at 50 Hz merely
// to send a maintenance probe every five seconds. Packet arrivals wake it.
func (s *probeScheduler) nextDelay(now time.Time) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.paused.Load() {
		return time.Minute
	}
	next := now.Add(time.Minute)
	ready := func(tokens, rate float64) time.Time {
		if tokens >= 1 {
			return now
		}
		return now.Add(time.Duration((1 - tokens) / rate * float64(time.Second)))
	}
	choose := func(at time.Time) {
		if at.Before(next) {
			next = at
		}
	}
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	for _, sp := range s.peers {
		if len(sp.replies) > 0 {
			at := ready(s.replyTokens, s.rate*2)
			if !sp.replyRefill.IsZero() {
				if peerAt := ready(sp.replyTokens, 6); peerAt.After(at) {
					at = peerAt
				}
			}
			choose(at)
		}
		stamp := sp.active.Load()
		business := stamp != 0 && now.Sub(time.Unix(0, stamp)) <= probeIdle
		if !business && !now.Before(sp.remoteUntil) {
			continue
		}
		path, valid := s.p.paths[sp.key]
		valid = valid && now.Sub(path.confirmed) <= pathTTL
		if business && !valid && s.sendSync != nil {
			at := sp.syncNext
			if at.IsZero() {
				at = now
			}
			if due := ready(s.syncTokens, s.syncRate); due.After(at) {
				at = due
			}
			choose(at)
		}
		for _, c := range sp.candidates {
			at := c.next
			trying := valid && s.p.trials[sp.key].wants(c.ep, now)
			if at.IsZero() || trying {
				at = now
			}
			low := c.attempt >= 3 && !(valid && c.ep == path.ep) && !trying
			budget, rate := s.highTokens, s.rate*.8
			if low {
				budget, rate = s.lowTokens, s.rate*.2
			}
			for _, due := range []time.Time{ready(s.tokens, s.rate), ready(budget, rate), sp.lastSend.Add(time.Second / 3)} {
				if due.After(at) {
					at = due
				}
			}
			choose(at)
		}
	}
	for _, pp := range s.p.pending {
		choose(pp.sent.Add(pendingTTL + time.Millisecond))
	}
	return max(time.Millisecond, next.Sub(now))
}
