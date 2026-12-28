package mesh

import (
	"context"
	"log/slog"
	"net/netip"
	"sync"
	"time"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// probeInterval is how often the prober re-pings known peers' endpoints — to
// discover new working paths and to keep a NAT binding (and the path's freshness)
// alive.
const probeInterval = 5 * time.Second

// pathTTL bounds how long a validated direct path is trusted without a fresh
// pong. The prober re-pings well within it, so a live path stays confirmed and a
// dead one expires (the transport slice falls back to relay when it does).
const pathTTL = 15 * time.Second

// pathSticky is how long an already-validated path is kept while it stays QUIET
// — after this much silence any sibling that answers takes over, whatever its
// round-trip. Without it the last pong of each round wins, so a peer reachable at
// two endpoints at once — two container networks between the same pair of hosts,
// a machine on two LANs, v4 and v6 — flips its path every probe round: the
// transport choice churns and the "direct path found" line (which only prints on
// a change) repeats forever.
//
// Deliberately BELOW pathTTL: a path that stops answering must be replaced by a
// working sibling endpoint while bestPath still trusts it, not after bestPath has
// already given up and dropped the peer to the relay. A write failure doesn't
// wait for it at all — the bind calls invalidatePath, and the next pong takes
// over immediately.
const pathSticky = 2 * probeInterval

// How much quicker a sibling endpoint has to answer before traffic moves onto it
// while the current path is still perfectly alive.
//
// Why this exists. "Direct" means "not through the relay" — it does NOT mean
// "over the LAN". Two machines on one LAN advertise both their private address
// and the public one their NAT maps them to, and BOTH answer: the public one
// works because the router hairpins the packet back in. They are not remotely
// equivalent. Measured on a home LAN: the private path does ~500 MB/s, the
// hairpinned one ~0.3 MB/s — the packet leaves for the ISP and comes back, over
// an uplink sized for upload, on a router that usually hairpins in software.
// First-pong-wins would lock onto whichever answered first and pathSticky would
// then keep it there forever.
//
// Round-trip is the discriminator rather than "is it an RFC1918 address": a
// private address is a poor proxy for a short path once docker bridges, VPN
// adapters, hypervisor NATs and multi-homed hosts are in play, and RTT also
// separates two PUBLIC paths of very different quality, which no address
// heuristic can.
//
// Both conditions must hold, so the two guards cover different failure modes:
// the ratio ignores a sibling that is merely a bit quicker, and the floor stops
// two sub-millisecond LAN endpoints from trading the path on scheduling jitter.
const pathFasterRatio = 2
const pathFasterFloor = 3 * time.Millisecond

// Asymmetric hysteresis between private (LAN) and public endpoints:
// idle router hairpin RTT can be 1-12ms (close to Wi-Fi LAN's 2-10ms), yet
// throughput under load differs by orders of magnitude. When currently on a
// public endpoint, prefer a reachable private endpoint as long as its RTT is
// comparable (within privatePreferSlack). Conversely, leaving a live private
// path for a public one requires the private path to have settled (at least 2
// confirmations, ignoring single Wi-Fi cold-wake spikes) and stay substantially
// slower (by at least privateToPublicFloor). The gap between the two thresholds
// makes oscillation impossible.
const privatePreferSlack = 5 * time.Millisecond
const privateToPublicFloor = 30 * time.Millisecond

// pendingTTL caps how long an unanswered ping stays pending before it's reaped.
const pendingTTL = 10 * time.Second

// learnedTTL bounds how long a DISCO-learned candidate endpoint keeps being
// probed without fresh traffic from it — long enough to ride out a few missed
// packets, short enough to forget a peer's stale per-session NAT port.
const learnedTTL = 30 * time.Second

// discoProber drives DISCO path discovery: it pings each peer's
// candidate endpoints and records which answer, exposing the best validated
// direct path per peer via bestPath. The bind consumes that (as a pathFinder) to
// decide, per packet, whether a peer's WireGuard traffic goes direct or via the
// relay — so a path only ever carries traffic after a pong proved it works, and
// stops carrying it as soon as it goes stale (pathTTL) or a write fails
// (invalidatePath).
type discoProber struct {
	ms        *magicSock
	logger    *slog.Logger
	scheduler *probeScheduler // set before the transport and run loop are started

	mu      sync.Mutex
	pending map[discoTxID]pendingProbe
	paths   map[meshproto.DiscoKey]peerPath
	// learned holds, per peer, the endpoints its OWN authenticated DISCO traffic
	// arrived from (plus when each was last seen). Probe pings these ALONGSIDE the
	// netmap endpoints so a symmetric-NAT peer — reachable only at the
	// per-destination port it used to reach us, which never appears in its netmap
	// (that carries its STUN port) — still gets a validated return path instead of
	// the relay. Reaped after learnedTTL without a refresh.
	learned map[meshproto.DiscoKey]map[netip.AddrPort]time.Time
	// onFound, when set, is called (outside mu) each time a peer gets a direct
	// path it did not have: the bind sends then what it held for want of one.
	onFound func()
	// trials holds the running burst per peer (see lanpath.go).
	trials map[meshproto.DiscoKey]lanTrial
	// viaTunnel, when set, asks the OS whether an address is routed into our own
	// tun. Set before the run loop starts.
	viaTunnel func(netip.Addr) bool
}

// setOnPathFound registers the callback told of each newly found direct path.
func (p *discoProber) setOnPathFound(f func()) {
	p.mu.Lock()
	p.onFound = f
	p.mu.Unlock()
}

type pendingProbe struct {
	peer meshproto.DiscoKey
	ep   netip.AddrPort
	sent time.Time
}

type peerPath struct {
	ep        netip.AddrPort
	confirmed time.Time
	// rtt is how long the pong that last confirmed this endpoint took to come
	// back (reported to the UI). srtt smooths out single-probe OS/Wi-Fi spikes
	// so one jittery pong never kicks a LAN path onto a hairpinned public IP.
	rtt     time.Duration
	srtt    time.Duration
	samples int
}

func (pp peerPath) effectiveRTT() time.Duration {
	if pp.srtt > 0 {
		return pp.srtt
	}
	return pp.rtt
}

func smoothRTT(prev, sample time.Duration) time.Duration {
	if prev <= 0 {
		return sample
	}
	return (prev*3 + sample) / 4
}

// quicker reports whether a sibling endpoint answered fast enough to justify
// moving traffic off the path already carrying it. See pathFasterRatio.
func quicker(candidate, incumbent time.Duration) bool {
	return candidate*pathFasterRatio < incumbent && incumbent-candidate >= pathFasterFloor
}

// shouldSwitchPath decides whether a working sibling endpoint should replace a
// still-live incumbent path, returning the log reason key when switching.
//
// The preference is for paths known to be local (lanClass), not for private
// addresses: a private address without that evidence may be the far site reached
// through someone's tunnel, so it wins only by being clearly quicker, and gives
// way to a public path that is no slower.
func shouldSwitchPath(candidate netip.AddrPort, candRTT time.Duration, prev peerPath, candClass, incClass lanClass) (bool, string) {
	incRTT := prev.effectiveRTT()
	candLAN := candClass != lanNone
	incLAN := incClass != lanNone
	switch {
	case candLAN && !incLAN:
		if quicker(candRTT, incRTT) {
			return true, "was_rtt"
		}
		if candRTT <= incRTT+privatePreferSlack {
			return true, "prefer_lan_over_rtt"
		}
		return false, ""
	case !candLAN && incLAN:
		if prev.samples < 2 {
			return false, ""
		}
		if candRTT*pathFasterRatio < incRTT && incRTT-candRTT >= privateToPublicFloor {
			return true, "was_rtt"
		}
		return false, ""
	case !candLAN && !candidate.Addr().IsPrivate() && prev.ep.Addr().IsPrivate():
		if candRTT <= incRTT {
			return true, "prefer_public_over_remote_private"
		}
		return false, ""
	default:
		if quicker(candRTT, incRTT) {
			return true, "was_rtt"
		}
		return false, ""
	}
}

func newDiscoProber(ms *magicSock, logger *slog.Logger) *discoProber {
	p := &discoProber{
		ms:      ms,
		logger:  logger,
		pending: make(map[discoTxID]pendingProbe),
		paths:   make(map[meshproto.DiscoKey]peerPath),
		learned: make(map[meshproto.DiscoKey]map[netip.AddrPort]time.Time),
	}
	ms.setPongHandler(p.onPong)
	return p
}

// onPong records a validated direct path: the endpoint we pinged (bound to this
// pong by tx id) reaches the peer. A pong for an unknown tx, or from a different
// peer than we pinged, is ignored (it can't validate a path we didn't probe).
func (p *discoProber) onPong(peer meshproto.DiscoKey, tx discoTxID, _ netip.AddrPort) {
	var found func()
	defer func() { // after the unlock below: the callback sends, which asks bestPath
		if found != nil {
			found()
		}
	}()
	p.mu.Lock()
	defer p.mu.Unlock()
	pp, ok := p.pending[tx]
	if !ok || pp.peer != peer {
		return
	}
	delete(p.pending, tx)
	if p.scheduler != nil && p.scheduler.isTunnelRouted(pp.ep.Addr()) {
		return
	}
	if p.scheduler != nil {
		p.scheduler.confirmed.Add(1)
		p.scheduler.signal()
	}
	now := time.Now()
	rtt := now.Sub(pp.sent)
	prev, had := p.paths[peer]
	switch {
	case !had:
		p.paths[peer] = peerPath{ep: pp.ep, confirmed: now, rtt: rtt, srtt: rtt, samples: 1}
		found = p.onFound
		if p.logger != nil {
			p.logger.Info("mesh direct path found", "peer_disco", peer.String(),
				"endpoint", pp.ep.String(), "rtt", rtt.Round(time.Microsecond).String())
		}
	case prev.ep == pp.ep:
		// The path we're on answered again: refresh it (and its smoothed cost), say nothing.
		p.paths[peer] = peerPath{
			ep:        pp.ep,
			confirmed: now,
			rtt:       rtt,
			srtt:      smoothRTT(prev.effectiveRTT(), rtt),
			samples:   prev.samples + 1,
		}
	case now.Sub(prev.confirmed) > pathSticky:
		// The path we're on has gone quiet for longer than a couple of probe
		// rounds while this sibling answers — move before bestPath expires the
		// peer to the relay. Liveness beats speed here: any working path is
		// better than dropping to the relay.
		p.adopt(peer, pp.ep, rtt, prev, now, "quiet_for", now.Sub(prev.confirmed).Round(time.Second).String())
	default:
		candClass, incClass := p.classify(peer, pp.ep), p.classify(peer, prev.ep)
		judged, settled := rtt, false
		if candClass != lanNone && incClass == lanNone {
			judged, settled = p.tryLAN(peer, pp.ep, rtt, now)
		}
		ok, whyKey := shouldSwitchPath(pp.ep, judged, prev, candClass, incClass)
		if !ok && settled && candClass == lanSure && judged <= prev.effectiveRTT()+lanSettledSlack {
			ok, whyKey = true, "lan_settled_over_rtt"
		}
		if ok {
			// Either this sibling is dramatically faster, or it is a reachable
			// private (LAN) path replacing a hairpinned public one. Move.
			p.adopt(peer, pp.ep, judged, prev, now, whyKey, prev.effectiveRTT().Round(time.Microsecond).String())
		}
	}
}

// adopt moves the peer onto ep and logs why. Callers hold p.mu.
func (p *discoProber) adopt(peer meshproto.DiscoKey, ep netip.AddrPort, rtt time.Duration,
	prev peerPath, now time.Time, whyKey, whyVal string) {
	delete(p.trials, peer)
	p.paths[peer] = peerPath{ep: ep, confirmed: now, rtt: rtt, srtt: rtt, samples: 1}
	if p.logger != nil {
		p.logger.Info("mesh direct path changed", "peer_disco", peer.String(),
			"endpoint", ep.String(), "rtt", rtt.Round(time.Microsecond).String(),
			"was", prev.ep.String(), whyKey, whyVal)
	}
}

// Probe pings every candidate endpoint of every peer that carries a disco key,
// registering each ping so its pong validates that endpoint. Called on each
// netmap and on the periodic tick.
func (p *discoProber) Probe(peers []Peer) {
	if p.scheduler != nil {
		p.scheduler.update(peers)
		return
	}
	now := time.Now()
	p.reapPending(now)
	p.reapLearned(now)
	for _, peer := range peers {
		if peer.DiscoKey.IsZero() {
			continue
		}
		learned := p.learnedFor(peer.DiscoKey)
		if p.logger != nil {
			p.logger.Debug("mesh probe peer", "netmap_eps", len(peer.Endpoints), "learned_eps", len(learned))
		}
		sent := make(map[netip.AddrPort]struct{})
		probe := func(ep netip.AddrPort) {
			if !ep.IsValid() {
				return
			}
			if _, dup := sent[ep]; dup {
				return
			}
			sent[ep] = struct{}{}
			_ = p.sendProbe(peer.DiscoKey, ep)
		}
		for _, ep := range peer.Endpoints {
			probe(ep)
		}
		// Also probe endpoints learned from the peer's OWN DISCO packets. A
		// symmetric-NAT peer is reachable only at the per-destination port it used
		// to reach us — that port never appears in its netmap (which carries its
		// STUN port), so without this the cone side never validates a return path
		// and stays on the relay. See learnCandidate.
		for _, ep := range learned {
			probe(ep)
		}
	}
}

// Register BEFORE sending: a loopback or LAN pong can arrive before WriteTo
// returns. Recording it afterwards silently loses that valid response.
func (p *discoProber) sendProbe(peer meshproto.DiscoKey, ep netip.AddrPort) error {
	if p.scheduler != nil && p.scheduler.isTunnelRouted(ep.Addr()) {
		return nil
	}
	// The table above knows what we asked for; the OS knows what is in force (a
	// route not withdrawn yet, another program's). Only private addresses can be
	// inside an accepted subnet.
	if p.viaTunnel != nil && ep.Addr().Unmap().IsPrivate() && p.viaTunnel(ep.Addr()) {
		p.mu.Lock()
		if p.paths[peer].ep == ep {
			delete(p.paths, peer)
		}
		p.mu.Unlock()
		return nil
	}
	tx, err := newDiscoTxID()
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.pending[tx] = pendingProbe{peer: peer, ep: ep, sent: time.Now()}
	p.mu.Unlock()
	if err = p.ms.sendDisco(ep, peer, discoMessage{Type: discoPing, Tx: tx}); err != nil {
		p.mu.Lock()
		delete(p.pending, tx)
		p.mu.Unlock()
	}
	return err
}

// bestPath returns the peer's validated direct endpoint if one was confirmed
// within pathTTL. The transport slice prefers it over the relay.
func (p *discoProber) bestPath(peer meshproto.DiscoKey) (netip.AddrPort, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pp, ok := p.paths[peer]
	if !ok || time.Since(pp.confirmed) > pathTTL {
		return netip.AddrPort{}, false
	}
	return pp.ep, true
}

// pathRTT reports the round-trip of the peer's current direct path — the same
// number bestPath's choice is made on. Reported state only: the console shows it
// so that "direct, and a public address" (a LAN pair whose traffic is hairpinning
// through the ISP) can be told apart from "direct, over the LAN" at a glance,
// which was exactly what nobody could see when that shipped.
func (p *discoProber) pathRTT(peer meshproto.DiscoKey) (time.Duration, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pp, ok := p.paths[peer]
	if !ok || time.Since(pp.confirmed) > pathTTL {
		return 0, false
	}
	return pp.rtt, true
}

// invalidatePath retires a peer's validated path — called by the bind when a
// direct write to it fails, so traffic returns to the relay at once instead of
// waiting out pathTTL. The next probe round re-validates the path if it recovers.
func (p *discoProber) invalidatePath(peer meshproto.DiscoKey) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.paths, peer)
}

