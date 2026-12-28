package mesh

import (
	"net/netip"
	"testing"
	"time"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

var (
	lanHome   = netip.MustParsePrefix("192.168.1.0/24")
	lanOffice = netip.MustParsePrefix("192.168.10.0/24")
	homePub   = netip.MustParseAddrPort("203.0.113.7:40001") // this machine's own
	peerLAN   = netip.MustParseAddrPort("192.168.1.12:52785")
	peerPub   = netip.MustParseAddrPort("203.0.113.7:49989") // same NAT
	officeLAN = netip.MustParseAddrPort("192.168.10.5:41641")
	officePub = netip.MustParseAddrPort("198.51.100.9:41641")
)

// lanFixture is a machine at home (192.168.1.0/24 behind homePub) with one peer.
func lanFixture(eps ...netip.AddrPort) (*probeScheduler, *discoProber, meshproto.DiscoKey) {
	key := meshproto.DiscoKey{9}
	p := &discoProber{pending: map[discoTxID]pendingProbe{}, paths: map[meshproto.DiscoKey]peerPath{},
		learned: map[meshproto.DiscoKey]map[netip.AddrPort]time.Time{}}
	s := newProbeScheduler(p, 50)
	p.scheduler = s
	s.localSubnets = func() []netip.Prefix { return []netip.Prefix{lanHome} }
	s.ownEndpoints = func() []netip.AddrPort { return []netip.AddrPort{homePub} }
	s.update([]Peer{{DiscoKey: key, Endpoints: eps}})
	return s, p, key
}

func answer(p *discoProber, key meshproto.DiscoKey, ep netip.AddrPort, tx byte, rtt time.Duration) {
	p.onPong(key, seedProbeRTT(p, key, ep, tx, rtt), ep)
}

func wantPath(t *testing.T, p *discoProber, key meshproto.DiscoKey, want netip.AddrPort) {
	t.Helper()
	if got, _ := p.bestPath(key); got != want {
		t.Fatalf("path = %s, want %s", got, want)
	}
}

func acceptRoute(s *probeScheduler, key meshproto.DiscoKey, routes ...netip.Prefix) {
	s.setRoutes(WGConfig{Peers: []WGPeer{{PublicKey: meshproto.NodeKey{1}, DiscoKey: key,
		AllowedIPs: append([]netip.Prefix{netip.MustParsePrefix("100.64.0.2/32")}, routes...)}}})
}

// The field case of 2026-12-26: a phone on the same Wi-Fi, traffic on the
// hairpin, its LAN address lost once, then answering slowly out of power save.
func TestLANTakesOverAfterColdAnswers(t *testing.T) {
	s, p, key := lanFixture(peerLAN, peerPub)
	answer(p, key, peerPub, 1, 12*time.Millisecond)
	now := time.Now()
	sp := s.peers[key]
	sp.active.Store(now.UnixNano())
	for i := range sp.candidates { // the quick retries are used up
		sp.candidates[i].attempt = 5
		sp.candidates[i].next = now.Add(time.Hour)
	}
	answer(p, key, peerLAN, 2, 180*time.Millisecond)
	wantPath(t, p, key, peerPub) // one cold answer decides nothing

	// It does get tried again at once, not in a minute.
	var sent []netip.AddrPort
	s.send = func(_ meshproto.DiscoKey, ep netip.AddrPort) error { sent = append(sent, ep); return nil }
	now = time.Now()
	if d := s.nextDelay(now); d > time.Second/3 {
		t.Fatalf("scheduler sleeps %s during the burst", d)
	}
	s.step(now)
	if len(sent) != 1 || sent[0] != peerLAN {
		t.Fatalf("probed %v after a slow LAN answer, want %s", sent, peerLAN)
	}
	answer(p, key, peerLAN, 3, 3*time.Millisecond)
	wantPath(t, p, key, peerLAN)
}

func TestLANRetriedWithinSecondsOnPublicPath(t *testing.T) {
	s, p, key := lanFixture(peerLAN, peerPub)
	now := time.Unix(1_700_000_000, 0)
	var last time.Time
	var worst time.Duration
	s.send = func(k meshproto.DiscoKey, ep netip.AddrPort) error {
		if ep == peerLAN {
			if !last.IsZero() {
				worst = max(worst, now.Sub(last))
			}
			last = now
		}
		return nil // the LAN address never answers
	}
	for end := now.Add(5 * time.Minute); now.Before(end); now = now.Add(100 * time.Millisecond) {
		p.paths[key] = peerPath{ep: peerPub, confirmed: now, rtt: time.Millisecond, samples: 9}
		s.peers[key].active.Store(now.UnixNano())
		s.step(now)
	}
	if last.IsZero() || worst > 20*time.Second {
		t.Fatalf("longest gap between LAN tries = %s, want <= 20s", worst)
	}
}

// A LAN that stays somewhat slower than the hairpin still wins once a whole
// burst has answered; one that is far slower does not.
func TestLANSettledBurst(t *testing.T) {
	for _, tc := range []struct {
		rtt  time.Duration
		want netip.AddrPort
	}{{25 * time.Millisecond, peerLAN}, {90 * time.Millisecond, peerPub}} {
		_, p, key := lanFixture(peerLAN, peerPub)
		answer(p, key, peerPub, 1, 10*time.Millisecond)
		for i := byte(2); i < 2+lanTrialAnswers-1; i++ {
			answer(p, key, peerLAN, i, tc.rtt)
		}
		wantPath(t, p, key, peerPub)
		answer(p, key, peerLAN, 20, tc.rtt)
		wantPath(t, p, key, tc.want)
		answer(p, key, peerPub, 21, 10*time.Millisecond) // and it does not swing back
		wantPath(t, p, key, tc.want)
	}
}

// Home and office, accept-routes on: the office address is routed into the tun
// and would answer through the office's subnet router.
func TestAcceptedRemoteSubnetIsNeverADirectPath(t *testing.T) {
	s, p, key := lanFixture(officeLAN, officePub)
	acceptRoute(s, key, lanOffice)
	answer(p, key, officeLAN, 1, time.Millisecond)
	if ep, ok := p.bestPath(key); ok {
		t.Fatalf("took %s, which goes through the tunnel", ep)
	}
	answer(p, key, officePub, 2, 20*time.Millisecond)
	answer(p, key, officeLAN, 3, time.Millisecond)
	wantPath(t, p, key, officePub)
}

// The same pair without a route of our own, reached through a gateway's tunnel:
// it answers, so only the lack of evidence tells it from a LAN.
func TestRemotePrivateAddressGetsNoLANPreference(t *testing.T) {
	_, p, key := lanFixture(officeLAN, officePub)
	answer(p, key, officePub, 1, 20*time.Millisecond)
	for i := byte(2); i < 12; i++ {
		answer(p, key, officeLAN, i, 21*time.Millisecond)
	}
	wantPath(t, p, key, officePub)

	_, p, key = lanFixture(officeLAN, officePub)
	answer(p, key, officeLAN, 1, 21*time.Millisecond) // first to answer
	answer(p, key, officePub, 2, 20*time.Millisecond)
	wantPath(t, p, key, officePub)
}

// A subnet router's SNAT makes a remote peer appear to come from a local address.
func TestSourceAddressAloneIsNotLAN(t *testing.T) {
	s, _, key := lanFixture(officeLAN, officePub)
	snat := netip.MustParseAddrPort("192.168.1.1:33333")
	if got := s.classify(key, snat); got != lanNone {
		t.Fatalf("class of an unreported local address = %d, want none", got)
	}
}

// Publishing the LAN that both machines sit on installs no route here (local
// wins), so it must not disqualify the LAN path either.
func TestPublishedOwnLANKeepsLANPath(t *testing.T) {
	for _, route := range []string{"192.168.1.0/24", "192.168.1.12/32", "192.168.0.0/16"} {
		s, p, key := lanFixture(peerLAN, peerPub)
		answer(p, key, peerLAN, 1, time.Millisecond)
		acceptRoute(s, key, netip.MustParsePrefix(route))
		s.update([]Peer{{DiscoKey: key, Endpoints: []netip.AddrPort{peerLAN, peerPub}}})
		wantPath(t, p, key, peerLAN)
		if s.isTunnelRouted(peerLAN.Addr()) {
			t.Fatalf("%s: LAN address treated as tunnel-routed", route)
		}
		if !s.isTunnelRouted(netip.MustParseAddr("100.64.0.2")) {
			t.Fatalf("%s: overlay address must stay tunnel-routed", route)
		}
	}
}

// The OS has the last word: a route it still holds stops the probe and drops the path.
func TestProbeStopsWhenOSRoutesIntoTunnel(t *testing.T) {
	_, p, key := lanFixture(peerLAN, peerPub)
	answer(p, key, peerLAN, 1, time.Millisecond)
	p.viaTunnel = func(a netip.Addr) bool { return a == peerLAN.Addr() }
	if err := p.sendProbe(key, peerLAN); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.bestPath(key); ok || len(p.pending) != 0 {
		t.Fatal("kept a path, or a probe, that the OS sends into the tunnel")
	}
}

func TestOSRoutesInto(t *testing.T) {
	lo := netip.MustParseAddr("127.0.0.1")
	if !osRoutesInto(lo, lo) {
		t.Fatal("loopback is reached from loopback")
	}
	if osRoutesInto(netip.MustParseAddr("100.64.0.1"), lo) {
		t.Fatal("loopback is not reached from the overlay address")
	}
}
