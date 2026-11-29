package mesh

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
	"github.com/calabinet/calabi/pkg/relay"
	"golang.zx2c4.com/wireguard/tun/tuntest"
)

func TestMeshBindRelayCallMeMaybeAuthAndIsolation(t *testing.T) {
	aDisco, _ := GenerateDiscoKey()
	bDisco, _ := GenerateDiscoKey()
	cDisco, _ := GenerateDiscoKey()
	aNode := meshproto.NodeKey{1}
	bNode := meshproto.NodeKey{2}

	ms, err := newMagicSock(aDisco, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ms.Close()

	p := newDiscoProber(ms, nil)
	s := newProbeScheduler(p, 50)
	p.scheduler = s
	p.Probe([]Peer{{DiscoKey: bDisco.Public(), Endpoints: []netip.AddrPort{netip.MustParseAddrPort("203.0.113.2:41641")}}})

	b := newMeshBind(aNode, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	fr := &fakeRelay{}
	b.attach(fr)
	b.attachDirect(ms, p)
	defer b.detachDirect()
	b.setPeers(WGConfig{
		RelayByRegion: map[string]string{"sgp": "relay.sgp:3478"},
		Peers: []WGPeer{{
			PublicKey: bNode,
			DiscoKey:  bDisco.Public(),
			DERPHome:  "sgp",
		}},
	})

	// 1. Outbound CallMeMaybe seals and routes via peer's home relay without
	// inflating WireGuard txRelay counters.
	wantEP := netip.MustParseAddrPort("198.51.100.10:51820")
	if err := b.sendCallMeMaybe(bDisco.Public(), []netip.AddrPort{wantEP}); err != nil {
		t.Fatalf("sendCallMeMaybe: %v", err)
	}
	if fr.count() != 1 || fr.lastVia() != "relay.sgp:3478" {
		t.Fatalf("relay sent=%d via=%q, want 1 via relay.sgp:3478", fr.count(), fr.lastVia())
	}
	if b.txRelay.Load() != 0 {
		t.Fatalf("txRelay = %d, want 0 for CallMeMaybe control frame", b.txRelay.Load())
	}
	sender, msg, ok := openDisco(bDisco, fr.sent[0].pkt)
	if !ok || sender != aDisco.Public() || msg.Type != discoCallMeMaybe || len(msg.Endpoints) != 1 || msg.Endpoints[0] != wantEP {
		t.Fatalf("sealed CallMeMaybe mismatch: ok=%v sender=%v msg=%+v", ok, sender, msg)
	}

	// 2. Spoofed CallMeMaybe (sealed by C's disco key, delivered under B's NodeKey)
	// must be dropped and never reach WireGuard or scheduler.
	spoofed, err := sealDisco(cDisco, aDisco.Public(), discoMessage{
		Type:      discoCallMeMaybe,
		Endpoints: []netip.AddrPort{netip.MustParseAddrPort("198.51.100.99:9999")},
	})
	if err != nil {
		t.Fatal(err)
	}
	b.deliver(bNode, spoofed)
	if b.rxRelay.Load() != 0 || len(b.recv) != 0 || s.syncRecv.Load() != 0 {
		t.Fatalf("spoofed CallMeMaybe leaked: rxRelay=%d recv=%d syncRecv=%d", b.rxRelay.Load(), len(b.recv), s.syncRecv.Load())
	}

	// 3. Authentic CallMeMaybe from B updates scheduler without polluting rxRelay
	// or WireGuard's receive queue.
	learnedEP := netip.MustParseAddrPort("203.0.113.2:55555")
	validPkt, err := sealDisco(bDisco, aDisco.Public(), discoMessage{
		Type:      discoCallMeMaybe,
		Endpoints: []netip.AddrPort{learnedEP},
	})
	if err != nil {
		t.Fatal(err)
	}
	b.deliver(bNode, validPkt)
	if b.rxRelay.Load() != 0 || len(b.recv) != 0 {
		t.Fatalf("CallMeMaybe leaked into WG: rxRelay=%d recv=%d", b.rxRelay.Load(), len(b.recv))
	}
	if s.syncRecv.Load() != 1 {
		t.Fatalf("syncRecv = %d, want 1", s.syncRecv.Load())
	}
	s.mu.Lock()
	sp := s.peers[bDisco.Public()]
	foundLearned := len(sp.candidates) > 0 && sp.candidates[0].ep == learnedEP
	s.mu.Unlock()
	if !foundLearned {
		t.Fatalf("CallMeMaybe endpoint %v was not prioritized at front of candidates", learnedEP)
	}

	// 4. Direct disabled (exit node): outbound refuses and inbound drops.
	b.setDirectEnabled(false)
	if err := b.sendCallMeMaybe(bDisco.Public(), nil); err == nil {
		t.Fatal("sendCallMeMaybe succeeded while directOff=true")
	}
	b.deliver(bNode, validPkt)
	if s.syncRecv.Load() != 1 {
		t.Fatalf("CallMeMaybe accepted while directOff=true: syncRecv=%d", s.syncRecv.Load())
	}
}

func TestProbeSchedulerCallMeMaybeBackoffAndCooldown(t *testing.T) {
	for _, tc := range []struct {
		name   string
		rate   int
		maxCap time.Duration
	}{
		{"desktop", 50, time.Minute},
		{"mobile", 20, 2 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &discoProber{
				pending: make(map[discoTxID]pendingProbe),
				paths:   make(map[meshproto.DiscoKey]peerPath),
				learned: make(map[meshproto.DiscoKey]map[netip.AddrPort]time.Time),
			}
			s := newProbeScheduler(p, tc.rate)
			peer := Peer{
				DiscoKey:  meshproto.DiscoKey{7, 13},
				Endpoints: []netip.AddrPort{netip.MustParseAddrPort("203.0.113.20:41641")},
			}
			s.update([]Peer{peer})
			s.send = func(meshproto.DiscoKey, netip.AddrPort) error { return nil }
			var syncTimes []time.Time
			s.setSyncSender(func(meshproto.DiscoKey, []netip.AddrPort) error {
				syncTimes = append(syncTimes, time.Time{}) // timestamp filled below
				return nil
			})

			now := time.Unix(1_700_000_000, 0)
			// Idle peer must never send CallMeMaybe.
			for i := 0; i < 120; i++ {
				s.step(now)
				now = now.Add(time.Second)
			}
			if s.syncSent.Load() != 0 {
				t.Fatalf("idle peer sent %d CallMeMaybe frames", s.syncSent.Load())
			}

			// Active relayed peer triggers first CallMeMaybe after 1s, then backs off
			// up to maxCap (60s desktop, 120s mobile) — never 5m.
			sp := s.peers[peer.DiscoKey]
			start := now
			syncTimes = nil
			s.setSyncSender(func(meshproto.DiscoKey, []netip.AddrPort) error {
				syncTimes = append(syncTimes, now)
				return nil
			})
			for i := 0; i < 400; i++ {
				sp.active.Store(now.UnixNano())
				s.step(now)
				now = now.Add(time.Second)
			}
			if len(syncTimes) < 5 {
				t.Fatalf("expected >=5 CallMeMaybe triggers over 400s, got %d (%v)", len(syncTimes), syncTimes)
			}
			if firstDelay := syncTimes[0].Sub(start); firstDelay != callMeMaybeInitialDelay {
				t.Fatalf("first CallMeMaybe delay = %v, want %v", firstDelay, callMeMaybeInitialDelay)
			}
			// Every subsequent interval must be bounded by maxCap + 10% jitter + 1s step.
			upper := tc.maxCap + tc.maxCap/10 + time.Second
			for i := 1; i < len(syncTimes); i++ {
				gap := syncTimes[i].Sub(syncTimes[i-1])
				if gap > upper {
					t.Fatalf("CallMeMaybe gap[%d]=%v exceeded cap %v", i, gap, upper)
				}
			}

			// Once a direct path is validated, CallMeMaybe stops and resets so a
			// subsequent fallback to relay triggers quickly again.
			before := len(syncTimes)
			p.mu.Lock()
			p.paths[peer.DiscoKey] = peerPath{ep: peer.Endpoints[0], confirmed: now}
			p.mu.Unlock()
			for i := 0; i < 10; i++ {
				p.mu.Lock()
				p.paths[peer.DiscoKey] = peerPath{ep: peer.Endpoints[0], confirmed: now}
				p.mu.Unlock()
				sp.active.Store(now.UnixNano())
				s.step(now)
				now = now.Add(time.Second)
			}
			if len(syncTimes) != before {
				t.Fatalf("validated direct path still sent CallMeMaybe (%d -> %d)", before, len(syncTimes))
			}

			// Expire direct path: CallMeMaybe should restart fresh at 1s.
			p.invalidatePath(peer.DiscoKey)
			fallbackAt := now
			for i := 0; i < 3; i++ {
				sp.active.Store(now.UnixNano())
				s.step(now)
				now = now.Add(time.Second)
			}
			if len(syncTimes) != before+1 {
				t.Fatalf("expected fast CallMeMaybe after fallback, got %d new sends", len(syncTimes)-before)
			}
			if got := syncTimes[len(syncTimes)-1].Sub(fallbackAt); got != callMeMaybeInitialDelay {
				t.Fatalf("post-fallback CallMeMaybe delay = %v, want %v", got, callMeMaybeInitialDelay)
			}
		})
	}
}

func TestProbeSchedulerCallMeMaybeRecvCooldownAndNoBusinessExtend(t *testing.T) {
	s, peers := schedulerFixture(1)
	s.send = func(meshproto.DiscoKey, netip.AddrPort) error { return nil }
	var sentSync int
	s.setSyncSender(func(meshproto.DiscoKey, []netip.AddrPort) error {
		sentSync++
		return nil
	})
	now := time.Unix(1_700_000_000, 0)
	key := peers[0].DiscoKey

	// Unknown peer must be ignored without creating state.
	s.handleCallMeMaybeAt(meshproto.DiscoKey{99}, nil, now)
	if len(s.peers) != 1 || s.syncRecv.Load() != 0 || s.syncLimited.Load() != 1 {
		t.Fatalf("unknown peer not rejected cleanly: peers=%d recv=%d limited=%d", len(s.peers), s.syncRecv.Load(), s.syncLimited.Load())
	}

	// First CallMeMaybe on an idle peer opens a 5s reverse window without
	// marking business active, and suppresses duplicates for 10s.
	s.handleCallMeMaybeAt(key, []netip.AddrPort{netip.MustParseAddrPort("198.51.100.5:41641")}, now)
	sp := s.peers[key]
	if sp.active.Load() != 0 {
		t.Fatal("CallMeMaybe must not extend business activity")
	}
	if s.syncRecv.Load() != 1 {
		t.Fatalf("syncRecv = %d, want 1", s.syncRecv.Load())
	}
	s.handleCallMeMaybeAt(key, nil, now.Add(5*time.Second))
	if s.syncRecv.Load() != 1 || s.syncLimited.Load() != 2 {
		t.Fatalf("cooldown failed: recv=%d limited=%d", s.syncRecv.Load(), s.syncLimited.Load())
	}
	// Anti ping-pong: even if peer becomes active 2s after receiving CallMeMaybe,
	// outbound CallMeMaybe is held back until the 10s cooldown passes.
	sp.active.Store(now.Add(2 * time.Second).UnixNano())
	sp.syncSince = now // already past initial 1s
	s.step(now.Add(3 * time.Second))
	if sentSync != 0 {
		t.Fatalf("anti-ping-pong failed: sent %d CallMeMaybe during recv cooldown", sentSync)
	}
	s.step(now.Add(callMeMaybeRecvCooldown))
	if sentSync != 1 {
		t.Fatalf("expected outbound CallMeMaybe after cooldown, got %d", sentSync)
	}
}

func TestProbeSchedulerActivePingBoostBreaksFiveMinuteBackoff(t *testing.T) {
	s, peers := schedulerFixture(1)
	now := time.Unix(1_700_000_000, 0)
	key := peers[0].DiscoKey
	sp := s.peers[key]
	sp.active.Store(now.UnixNano())
	sp.lastActive = now
	pub := peers[0].Endpoints[2]
	// Simulate every candidate backed off to 5 minutes.
	for i := range sp.candidates {
		sp.candidates[i].attempt = 8
		sp.candidates[i].next = now.Add(5 * time.Minute)
	}
	var probed []netip.AddrPort
	s.send = func(_ meshproto.DiscoKey, ep netip.AddrPort) error {
		probed = append(probed, ep)
		return nil
	}
	s.step(now)
	if len(probed) != 0 {
		t.Fatalf("backed-off candidates should not probe yet, got %v", probed)
	}
	// Inbound authenticated ping from pub while active must immediately boost pub.
	s.requestFromAt(key, pub, now.Add(time.Second))
	s.step(now.Add(time.Second))
	if len(probed) != 1 || probed[0] != pub {
		t.Fatalf("active ping boost did not probe %v immediately: got %v", pub, probed)
	}
	// Cooldown prevents a flood of pings from bypassing pacing.
	for i := range sp.candidates {
		if sp.candidates[i].ep == pub {
			sp.candidates[i].next = now.Add(5 * time.Minute)
		}
	}
	s.requestFromAt(key, pub, now.Add(2*time.Second))
	s.step(now.Add(2 * time.Second))
	if len(probed) != 1 {
		t.Fatalf("pingBoostCooldown failed: probed %v", probed)
	}
}

// portRestrictedNAT simulates a Port-Restricted Cone (NAT3) router on loopback:
// it exposes one public UDP port for one internal magicSock, forwards outbound
// packets to any destination while recording a short conntrack window, and
// drops inbound packets whose source IP:Port was not contacted within that
// window.
type portRestrictedNAT struct {
	wan       *net.UDPConn
	lan       *net.UDPConn
	innerAddr netip.AddrPort
	window    time.Duration

	mu     sync.Mutex
	opened map[netip.AddrPort]time.Time
	closed bool
}

func newPortRestrictedNAT(t *testing.T, innerPort uint16, window time.Duration) *portRestrictedNAT {
	t.Helper()
	wan, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	lan, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		wan.Close()
		t.Fatal(err)
	}
	n := &portRestrictedNAT{
		wan:       wan,
		lan:       lan,
		innerAddr: netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), innerPort),
		window:    window,
		opened:    make(map[netip.AddrPort]time.Time),
	}
	go n.runWAN()
	return n
}

