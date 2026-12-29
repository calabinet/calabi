package mesh

import (
	"context"
	"io"
	"log/slog"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/rdpconfig"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
	meshpb "github.com/calabinet/calabi/pkg/mesh-proto/meshpb"
	"golang.zx2c4.com/wireguard/tun/tuntest"
)

type switchRelay struct {
	*fakeRelay
	src meshproto.NodeKey
	to  *meshBind
}

func (r switchRelay) Send(_ string, dst meshproto.NodeKey, pkt []byte) error {
	r.to.deliver(r.src, pkt)
	return nil
}

func TestRDPSwitchWithoutUserAgent(t *testing.T) {
	for _, mode := range []string{"relay", "direct", "retry"} {
		t.Run(mode, func(t *testing.T) {
			a, b := meshproto.NodeKey{1}, meshproto.NodeKey{2}
			da, _ := GenerateDiscoKey()
			db, _ := GenerateDiscoKey()
			var reads, state atomic.Int32
			newNode := func(key meshproto.NodeKey, priv DiscoPrivateKey, p Peer) (*Controller, *WGDatapath) {
				wg := &WGDatapath{bind: newMeshBind(key, nil, slog.Default()), filter: &PacketFilter{}}
				c := &Controller{Datapath: wg, disco: priv}
				c.registered.Store(true)
				c.setPeers([]Peer{p})
				wg.bind.setPeers(WGConfig{Peers: []WGPeer{{PublicKey: p.NodeKey, DiscoKey: p.DiscoKey}}})
				t.Cleanup(c.attachRDPSwitch(context.Background(), wg, func() *bool {
					reads.Add(1)
					v := state.Load()
					if v < 0 {
						return nil
					}
					enabled := v == 1
					return &enabled
				}))
				return c, wg
			}
			client, x := newNode(a, da, Peer{NodeKey: b, DiscoKey: db.Public(), OS: "windows", Overlay: netip.MustParseAddr("100.64.0.2"), RemoteLoginToPeer: []uint16{3391}})
			caller := Peer{NodeKey: a, DiscoKey: da.Public(), Overlay: netip.MustParseAddr("100.64.0.1"), RemoteLoginFromPeer: []uint16{3391}}
			host, y := newNode(b, db, caller)
			if mode != "direct" {
				x.bind.attach(switchRelay{&fakeRelay{}, a, y.bind})
				y.bind.attach(switchRelay{&fakeRelay{}, b, x.bind})
			}
			if mode != "relay" {
				socket := func(k DiscoPrivateKey) *magicSock {
					ms, err := newMagicSock(k, slog.Default())
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { ms.Close() })
					return ms
				}
				sx, sy := socket(da), socket(db)
				px, py := newFakePaths(), newFakePaths()
				px.set(db.Public(), loopback(sy.LocalPort()))
				py.set(da.Public(), loopback(sx.LocalPort()))
				x.bind.attachDirect(sx, px)
				if mode == "direct" {
					y.bind.attachDirect(sy, py)
				}
			}
			if !client.RDPDisabled(context.Background(), b, 3391) {
				t.Fatal("missing disabled reply")
			}
			if mode == "retry" {
				return
			}
			state.Store(1)
			if client.RDPDisabled(context.Background(), b, 3391) || reads.Load() != 2 {
				t.Fatal("did not read changed switch")
			}
			state.Store(0)
			checkUnknown := func(port uint16, want int32) {
				t.Helper()
				ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
				defer cancel()
				if client.RDPDisabled(ctx, b, port) || reads.Load() != want {
					t.Fatalf("unexpected response or registry access: %d reads", reads.Load())
				}
			}
			checkUnknown(3389, 2)
			y.filter.SetShields(true)
			checkUnknown(3391, 2)
			y.filter.SetShields(false)
			denied := caller
			denied.RemoteLoginFromPeer = []uint16{3389}
			host.setPeers([]Peer{denied})
			checkUnknown(3391, 2)
			host.setPeers([]Peer{caller})
			state.Store(-1)
			checkUnknown(3391, 3)
			y.bind.rdp.Store(nil)
			checkUnknown(3391, 3)
		})
	}
}