func (p *discoProber) reapPending(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for tx, pp := range p.pending {
		if now.Sub(pp.sent) > pendingTTL {
			if p.scheduler != nil {
				p.scheduler.timeouts.Add(1)
			}
			delete(p.pending, tx)
		}
	}
}

// learnCandidate records an endpoint a peer's authenticated DISCO traffic arrived
// FROM, so the next Probe round pings it even though the peer never advertised it.
// This is the missing half of symmetric↔cone hole punching: the cone side learns
// the symmetric peer's real per-destination port here (its netmap endpoint is the
// STUN port, which its symmetric NAT won't accept our packets on) and can then
// validate — and use — a direct return path instead of the relay. Only ever called
// for authenticated DISCO from a known peer (see meshBind.noteDiscoSource), so it
// can't be steered by a forged source.
func (p *discoProber) learnCandidate(peer meshproto.DiscoKey, ep netip.AddrPort) {
	if peer.IsZero() || !ep.IsValid() {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	m := p.learned[peer]
	if m == nil {
		m = make(map[netip.AddrPort]time.Time)
		p.learned[peer] = m
	}
	if _, exists := m[ep]; !exists && len(m) >= probeCandidateLimit {
		return
	}
	_, existed := m[ep]
	m[ep] = time.Now()
	if !existed && p.scheduler != nil {
		p.scheduler.signal()
	}
	if !existed && p.logger != nil {
		p.logger.Debug("mesh learned disco source", "ep", ep.String())
	}
}

// learnedFor snapshots the endpoints currently learned for a peer (see Probe).
func (p *discoProber) learnedFor(peer meshproto.DiscoKey) []netip.AddrPort {
	p.mu.Lock()
	defer p.mu.Unlock()
	m := p.learned[peer]
	if len(m) == 0 {
		return nil
	}
	out := make([]netip.AddrPort, 0, len(m))
	for ep := range m {
		out = append(out, ep)
	}
	return out
}

// reapLearned forgets learned endpoints not refreshed within learnedTTL, so a
// peer's stale per-session NAT port isn't probed forever.
func (p *discoProber) reapLearned(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for peer, m := range p.learned {
		for ep, seen := range m {
			if now.Sub(seen) > learnedTTL {
				delete(m, ep)
			}
		}
		if len(m) == 0 {
			delete(p.learned, peer)
		}
	}
}

// run re-probes the current peer set every `every` until ctx ends. peersFn
// supplies the latest peers (from the newest netmap). every <= 0 = no periodic
// probing: peers are then probed only when a netmap or a repair asks (Probe).
func (p *discoProber) run(ctx context.Context, every time.Duration, peersFn func() []Peer) {
	if every <= 0 {
		return
	}
	if p.scheduler != nil {
		p.scheduler.run(ctx)
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.Probe(peersFn())
		}
	}
}
