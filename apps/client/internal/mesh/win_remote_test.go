package mesh

import (
	"net/netip"
	"testing"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// Windows native remote port 17404/TCP is strictly SameOwner-only: even a peer granted
// cross-member RDP access must NOT bypass the TUN filter to reach 17404.
func TestWinRemotePortOnlyReachableBySameOwner(t *testing.T) {
	local := netip.MustParseAddr("100.64.0.20")
	own := netip.MustParseAddr("100.64.0.21")
	rdpGuest := netip.MustParseAddr("100.64.0.22")
	stranger := netip.MustParseAddr("100.64.0.23")

	nm := NetMap{
		Self: Peer{NodeKey: mustKey(1), Overlay: local, OS: "windows"},
		Peers: []Peer{
			{NodeKey: mustKey(2), Overlay: own, SameOwner: true, OS: "darwin"},
			{NodeKey: mustKey(3), Overlay: rdpGuest, RDPAccessAllowed: true, OS: "windows"},
			{NodeKey: mustKey(4), Overlay: stranger, OS: "linux"},
		},
	}
	cfg := BuildWGConfig(nm)

	tun := &filteredTUN{filter: &PacketFilter{}, flows: newFlowTable()}
	guard := &remoteLoginFilter{
		local:         local,
		rdp:           true,
		owners:        map[netip.Addr]bool{},
		sameOwners:    map[netip.Addr]bool{},
		ports:         map[uint16]bool{3389: true},
		winRemotePort: meshproto.WinRemotePort,
		grants:        map[remoteLoginGrant]bool{},
	}
	for _, ip := range cfg.RDPOwners {
		guard.owners[ip] = true
	}
	for _, ip := range cfg.SSHOwners {
		guard.sameOwners[ip] = true
	}
	tun.remoteLogin.Store(guard)

	pkt := func(src netip.Addr, port uint16) []byte {
		p := ipv4(src.String(), protoTCP, port, 0)
		copy(p[16:20], local.AsSlice())
		return p
	}

	cases := []struct {
		src   netip.Addr
		port  uint16
		allow bool
	}{
		{own, meshproto.WinRemotePort, true},
		{rdpGuest, meshproto.WinRemotePort, false}, // RDP guest MUST NOT reach native 17404
		{stranger, meshproto.WinRemotePort, false},
		{rdpGuest, 3389, true}, // RDP still obeys RDPOwners
		{stranger, 3389, false},
	}
	for _, tc := range cases {
		if got := tun.allowInbound(pkt(tc.src, tc.port)); got != tc.allow {
			t.Fatalf("src=%v port=%d: allow=%v, want %v", tc.src, tc.port, got, tc.allow)
		}
	}
}
