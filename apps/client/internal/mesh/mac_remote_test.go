package mesh

import (
	"net/netip"
	"testing"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// A Mac exposes only its fixed agent port, and only the owner's own devices may
// reach it: no account grants exist for macOS, and a declared alternate port is
// ignored.
func TestMacRemotePortOnlyReachableByOwnDevices(t *testing.T) {
	local := netip.MustParseAddr("100.64.0.12")
	own := netip.MustParseAddr("100.64.0.11")
	stranger := netip.MustParseAddr("100.64.0.13")
	nm := NetMap{
		Self: Peer{NodeKey: mustKey(1), Overlay: local, OS: "darwin"},
		SelfServices: []DeclaredService{
			{Name: meshproto.MacRemoteService, Proto: "tcp", Port: 2222},
		},
		Peers: []Peer{
			{NodeKey: mustKey(2), Overlay: own, SameOwner: true, OS: "windows"},
			{NodeKey: mustKey(3), Overlay: stranger, OS: "linux"},
		},
	}
	cfg := BuildWGConfig(nm)
	if len(cfg.RemoteLoginPorts) != 1 || cfg.RemoteLoginPorts[0] != meshproto.MacRemotePort {
		t.Fatalf("ports = %v, want only %d", cfg.RemoteLoginPorts, meshproto.MacRemotePort)
	}
	if len(cfg.RemoteLoginGrants) != 0 {
		t.Fatalf("a Mac must carry no account grants: %+v", cfg.RemoteLoginGrants)
	}
	if len(cfg.SSHOwners) != 1 || cfg.SSHOwners[0] != own {
		t.Fatalf("own-device list = %v, want [%v]", cfg.SSHOwners, own)
	}

	tun := &filteredTUN{filter: &PacketFilter{}, flows: newFlowTable()}
	guard := &remoteLoginFilter{local: local, owners: map[netip.Addr]bool{}, ports: map[uint16]bool{}, grants: map[remoteLoginGrant]bool{}}
	for _, ip := range cfg.SSHOwners {
		guard.owners[ip] = true
	}
	for _, port := range cfg.RemoteLoginPorts {
		guard.ports[port] = true
	}
	tun.remoteLogin.Store(guard)
	packet := func(source netip.Addr, port uint16) []byte {
		p := ipv4(source.String(), protoTCP, port, 0)
		copy(p[16:20], local.AsSlice())
		return p
	}
	for _, test := range []struct {
		source netip.Addr
		port   uint16
		allow  bool
	}{
		{own, meshproto.MacRemotePort, true},
		{stranger, meshproto.MacRemotePort, false},
		{stranger, 17401, true}, // the file channel keeps its own rules
	} {
		if got := tun.allowInbound(packet(test.source, test.port)); got != test.allow {
			t.Fatalf("source %v port %d: allowed = %v, want %v", test.source, test.port, got, test.allow)
		}
	}
}