func TestRDPSwitchReplyBinding(t *testing.T) {
	s := &rdpSwitchSession{}
	key := rdpTransaction{meshproto.NodeKey{1}, meshproto.DiscoKey{2}, 3389, discoTxID{3}}
	ch := make(chan bool, 1)
	s.pending.Store(key, ch)
	msg := discoMessage{Type: discoRDPReply, RDPPort: key.port, Tx: key.tx}
	s.receive(meshproto.NodeKey{4}, key.disco, msg, true)
	s.receive(key.node, meshproto.DiscoKey{5}, msg, false)
	msg.RDPPort++
	s.receive(key.node, key.disco, msg, false)
	msg.RDPPort--
	msg.Tx[0]++
	s.receive(key.node, key.disco, msg, true)
	if len(ch) != 0 {
		t.Fatal("accepted unrelated reply")
	}
	wire := encodeDiscoMessage(msg)
	for _, bad := range [][]byte{wire[:15], append(wire, 0), append(wire[:15], 2), encodeDiscoMessage(discoMessage{Type: discoRDPQuery})} {
		if _, ok := decodeDiscoMessage(bad); ok {
			t.Fatal("accepted malformed switch packet")
		}
	}
}

type sentRelay struct {
	*fakeRelay
	ch chan []byte
}

func (r sentRelay) Send(_ string, _ meshproto.NodeKey, pkt []byte) error {
	if !isDisco(pkt) { // WireGuard's own handshake shares the relay
		return nil
	}
	select {
	case r.ch <- append([]byte(nil), pkt...):
	default:
	}
	return nil
}

// The registered session itself must answer, with no user agent and no direct
// path, and must stop answering once it ends.
func TestControllerRunServesRDPSwitch(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d, err := NewWGDatapathOnTUN(tuntest.NewChannelTUN().TUN(), &recordingRouting{}, testKey(1), "", logger)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	relay := sentRelay{&fakeRelay{}, make(chan []byte, 16)}
	d.bind.attach(relay)

	caller := testKey(2).Public()
	callerDisco, _ := GenerateDiscoKey()
	f := &fakeCoord{
		reg: &meshpb.RegisterNodeResponse{NodeId: 1, OverlayAddr: "100.64.0.1"},
		netmaps: []*meshpb.NetMap{{Self: &meshpb.Peer{NodeId: 1, NodeKey: testKey(1).Public().String(), OverlayAddr: "100.64.0.1"},
			Peers: []*meshpb.Peer{{NodeId: 2, NodeKey: caller.String(), DiscoKey: callerDisco.Public().String(), OverlayAddr: "100.64.0.2", AllowedIps: []string{"100.64.0.2/32"}, SameOwner: true}}}},
	}
	ctrl := &Controller{Coord: dialFake(t, f), Datapath: d, RelayOnly: true, Logger: logger,
		Params: RegisterParams{AuthKey: "k", NodeKey: testKey(1).Public(), NodePrivate: testKey(1)}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); _ = ctrl.Run(ctx) }()

	deadline := time.Now().Add(5 * time.Second)
	for !ctrl.MembershipReady() {
		if time.Now().After(deadline) {
			t.Fatal("no netmap")
		}
		time.Sleep(5 * time.Millisecond)
	}
	s := d.bind.rdp.Load()
	if s == nil {
		t.Fatal("registered session does not serve switch checks")
	}
	query := discoMessage{Type: discoRDPQuery, Tx: discoTxID{9}, RDPPort: 3389}
	pkt, err := sealDisco(callerDisco, s.key.Public(), query)
	if err != nil {
		t.Fatal(err)
	}
	d.bind.deliver(caller, pkt)
	// Compare with this machine's own setting: known only on Windows.
	if want := rdpconfig.Current(); want != nil {
		select {
		case out := <-relay.ch:
			_, msg, ok := openDisco(callerDisco, out)
			if !ok || msg.Type != discoRDPReply || msg.Tx != query.Tx || msg.RDPPort != 3389 || msg.RDPEnabled != *want {
				t.Fatalf("reply = %+v, ok=%v, want enabled=%v", msg, ok, *want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no reply")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("controller did not stop")
	}
	if d.bind.rdp.Load() != nil {
		t.Fatal("ended session still serves switch checks")
	}
}
