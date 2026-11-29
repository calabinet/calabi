package mesh

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/calabinet/calabi/pkg/mesh-proto/stun"
)

func startFakeSTUN(t *testing.T, handler func(pc net.PacketConn, pkt []byte, from *net.UDPAddr)) (*net.UDPConn, string) {
	t.Helper()
	pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen udp4: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFromUDP(buf)
			if err != nil {
				return
			}
			pkt := append([]byte(nil), buf[:n]...)
			handler(pc, pkt, from)
		}
	}()
	t.Cleanup(func() {
		_ = pc.Close()
		<-done
	})
	return pc, pc.LocalAddr().String()
}

func TestCheckNAT_Stage1_ConeSymmetricAndBlocked(t *testing.T) {
	// Cone: two STUN servers report the exact same mapped address.
	mappedSame := netip.MustParseAddrPort("203.0.113.10:50000")
	_, s1 := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			_, _ = pc.WriteTo(stun.BindingResponse(tx, mappedSame), from)
		}
	})
	_, s2 := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			_, _ = pc.WriteTo(stun.BindingResponse(tx, mappedSame), from)
		}
	})

	rep := CheckNAT(context.Background(), NATCheckOptions{
		OverlayIP:          "100.64.0.9",
		STUNServers:        []string{s1, s2},
		AllowPublicSTUN:    false,
		AttemptTimeout:     150 * time.Millisecond,
		allowSameIPForTest: true,
	})
	if rep.NATType != NATCone || rep.HolePunch != HolePunchSupported {
		t.Fatalf("cone check: got %s / %s, want cone / supported (%+v)", rep.NATType, rep.HolePunch, rep)
	}
	if rep.PublicIP != "203.0.113.10" || rep.PublicPort != 50000 || rep.OverlayIP != "100.64.0.9" {
		t.Fatalf("unexpected fields: %+v", rep)
	}
	if rep.PortVaries == nil || *rep.PortVaries {
		t.Fatalf("expected port_varies=false, got %v", rep.PortVaries)
	}

	// Symmetric: second server sees a different mapped port.
	_, s3 := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			_, _ = pc.WriteTo(stun.BindingResponse(tx, netip.MustParseAddrPort("203.0.113.10:50099")), from)
		}
	})
	repSym := CheckNAT(context.Background(), NATCheckOptions{
		STUNServers:        []string{s1, s3},
		AllowPublicSTUN:    false,
		AttemptTimeout:     150 * time.Millisecond,
		allowSameIPForTest: true,
	})
	if repSym.NATType != NATSymmetric || repSym.HolePunch != HolePunchLimited {
		t.Fatalf("symmetric check: got %s / %s, want symmetric / limited", repSym.NATType, repSym.HolePunch)
	}
	if repSym.PortVaries == nil || !*repSym.PortVaries {
		t.Fatalf("expected port_varies=true, got %v", repSym.PortVaries)
	}

	// UDP blocked: silent STUN server.
	_, silent := startFakeSTUN(t, func(net.PacketConn, []byte, *net.UDPAddr) {})
	repBlk := CheckNAT(context.Background(), NATCheckOptions{
		STUNServers:        []string{silent},
		AllowPublicSTUN:    false,
		AttemptTimeout:     80 * time.Millisecond,
		allowSameIPForTest: true,
	})
	if repBlk.NATType != NATUDPBlocked || repBlk.HolePunch != HolePunchBlocked {
		t.Fatalf("blocked check: got %s / %s, want udp_blocked / blocked", repBlk.NATType, repBlk.HolePunch)
	}
}

