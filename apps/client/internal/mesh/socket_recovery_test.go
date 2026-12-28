package mesh

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
	"github.com/calabinet/calabi/pkg/mesh-proto/stun"
)

func TestMagicSockReflexiveFallbackAndClear(t *testing.T) {
	key, err := GenerateDiscoKey()
	if err != nil {
		t.Fatal(err)
	}
	ms, err := newMagicSock(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ms.Close()

	base := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	pub := netip.MustParseAddrPort("198.51.100.42:54321")
	ms.RememberReflexive(pub, base)

	// Consecutive transient misses up to stunFallbackMaxFailures keep the cached address.
	for i := 1; i <= stunFallbackMaxFailures; i++ {
		got, ok := ms.FallbackReflexive(base.Add(time.Duration(i) * time.Minute))
		if !ok || got != pub {
			t.Fatalf("miss %d: got (%v, %v), want (%v, true)", i, got, ok, pub)
		}
	}
	// Exceeding the consecutive-miss limit stops serving the stale endpoint.
	if got, ok := ms.FallbackReflexive(base.Add(3 * time.Minute)); ok {
		t.Fatalf("miss %d unexpectedly returned cached %v", stunFallbackMaxFailures+1, got)
	}

	// A fresh STUN confirmation resets the streak, but age still bounds fallback.
	ms.RememberReflexive(pub, base)
	if got, ok := ms.FallbackReflexive(base.Add(stunFallbackMaxAge + time.Second)); ok {
		t.Fatalf("expired fallback unexpectedly returned %v", got)
	}

	// ClearReflexive drops the cached endpoint immediately (e.g. wake/network change).
	ms.RememberReflexive(pub, base)
	ms.ClearReflexive()
	if got, ok := ms.FallbackReflexive(base.Add(time.Second)); ok {
		t.Fatalf("fallback after ClearReflexive unexpectedly returned %v", got)
	}
}

func TestControllerReportEndpointsKeepsCachedReflexiveOnTransientSTUNTimeout(t *testing.T) {
	key, err := GenerateDiscoKey()
	if err != nil {
		t.Fatal(err)
	}
	ms, err := newMagicSock(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ms.Close()

	// Spin up a local UDP STUN responder we can silence on demand.
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stunConn := pc.(*net.UDPConn)
	defer stunConn.Close()
	stunAddr := stunConn.LocalAddr().(*net.UDPAddr).AddrPort()

	var dropSTUN atomic.Bool
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := stunConn.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			if dropSTUN.Load() || !stun.IsSTUN(buf[:n]) {
				continue
			}
			tx := stun.TxOf(buf[:n])
			// Return a distinct public IP so it cannot collide with localEndpoints().
			mapped := netip.MustParseAddrPort("203.0.113.77:41234")
			_, _ = stunConn.WriteToUDPAddrPort(stun.BindingResponse(tx, mapped), from)
		}
	}()

	fc := &fakeCoord{reportedCh: make(chan []string, 8)}
	ctrl := &Controller{
		Coord:  dialFake(t, fc),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	ctrl.setStunServer(stunAddr)

	wantPub := netip.MustParseAddrPort("203.0.113.77:41234")
	hasPubStr := func(eps []string) bool {
		for _, ep := range eps {
			if ep == wantPub.String() {
				return true
			}
		}
		return false
	}
	hasPubAP := func(eps []netip.AddrPort) bool {
		for _, ep := range eps {
			if ep == wantPub {
				return true
			}
		}
		return false
	}
	waitReport := func() []string {
		t.Helper()
		select {
		case eps := <-fc.reportedCh:
			return eps
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for ReportEndpoints")
			return nil
		}
	}

	// 1. Healthy STUN populates cache and reports reflexive endpoint.
	ctrl.reportEndpoints(context.Background(), 1, ms)
	if got := waitReport(); !hasPubStr(got) {
		t.Fatalf("initial report missing reflexive endpoint: %v", got)
	}

	// 2. Silence STUN: first two failures keep the cached reflexive endpoint.
	dropSTUN.Store(true)
	for i := 1; i <= stunFallbackMaxFailures; i++ {
		ctrl.reportEndpoints(context.Background(), 1, ms)
		if got := waitReport(); !hasPubStr(got) {
			t.Fatalf("transient STUN miss %d dropped cached reflexive endpoint: %v", i, got)
		}
		if !hasPubAP(ms.AdvertisedEndpoints()) {
			t.Fatalf("transient STUN miss %d dropped cached reflexive endpoint from AdvertisedEndpoints", i)
		}
	}

	// 3. Third consecutive failure drops the stale reflexive endpoint.
	ctrl.reportEndpoints(context.Background(), 1, ms)
	if got := waitReport(); hasPubStr(got) {
		t.Fatalf("persistent STUN failure still kept stale reflexive endpoint: %v", got)
	}
}

func TestMagicSockRebindRotatesPortAndServesTraffic(t *testing.T) {
	aKey, _ := GenerateDiscoKey()
	bKey, _ := GenerateDiscoKey()

	a, err := newMagicSock(aKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := newMagicSock(bKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	a.RememberReflexive(netip.MustParseAddrPort("198.51.100.1:40000"), time.Now())
	a.SetAdvertisedEndpoints([]netip.AddrPort{netip.MustParseAddrPort("198.51.100.1:40000")})

	beforePort := a.LocalPort()
	oldPort, newPort, err := a.Rebind()
	if err != nil {
		t.Fatalf("Rebind: %v", err)
	}
	if oldPort != beforePort {
		t.Fatalf("oldPort = %d, want %d", oldPort, beforePort)
	}
	if newPort == 0 || a.LocalPort() != newPort {
		t.Fatalf("newPort = %d, LocalPort() = %d", newPort, a.LocalPort())
	}
	if _, ok := a.FallbackReflexive(time.Now()); ok {
		t.Fatal("Rebind did not clear cached reflexive endpoint")
	}
	if eps := a.AdvertisedEndpoints(); len(eps) != 0 {
		t.Fatalf("Rebind did not clear cached advertised endpoints: %v", eps)
	}

	// Verify the new socket can exchange DISCO ping/pong with peer B.
	pongCh := make(chan netip.AddrPort, 1)
	a.setPongHandler(func(peer meshproto.DiscoKey, _ discoTxID, from netip.AddrPort) {
		if peer == bKey.Public() {
			select {
			case pongCh <- from:
			default:
			}
		}
	})
	bAddr := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), b.LocalPort())
	if _, err := a.SendPing(bKey.Public(), bAddr); err != nil {
		t.Fatalf("SendPing after Rebind: %v", err)
	}
	select {
	case from := <-pongCh:
		if from.Port() != b.LocalPort() {
			t.Fatalf("pong from port %d, want %d", from.Port(), b.LocalPort())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pong after Rebind")
	}

	// Rebind after Close must fail cleanly.
	if err := a.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, _, err := a.Rebind(); err == nil {
		t.Fatal("Rebind after Close unexpectedly succeeded")
	}
}

func TestProbeSchedulerSocketStuckTriggerAndGuardrails(t *testing.T) {
	p := newDiscoProber(&magicSock{}, nil)
	s := newProbeScheduler(p, 50)
	s.send = func(meshproto.DiscoKey, netip.AddrPort) error { return nil }
	s.sendSync = func(meshproto.DiscoKey, []netip.AddrPort) error { return nil }
	s.ownEndpoints = func() []netip.AddrPort {
		return []netip.AddrPort{netip.MustParseAddrPort("203.0.113.10:40000")}
	}
	p.scheduler = s

	var stuckCount atomic.Int32
	s.setSocketStuckHandler(func() {
		stuckCount.Add(1)
	})

	peerA := meshproto.DiscoKey{1}
	peerB := meshproto.DiscoKey{2}
	epA := netip.MustParseAddrPort("203.0.113.20:41641")
	epB := netip.MustParseAddrPort("203.0.113.21:41641")
	s.update([]Peer{
		{DiscoKey: peerA, Endpoints: []netip.AddrPort{epA}},
		{DiscoKey: peerB, Endpoints: []netip.AddrPort{epB}},
	})

	now := time.Now()
	setActive := func(key meshproto.DiscoKey, at time.Time) {
		s.mu.Lock()
		s.peers[key].active.Store(at.UnixNano())
		s.mu.Unlock()
	}

	// Guardrail 1: if ANOTHER peer has a live direct path, never rotate the shared UDP socket.
	p.mu.Lock()
	p.paths[peerB] = peerPath{ep: epB, confirmed: now, rtt: 10 * time.Millisecond, srtt: 10 * time.Millisecond, samples: 2}
	p.mu.Unlock()

	cur := now
	for i := 0; i < 6; i++ {
		setActive(peerA, cur)
		p.mu.Lock()
		p.paths[peerB] = peerPath{ep: epB, confirmed: cur, rtt: 10 * time.Millisecond, srtt: 10 * time.Millisecond, samples: 2}
		p.mu.Unlock()
		s.step(cur)
		cur = cur.Add(70 * time.Second)
	}
	if stuckCount.Load() != 0 {
		t.Fatalf("stuckCount = %d while peerB had a valid direct path, want 0", stuckCount.Load())
	}

	// Expire peerB's direct path: now zero peers are direct, so peerA's failed sync rounds trigger rebind.
	p.mu.Lock()
	delete(p.paths, peerB)
	p.mu.Unlock()
	setActive(peerA, cur)
	s.step(cur)
	if stuckCount.Load() != 1 {
		t.Fatalf("stuckCount = %d after all direct paths gone, want 1", stuckCount.Load())
	}

	// Guardrail 2: reset() must NOT clear the rebind cooldown.
	s.reset()
	cur = cur.Add(time.Minute)
	for i := 0; i < 5; i++ {
		setActive(peerA, cur)
		s.step(cur)
		cur = cur.Add(35 * time.Second)
	}
	if stuckCount.Load() != 1 {
		t.Fatalf("stuckCount = %d within rebind cooldown, want 1", stuckCount.Load())
	}

	// After cooldown elapses with continued failure, a second rebind is allowed.
	cur = cur.Add(rebindCooldownDesktop)
	setActive(peerA, cur)
	s.step(cur)
	if stuckCount.Load() != 2 {
		t.Fatalf("stuckCount = %d after rebind cooldown elapsed, want 2", stuckCount.Load())
	}
}

func TestControllerSocketRebindLoopRotatesAndReports(t *testing.T) {
	key, err := GenerateDiscoKey()
	if err != nil {
		t.Fatal(err)
	}
	ms, err := newMagicSock(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ms.Close()

	p := newDiscoProber(ms, nil)
	s := newProbeScheduler(p, 50)
	p.scheduler = s
	peerKey := meshproto.DiscoKey{9}
	s.update([]Peer{{DiscoKey: peerKey, Endpoints: []netip.AddrPort{netip.MustParseAddrPort("203.0.113.9:41641")}}})
	s.mu.Lock()
	s.peers[peerKey].syncAttempt = 4
	s.mu.Unlock()

	fc := &fakeCoord{reportedCh: make(chan []string, 4)}
	ctrl := &Controller{
		Coord:               dialFake(t, fc),
		Logger:              slog.New(slog.NewTextHandler(io.Discard, nil)),
		rebindPrePunchDelay: 40 * time.Millisecond,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rebindCh := make(chan struct{}, 1)
	go ctrl.socketRebindLoop(ctx, 42, ms, p, rebindCh)

	beforePort := ms.LocalPort()
	start := time.Now()
	rebindCh <- struct{}{}

	// Scheduler state must be reset BEFORE ReportEndpoints advertises the new port.
	select {
	case eps := <-fc.reportedCh:
		if elapsed := time.Since(start); elapsed < 30*time.Millisecond {
			t.Fatalf("ReportEndpoints fired too early (%v), expected pre-punch wait before advertising new port", elapsed)
		}
		s.mu.Lock()
		attempt := s.peers[peerKey].syncAttempt
		s.mu.Unlock()
		if attempt != 0 {
			t.Fatalf("scheduler syncAttempt = %d when ReportEndpoints fired, want 0 (reset before advertise)", attempt)
		}
		afterPort := ms.LocalPort()
		if afterPort == 0 {
			t.Fatal("afterPort is 0")
		}
		foundNewPort := false
		for _, raw := range eps {
			if ap, err := netip.ParseAddrPort(raw); err == nil && ap.Port() == afterPort {
				foundNewPort = true
				break
			}
		}
		if !foundNewPort {
			t.Fatalf("reported endpoints %v do not carry rebound port %d (before=%d)", eps, afterPort, beforePort)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for endpoint report after socket rebind")
	}
}