func (n *portRestrictedNAT) publicAddr() netip.AddrPort {
	ua := n.wan.LocalAddr().(*net.UDPAddr)
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), uint16(ua.Port))
}

func (n *portRestrictedNAT) sendFromInner(dst netip.AddrPort, pkt []byte) error {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return net.ErrClosed
	}
	n.opened[dst] = time.Now()
	n.mu.Unlock()
	_, err := n.wan.WriteToUDPAddrPort(pkt, dst)
	return err
}

func (n *portRestrictedNAT) runWAN() {
	buf := make([]byte, 2048)
	for {
		k, from, err := n.wan.ReadFromUDPAddrPort(buf)
		if err != nil {
			return
		}
		src := netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		n.mu.Lock()
		last, ok := n.opened[src]
		allow := ok && time.Since(last) <= n.window
		n.mu.Unlock()
		if !allow {
			continue // NAT3 drops unsolicited or expired-conntrack UDP packets
		}
		_, _ = n.lan.WriteToUDPAddrPort(buf[:k], n.innerAddr)
	}
}

func (n *portRestrictedNAT) close() {
	n.mu.Lock()
	n.closed = true
	n.mu.Unlock()
	_ = n.wan.Close()
	_ = n.lan.Close()
}

// Reproduces the exact NAT3 <-> NAT3 failure mode: both peers are active over
// the relay and their UDP probes have drifted out of phase into 5-minute
// backoff, with a strict 2-second port-restricted NAT conntrack window.
// Relay-borne CallMeMaybe must align both sides and punch bidirectional direct
// paths within seconds instead of waiting ~1 hour for phase drift.
func TestCallMeMaybePunchesThroughPortRestrictedNAT3(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	hub := relay.NewHub(logger, relay.AuthConfig{})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go hub.Serve(c)
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var keys [2]PrivateKey
	var discos [2]DiscoPrivateKey
	var channels [2]*tuntest.ChannelTUN
	var devices [2]*WGDatapath
	var sockets [2]*magicSock
	var probers [2]*discoProber
	var nats [2]*portRestrictedNAT
	addrs := [2]netip.Addr{netip.MustParseAddr("100.64.0.31"), netip.MustParseAddr("100.64.0.32")}

	for i := 0; i < 2; i++ {
		keys[i], _ = GenerateKey()
		discos[i], _ = GenerateDiscoKey()
		channels[i] = tuntest.NewChannelTUN()
		d, err := NewWGDatapathOnTUN(channels[i].TUN(), &recordingRouting{}, keys[i], ln.Addr().String(), logger)
		if err != nil {
			t.Fatal(err)
		}
		devices[i] = d
		defer d.Close()

		ms, err := newMagicSock(discos[i], nil)
		if err != nil {
			t.Fatal(err)
		}
		sockets[i] = ms
		defer ms.Close()

		// Strict 2s Port-Restricted Cone NAT in front of each node's magicSock.
		nats[i] = newPortRestrictedNAT(t, ms.LocalPort(), 2*time.Second)
		defer nats[i].close()

		p := newDiscoProber(ms, nil)
		s := newProbeScheduler(p, 50)
		p.scheduler = s
		probers[i] = p
		d.attachDirect(ms, p)
		defer d.detachDirect()
	}

	// Route DISCO pings and pongs through each node's simulated NAT3 so every
	// UDP datagram sees real port-restricted filtering.
	for i := 0; i < 2; i++ {
		idx := i
		ms := sockets[idx]
		p := probers[idx]
		s := p.scheduler
		nat := nats[idx]
		peerNat := nats[1-idx]
		s.send = func(peerDisco meshproto.DiscoKey, ep netip.AddrPort) error {
			tx, err := newDiscoTxID()
			if err != nil {
				return err
			}
			p.mu.Lock()
			p.pending[tx] = pendingProbe{peer: peerDisco, ep: ep, sent: time.Now()}
			p.mu.Unlock()
			pkt, err := sealDisco(ms.disco, peerDisco, discoMessage{Type: discoPing, Tx: tx})
			if err != nil {
				return err
			}
			return nat.sendFromInner(ep, pkt)
		}
		s.reply = func(peerDisco meshproto.DiscoKey, tx discoTxID, _ netip.AddrPort) error {
			pkt, err := sealDisco(ms.disco, peerDisco, discoMessage{Type: discoPong, Tx: tx, Src: peerNat.publicAddr()})
			if err != nil {
				return err
			}
			return nat.sendFromInner(peerNat.publicAddr(), pkt)
		}
		ms.SetAdvertisedEndpoints([]netip.AddrPort{nat.publicAddr()})
	}

	for i := 0; i < 2; i++ {
		j := 1 - i
		cfg := WGConfig{
			NodeKey:       keys[i].Public(),
			OverlayAddr:   addrs[i],
			SelfRelay:     ln.Addr().String(),
			RelayByRegion: map[string]string{"test": ln.Addr().String()},
			Peers: []WGPeer{{
				PublicKey:  keys[j].Public(),
				DiscoKey:   discos[j].Public(),
				DERPHome:   "test",
				AllowedIPs: []netip.Prefix{netip.PrefixFrom(addrs[j], 32)},
			}},
		}
		if err := devices[i].SetConfig(cfg); err != nil {
			t.Fatal(err)
		}
		// Seed each peer with the other's NAT3 public endpoint, ALREADY stuck at
		// out-of-phase 5-minute backoff (simulating a missed initial window).
		probers[i].Probe([]Peer{{DiscoKey: discos[j].Public(), Endpoints: []netip.AddrPort{nats[j].publicAddr()}}})
		s := probers[i].scheduler
		now := time.Now()
		s.mu.Lock()
		sp := s.peers[discos[j].Public()]
		sp.active.Store(now.UnixNano())
		sp.lastActive = now
		sp.candidates[0].attempt = 8
		sp.candidates[0].next = now.Add(time.Duration(4+i) * time.Minute) // staggered 4m vs 5m
		s.mu.Unlock()
	}

	done := make(chan struct{}, 2)
	for i := 0; i < 2; i++ {
		p := probers[i]
		go func() {
			defer func() { done <- struct{}{} }()
			p.run(ctx, probeInterval, nil)
		}()
	}
	defer func() {
		cancel()
		<-done
		<-done
	}()

	// Send business traffic over the relay so both peers remain active.
	pkt := tuntest.Ping(addrs[1], addrs[0])
	select {
	case channels[0].Outbound <- pkt:
	case <-time.After(3 * time.Second):
		t.Fatal("outbound TUN stalled")
	}
	select {
	case <-channels[1].Inbound:
	case <-time.After(10 * time.Second):
		t.Fatal("initial relayed packet did not arrive")
	}

	// With CallMeMaybe, both NAT3 peers must synchronize and punch bidirectional
	// direct paths within seconds (not wait 4-5 minutes / 1 hour).
	deadline := time.Now().Add(6 * time.Second)
	for {
		_, okA := probers[0].bestPath(discos[1].Public())
		_, okB := probers[1].bestPath(discos[0].Public())
		if okA && okB {
			break
		}
		if time.Now().After(deadline) {
			st0 := devices[0].Snapshot().Datapath
			st1 := devices[1].Snapshot().Datapath
			t.Fatalf("NAT3 <-> NAT3 did not punch direct via CallMeMaybe: A=(direct=%v syncSent=%d syncRecv=%d sent=%d) B=(direct=%v syncSent=%d syncRecv=%d sent=%d)",
				okA, st0.ProbeSyncSent, st0.ProbeSyncRecv, st0.ProbeSent,
				okB, st1.ProbeSyncSent, st1.ProbeSyncRecv, st1.ProbeSent)
		}
		time.Sleep(25 * time.Millisecond)
	}

	st0 := devices[0].Snapshot().Datapath
	st1 := devices[1].Snapshot().Datapath
	if st0.ProbeSyncSent+st1.ProbeSyncSent == 0 || st0.ProbeSyncRecv+st1.ProbeSyncRecv == 0 {
		t.Fatalf("expected CallMeMaybe exchange to drive NAT3 punch: A=%+v B=%+v", st0, st1)
	}
}