func TestCheckNAT_Stage2_RFC5780_FullRestrictedPortRestricted(t *testing.T) {
	mapped := netip.MustParseAddrPort("198.51.100.7:41000")

	runMode := func(t *testing.T, answerChangeBoth, answerChangePort bool) NATReport {
		t.Helper()
		var mu sync.Mutex
		altPortPC, _ := startFakeSTUN(t, func(net.PacketConn, []byte, *net.UDPAddr) {})
		otherPC, otherAddr := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
			if tx, ok := stun.IsBindingRequest(pkt); ok {
				_, _ = pc.WriteTo(stun.BindingResponse(tx, mapped), from)
			}
		})
		otherAP := netip.MustParseAddrPort(otherAddr)

		_, primaryAddr := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
			tx, changeIP, changePort, ok := stun.ParseChangeRequest(pkt)
			if !ok {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			switch {
			case changeIP && changePort:
				if answerChangeBoth {
					_, _ = otherPC.WriteTo(stun.BindingResponseWithOther(tx, mapped, otherAP), from)
				}
			case !changeIP && changePort:
				if answerChangePort {
					_, _ = altPortPC.WriteTo(stun.BindingResponseWithOther(tx, mapped, otherAP), from)
				}
			default:
				_, _ = pc.WriteTo(stun.BindingResponseWithOther(tx, mapped, otherAP), from)
			}
		})

		return CheckNAT(context.Background(), NATCheckOptions{
			RFC5780Servers:     []string{primaryAddr},
			AllowPublicSTUN:    false,
			AttemptTimeout:     80 * time.Millisecond,
			allowSameIPForTest: true,
		})
	}

	r1 := runMode(t, true, true)
	if r1.NATType != NATFullCone || r1.HolePunch != HolePunchDirect || r1.ProbeSource != "calabi_rfc5780" {
		t.Fatalf("NAT1: got %+v", r1)
	}
	r2 := runMode(t, false, true)
	if r2.NATType != NATRestrictedCone || r2.HolePunch != HolePunchSupported || r2.ProbeSource != "calabi_rfc5780" {
		t.Fatalf("NAT2: got %+v", r2)
	}
	r3 := runMode(t, false, false)
	if r3.NATType != NATPortRestrictedCone || r3.HolePunch != HolePunchSupported || r3.ProbeSource != "calabi_rfc5780" {
		t.Fatalf("NAT3: got %+v", r3)
	}
}

func TestCheckNAT_Stage2DegradesCleanlyToCone(t *testing.T) {
	mappedSame := netip.MustParseAddrPort("203.0.113.55:51000")
	_, s1 := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			_, _ = pc.WriteTo(stun.BindingResponse(tx, mappedSame), from)
		}
	})
	_, s2 := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			_, _ = pc.WriteTo(stun.BindingResponse(tx, mappedSame), from)
		}
	})
	_, silent5780 := startFakeSTUN(t, func(net.PacketConn, []byte, *net.UDPAddr) {})

	rep := CheckNAT(context.Background(), NATCheckOptions{
		STUNServers:        []string{s1, s2},
		RFC5780Servers:     []string{silent5780},
		AllowPublicSTUN:    false,
		AttemptTimeout:     80 * time.Millisecond,
		allowSameIPForTest: true,
	})
	if rep.NATType != NATCone || rep.HolePunch != HolePunchSupported || rep.ProbeSource != "edge" {
		t.Fatalf("expected graceful degradation to cone, got %+v", rep)
	}
}

func TestCheckNAT_SelfHostedNeverUsesPublicSTUN(t *testing.T) {
	rep := CheckNAT(context.Background(), NATCheckOptions{
		AllowPublicSTUN: false,
		AttemptTimeout:  50 * time.Millisecond,
	})
	if rep.NATType != NATUnknown || rep.Detail != "no_stun_servers" {
		t.Fatalf("self-hosted with 0 servers: got %+v", rep)
	}
}

