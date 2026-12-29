package mesh

import (
	"context"
	"slices"
	"sync"
	"time"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// A switch check lives only for one registration. It neither advertises a
// service nor opens an OS listener. Keys and routing come from the live map.
type rdpSwitchSession struct {
	ctx      context.Context
	ctrl     *Controller
	wg       *WGDatapath
	key      DiscoPrivateKey
	read     func() *bool
	requests chan rdpRequest
	pending  sync.Map // rdpTransaction -> chan bool
}

type rdpTransaction struct {
	node  meshproto.NodeKey
	disco meshproto.DiscoKey
	port  uint16
	tx    discoTxID
}
type rdpRequest struct {
	rdpTransaction
	relay bool
}

func (c *Controller) attachRDPSwitch(ctx context.Context, wg *WGDatapath, read func() *bool) func() {
	ctx, cancel := context.WithCancel(ctx)
	s := &rdpSwitchSession{ctx: ctx, ctrl: c, wg: wg, key: c.disco, read: read, requests: make(chan rdpRequest, 16)}
	wg.bind.rdp.Store(s)
	go s.serve()
	return func() { wg.bind.rdp.CompareAndSwap(s, nil); cancel() }
}

// Check both directions against the current mesh permissions, including
// delegated ports. A shared or stale discovery key cannot identify a caller.
func (s *rdpSwitchSession) authorized(t rdpTransaction, host bool) bool {
	if s.ctx.Err() != nil || !s.ctrl.Registered() || !s.ctrl.MembershipReady() || t.port == 0 || t.disco.IsZero() || t.node.IsZero() {
		return false
	}
	allowed := false
	for _, p := range s.ctrl.peers() {
		if p.DiscoKey != t.disco {
			continue
		}
		if p.NodeKey != t.node || !p.Overlay.Is4() {
			return false
		}
		owner := p.SameOwner || p.RDPAccessAllowed
		if host {
			allowed = (owner || slices.Contains(p.RemoteLoginFromPeer, t.port)) && s.wg.IncomingTCPAllowed(p.Overlay, t.port)
		} else {
			allowed = p.OS == "windows" && (owner || slices.Contains(p.RemoteLoginToPeer, t.port))
		}
	}
	return allowed
}

// Network receive loops must never wait for a registry read or a caller.
func (s *rdpSwitchSession) receive(node meshproto.NodeKey, disco meshproto.DiscoKey, msg discoMessage, relay bool) {
	t := rdpTransaction{node, disco, msg.RDPPort, msg.Tx}
	if msg.Type == discoRDPReply {
		if v, ok := s.pending.Load(t); ok {
			select {
			case v.(chan bool) <- msg.RDPEnabled:
			default:
			}
		}
		return
	}
	select {
	case s.requests <- rdpRequest{t, relay}:
	default:
	}
}

func (s *rdpSwitchSession) serve() {
	for {
		select {
		case <-s.ctx.Done():
			return
		case req := <-s.requests:
			if !s.authorized(req.rdpTransaction, true) {
				continue
			}
			enabled := s.read()
			if enabled == nil {
				continue
			}
			s.send(req.rdpTransaction, discoMessage{Type: discoRDPReply, RDPEnabled: *enabled}, req.relay)
		}
	}
}

func (s *rdpSwitchSession) send(t rdpTransaction, msg discoMessage, relayOnly bool) {
	if !s.authorized(t, msg.Type == discoRDPReply) {
		return
	}
	msg.Tx = t.tx
	msg.RDPPort = t.port
	b := s.wg.bind
	if !relayOnly {
		// Never send a reply to an arbitrary UDP source. Use a validated path.
		ms, addr, dk, ok := b.directTarget(&meshEndpoint{b: b, key: t.node})
		if ok && dk == t.disco && ms.disco == s.key && ms.sendDisco(addr, dk, msg) == nil {
			return
		}
	}
	b.dmu.Lock()
	client, relay, disco := b.client, b.relayOf[t.node], b.discoOf[t.node]
	b.dmu.Unlock()
	if client == nil || disco != t.disco {
		return
	}
	if pkt, err := sealDisco(s.key, t.disco, msg); err == nil {
		_ = client.Send(relay, t.node, pkt)
	}
}

// RDPDisabled blocks Office login only on a matching, current, explicit off.
// Old peers, timeouts and a reconnect leave normal RDP authentication intact.
func (c *Controller) RDPDisabled(ctx context.Context, node meshproto.NodeKey, port uint16) bool {
	wg, ok := c.Datapath.(*WGDatapath)
	if !ok || wg.bind == nil || ctx.Err() != nil {
		return false
	}
	s := wg.bind.rdp.Load()
	if s == nil || s.ctrl != c {
		return false
	}
	tx, err := newDiscoTxID()
	if err != nil {
		return false
	}
	t := rdpTransaction{node: node, port: port, tx: tx}
	for _, p := range c.peers() {
		if p.NodeKey == node {
			t.disco = p.DiscoKey
			break
		}
	}
	if !s.authorized(t, false) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	result := make(chan bool, 1)
	s.pending.Store(t, result)
	defer s.pending.Delete(t)
	query := discoMessage{Type: discoRDPQuery}
	s.send(t, query, false)
	retry := time.NewTimer(350 * time.Millisecond)
	defer retry.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-s.ctx.Done():
			return false
		case <-retry.C:
			s.send(t, query, true)
		case enabled := <-result:
			return !enabled && ctx.Err() == nil && s.authorized(t, false)
		}
	}
}