// Regression: RFC 5780 §4.4 requires filtering tests (Test II/III) to run on a
// fresh local UDP socket that has NEVER sent to OTHER-ADDRESS. If Test II
// reuses the mapping socket that just probed OTHER-ADDRESS, even a NAT2/NAT3
// router has an open pinhole for OTHER-ADDRESS and falsely reports NAT1.
func TestCheckNAT_RFC5780UsesFreshSocketForFiltering(t *testing.T) {
	mapped := netip.MustParseAddrPort("198.51.100.7:41000")
	var mu sync.Mutex
	contactedOther := make(map[int]bool)

	altPortPC, _ := startFakeSTUN(t, func(net.PacketConn, []byte, *net.UDPAddr) {})
	otherPC, otherAddr := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			mu.Lock()
			contactedOther[from.Port] = true
			mu.Unlock()
			_, _ = pc.WriteTo(stun.BindingResponse(tx, mapped), from)
		}
	})
	otherAP := netip.MustParseAddrPort(otherAddr)

	_, primaryAddr := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		tx, changeIP, changePort, ok := stun.ParseChangeRequest(pkt)
		if !ok {
			return
		}
		mu.Lock()
		pinholeOpen := contactedOther[from.Port]
		mu.Unlock()
		switch {
		case changeIP && changePort:
			// Simulate a real NAT2 router: allow reply from OTHER-ADDRESS ONLY
			// if that exact local port previously opened a pinhole to OTHER-ADDRESS.
			if pinholeOpen {
				_, _ = otherPC.WriteTo(stun.BindingResponseWithOther(tx, mapped, otherAP), from)
			}
		case !changeIP && changePort:
			_, _ = altPortPC.WriteTo(stun.BindingResponseWithOther(tx, mapped, otherAP), from)
		default:
			_, _ = pc.WriteTo(stun.BindingResponseWithOther(tx, mapped, otherAP), from)
		}
	})

	rep := CheckNAT(context.Background(), NATCheckOptions{
		RFC5780Servers:     []string{primaryAddr},
		AllowPublicSTUN:    false,
		AttemptTimeout:     80 * time.Millisecond,
		allowSameIPForTest: true,
	})
	if rep.NATType != NATRestrictedCone {
		t.Fatalf("NAT2 behind pinhole check: got %s, want restricted_cone (%+v)", rep.NATType, rep)
	}
}

// Regression: non-compliant STUN servers that ignore CHANGE-REQUEST and reply
// from primary IP:Port must not be mistaken for NAT1 or NAT2.
func TestCheckNAT_RFC5780RejectsWrongReplySource(t *testing.T) {
	mapped := netip.MustParseAddrPort("198.51.100.8:42000")
	_, otherAddr := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			_, _ = pc.WriteTo(stun.BindingResponse(tx, mapped), from)
		}
	})
	otherAP := netip.MustParseAddrPort(otherAddr)

	// Broken server: always replies from primary socket even when CHANGE-REQUEST is set.
	_, primaryAddr := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, _, _, ok := stun.ParseChangeRequest(pkt); ok {
			_, _ = pc.WriteTo(stun.BindingResponseWithOther(tx, mapped, otherAP), from)
		}
	})

	rep := CheckNAT(context.Background(), NATCheckOptions{
		RFC5780Servers:     []string{primaryAddr},
		AllowPublicSTUN:    false,
		AttemptTimeout:     80 * time.Millisecond,
		allowSameIPForTest: true,
	})
	if rep.NATType != NATPortRestrictedCone {
		t.Fatalf("broken CHANGE-REQUEST responder: got %s, want port_restricted_cone (%+v)", rep.NATType, rep)
	}
}

// Regression: before connecting to mesh, if public STUN servers answer Test I
// without RFC 5780 OTHER-ADDRESS, CheckNAT must never falsely report udp_blocked.
func TestCheckNAT_Stage2TestISuccessNeverReportsUDPBlocked(t *testing.T) {
	mapped := netip.MustParseAddrPort("203.0.113.88:52000")
	_, plain1 := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			_, _ = pc.WriteTo(stun.BindingResponse(tx, mapped), from) // no OTHER-ADDRESS
		}
	})
	_, plain2 := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			_, _ = pc.WriteTo(stun.BindingResponse(tx, mapped), from) // no OTHER-ADDRESS
		}
	})
	_, silent := startFakeSTUN(t, func(net.PacketConn, []byte, *net.UDPAddr) {})

	// Two plain STUN servers without OTHER-ADDRESS still yield Cone via shared-socket mapping fallback.
	repTwo := CheckNAT(context.Background(), NATCheckOptions{
		RFC5780Servers:     []string{plain1, plain2},
		AllowPublicSTUN:    false,
		AttemptTimeout:     80 * time.Millisecond,
		allowSameIPForTest: true,
	})
	if repTwo.NATType != NATCone || repTwo.PublicIP != "203.0.113.88" {
		t.Fatalf("two plain Stage 2 servers: got %+v, want cone with public_ip=203.0.113.88", repTwo)
	}

	// One plain STUN server + one silent must degrade to unknown (NOT udp_blocked) with PublicIP populated.
	repOne := CheckNAT(context.Background(), NATCheckOptions{
		RFC5780Servers:     []string{plain1, silent},
		AllowPublicSTUN:    false,
		AttemptTimeout:     80 * time.Millisecond,
		allowSameIPForTest: true,
	})
	if repOne.NATType == NATUDPBlocked {
		t.Fatalf("Test I succeeded yet falsely reported udp_blocked: %+v", repOne)
	}
	if repOne.NATType != NATUnknown || repOne.PublicIP != "203.0.113.88" || repOne.Detail != "rfc5780_unavailable" {
		t.Fatalf("one plain Stage 2 server: got %+v", repOne)
	}
}

// Regression: mixing a LAN self-hosted Edge (private mapped IP) with public
// platform Edges must not trigger false NAT4, and a one-off ephemeral port
// collision on the first Stage 1 socket is double-checked on a second socket.
func TestCheckNAT_Stage1FiltersPrivateEdgeAndConfirmsPortCollision(t *testing.T) {
	_, lanEdge := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			_, _ = pc.WriteTo(stun.BindingResponse(tx, netip.MustParseAddrPort("192.168.1.50:50000")), from)
		}
	})
	pubMapped := netip.MustParseAddrPort("203.0.113.90:50000")
	_, pub1 := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			_, _ = pc.WriteTo(stun.BindingResponse(tx, pubMapped), from)
		}
	})
	_, pub2 := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			_, _ = pc.WriteTo(stun.BindingResponse(tx, pubMapped), from)
		}
	})

	repMix := CheckNAT(context.Background(), NATCheckOptions{
		STUNServers:        []string{lanEdge, pub1, pub2},
		AllowPublicSTUN:    false,
		AttemptTimeout:     80 * time.Millisecond,
		allowSameIPForTest: true,
	})
	if repMix.NATType != NATCone || repMix.PublicIP != "203.0.113.90" {
		t.Fatalf("LAN+public Edge mix: got %+v, want cone with 203.0.113.90", repMix)
	}

	// Simulate a one-off port collision on the first local port only.
	var mu sync.Mutex
	var firstPort int
	_, collisionSrv := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			mu.Lock()
			if firstPort == 0 {
				firstPort = from.Port
			}
			collided := from.Port == firstPort
			mu.Unlock()
			ap := pubMapped
			if collided {
				ap = netip.MustParseAddrPort("203.0.113.90:59999")
			}
			_, _ = pc.WriteTo(stun.BindingResponse(tx, ap), from)
		}
	})
	repCollision := CheckNAT(context.Background(), NATCheckOptions{
		STUNServers:        []string{pub1, collisionSrv},
		AllowPublicSTUN:    false,
		AttemptTimeout:     80 * time.Millisecond,
		allowSameIPForTest: true,
	})
	if repCollision.NATType != NATCone {
		t.Fatalf("one-off port collision falsely reported %s (%+v)", repCollision.NATType, repCollision)
	}
}

// Regression: when Stage 1 sees different public egress IPs across two Edge
// regions (e.g. domestic direct vs overseas proxy) or Stage 2 RFC 5780 goes out
// a different proxy IP, split-routing must not falsely report NAT4 or overwrite
// the real broadband NAT classification with the proxy exit's NAT.
func TestCheckNAT_SplitEgressGuardAndPrivateOtherRejected(t *testing.T) {
	if hasDistinctOther(netip.MustParseAddrPort("1.2.3.4:3478"), netip.MustParseAddrPort("10.10.0.62:443"), false) {
		t.Fatal("hasDistinctOther must reject RFC1918 OTHER-ADDRESS")
	}
	if hasDistinctOther(netip.MustParseAddrPort("1.2.3.4:3478"), netip.MustParseAddrPort("0.0.0.0:3479"), false) {
		t.Fatal("hasDistinctOther must reject unspecified OTHER-ADDRESS")
	}

	homeMapped := netip.MustParseAddrPort("171.212.157.167:10126")
	proxyMapped := netip.MustParseAddrPort("154.9.243.110:54288")

	_, edgeHome := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			_, _ = pc.WriteTo(stun.BindingResponse(tx, homeMapped), from)
		}
	})
	_, edgeOverseas := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			_, _ = pc.WriteTo(stun.BindingResponse(tx, proxyMapped), from)
		}
	})
	_, pubHome1 := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			_, _ = pc.WriteTo(stun.BindingResponse(tx, homeMapped), from)
		}
	})
	_, pubHome2 := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			_, _ = pc.WriteTo(stun.BindingResponse(tx, homeMapped), from)
		}
	})

	// RFC 5780 server reachable via proxy exit IP (returns proxyMapped, NOT homeMapped).
	otherPC, otherAddr := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		if tx, ok := stun.IsBindingRequest(pkt); ok {
			_, _ = pc.WriteTo(stun.BindingResponse(tx, proxyMapped), from)
		}
	})
	otherAP := netip.MustParseAddrPort(otherAddr)
	_, proxy5780 := startFakeSTUN(t, func(pc net.PacketConn, pkt []byte, from *net.UDPAddr) {
		tx, changeIP, changePort, ok := stun.ParseChangeRequest(pkt)
		if !ok {
			return
		}
		if changeIP && changePort {
			_, _ = otherPC.WriteTo(stun.BindingResponseWithOther(tx, proxyMapped, otherAP), from)
			return
		}
		_, _ = pc.WriteTo(stun.BindingResponseWithOther(tx, proxyMapped, otherAP), from)
	})

	origMap := DefaultPublicMappingSTUNServers
	orig5780 := DefaultPublicRFC5780Servers
	DefaultPublicMappingSTUNServers = []string{pubHome1, pubHome2}
	DefaultPublicRFC5780Servers = []string{proxy5780}
	t.Cleanup(func() {
		DefaultPublicMappingSTUNServers = origMap
		DefaultPublicRFC5780Servers = orig5780
	})

	// 1) Before connecting: public mapping finds homeMapped Cone; overseas proxy
	// RFC 5780 returns proxyMapped != homeMapped and must NOT overwrite with proxy NAT1.
	repBefore := CheckNAT(context.Background(), NATCheckOptions{
		AllowPublicSTUN:    true,
		AttemptTimeout:     80 * time.Millisecond,
		allowSameIPForTest: true,
	})
	if repBefore.NATType != NATCone || repBefore.PublicIP != "171.212.157.167" {
		t.Fatalf("before connect with split proxy: got %+v, want cone on 171.212.157.167", repBefore)
	}

	// 2) After connecting: domestic Edge + overseas proxy Edge see different IPs;
	// same-egress verification confirms Cone on 171.212.157.167 instead of false NAT4!
	repAfter := CheckNAT(context.Background(), NATCheckOptions{
		STUNServers:        []string{edgeHome, edgeOverseas},
		AllowPublicSTUN:    true,
		AttemptTimeout:     80 * time.Millisecond,
		allowSameIPForTest: true,
	})
	if repAfter.NATType != NATCone || repAfter.PublicIP != "171.212.157.167" {
		t.Fatalf("after connect with split-egress Edges: got %+v, want cone on 171.212.157.167", repAfter)
	}

	// 3) After connecting when the 2nd Edge times out (len(stage1Mapped) == 1):
	// expectedPublicIP must still be enforced so overseas proxy RFC 5780 cannot
	// overwrite homeMapped with proxy NAT1, and same-egress mapping still yields Cone.
	_, silentEdge := startFakeSTUN(t, func(net.PacketConn, []byte, *net.UDPAddr) {})
	repSingle := CheckNAT(context.Background(), NATCheckOptions{
		STUNServers:        []string{edgeHome, silentEdge},
		AllowPublicSTUN:    true,
		AttemptTimeout:     80 * time.Millisecond,
		allowSameIPForTest: true,
	})
	if repSingle.NATType != NATCone || repSingle.PublicIP != "171.212.157.167" {
		t.Fatalf("single responsive Edge + overseas proxy 5780: got %+v, want cone on 171.212.157.167", repSingle)
	}
}
