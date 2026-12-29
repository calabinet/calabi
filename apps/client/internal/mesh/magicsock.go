package mesh

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/hostnet"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
	"github.com/calabinet/calabi/pkg/mesh-proto/stun"
)

// magicSock is the node's direct-path UDP socket plus its DISCO identity — the
// heart of hole punching. ONE dual-stack ephemeral port carries all
// three protocols, which is what makes a punched path usable: the NAT binding a
// STUN/DISCO probe opens is the same binding WireGuard data then flows through.
// The read loop demultiplexes them — STUN responses to the reflexive probe,
// DISCO to the probe engine, everything else to the WireGuard bind.
type magicSock struct {
	connMu sync.RWMutex
	conn   *net.UDPConn
	port   uint16
	disco  DiscoPrivateKey // authenticates the DISCO exchange (never the traffic key)
	logger *slog.Logger

	// Accounting (see dpstats.go). rx counts EVERY datagram read off this
	// socket — WireGuard, DISCO and STUN alike — because its job is to be
	// comparable with what the far side says it sent. bufs is what the kernel
	// gave us for buffers; a small rx buffer drops packets before this counter
	// ever sees them, which is exactly why it is reported next to them.
	rxPackets atomic.Uint64
	rxBytes   atomic.Uint64
	txPackets atomic.Uint64
	txBytes   atomic.Uint64
	txErrors  atomic.Uint64
	bufs      sockBufSizes

	mu              sync.Mutex
	closed          bool
	stunWait        map[stun.TxID]chan netip.AddrPort // in-flight reflexive probes
	advertised      []netip.AddrPort                  // latest reported local+reflexive endpoints (public first)
	lastReflexive   netip.AddrPort                    // most recent STUN-confirmed public endpoint for this socket
	lastReflexiveAt time.Time
	stunFailStreak  int
	onPong          func(peer meshproto.DiscoKey, tx discoTxID, from netip.AddrPort)
	onPing          func(peer meshproto.DiscoKey, from netip.AddrPort)
	pongQueue       func(meshproto.DiscoKey, discoTxID, netip.AddrPort)
	// onSrc is told the source address of every authenticated DISCO packet, so the
	// bind can attribute later WireGuard packets from that address to the peer.
	onSrc func(peer meshproto.DiscoKey, from netip.AddrPort)
	onRDP func(meshproto.DiscoKey, discoMessage)
	// onWG receives inbound WireGuard packets (the bind's direct-path inbox). nil
	// until the bind attaches — before that, direct WG packets are dropped and the
	// relay carries everything.
	onWG func(from netip.AddrPort, pkt []byte)
}

// stunProbeTimeout bounds one reflexive-address lookup; the periodic endpoint
// report retries, so a single lost STUN exchange isn't fatal.
const (
	stunProbeTimeout        = 2 * time.Second
	stunFallbackMaxFailures = 2
	stunFallbackMaxAge      = 5 * time.Minute
)

// newMagicSock opens the direct-path UDP socket and starts its receive loop. The
// port is ephemeral and stable for the session; Endpoints() advertises it, and
// both the probe engine and the WireGuard transport reuse this exact socket, so a
// peer that reaches the advertised address hits our DISCO handler and its data
// lands in the same NAT binding.
func newMagicSock(disco DiscoPrivateKey, logger *slog.Logger) (*magicSock, error) {
	// Through hostnet: this socket carries the tunnel, so on a phone it must be
	// kept out of the tunnel it carries.
	pc, err := hostnet.ListenConfig().ListenPacket(context.Background(), "udp", ":0") // dual-stack, ephemeral
	if err != nil {
		return nil, fmt.Errorf("mesh: open direct-path socket: %w", err)
	}
	conn, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return nil, fmt.Errorf("mesh: direct-path socket type %T", pc)
	}
	la, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		_ = conn.Close()
		return nil, fmt.Errorf("mesh: direct-path socket local addr type %T", conn.LocalAddr())
	}
	m := &magicSock{conn: conn, port: uint16(la.Port), disco: disco, logger: logger,
		stunWait: make(map[stun.TxID]chan netip.AddrPort)}
	// Before the read loop starts: a userspace datapath lives or dies by how much
	// the kernel will hold for it while the reader is descheduled (sockbuf.go).
	m.bufs = tuneSocketBuffers(conn, logger)
	go m.readLoop()
	return m, nil
}

func (m *magicSock) activeConn() *net.UDPConn {
	m.connMu.RLock()
	conn := m.conn
	m.connMu.RUnlock()
	return conn
}

// readLoop demultiplexes inbound datagrams on the shared UDP port: STUN responses
// go to the pending reflexive probe, DISCO probes to the hole-punching handler,
// and WireGuard packets to the bind (a peer that punched through to us). Anything
// else is dropped — the port is public, so unsolicited junk arrives.
func (m *magicSock) readLoop() {
	m.readLoopConn(m.activeConn())
}

func (m *magicSock) readLoopConn(conn *net.UDPConn) {
	if conn == nil {
		return
	}
	buf := make([]byte, 1500)
	for {
		n, fromUDP, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			return // socket closed
		}
		pkt := buf[:n]
		m.rxPackets.Add(1)
		m.rxBytes.Add(uint64(n))
		from := netip.AddrPortFrom(fromUDP.Addr().Unmap(), fromUDP.Port())
		switch {
		case stun.IsSTUN(pkt):
			m.deliverSTUN(pkt)
		case isDisco(pkt):
			m.handleDisco(pkt, from)
		case looksLikeWireGuard(pkt):
			m.deliverWG(from, pkt)
		}
	}
}

// looksLikeWireGuard is the cheap shape check that keeps stray datagrams out of
// the WireGuard receive queue: every WireGuard message starts with a type byte
// (1..4) followed by three reserved zero bytes. It is a filter, not
// authentication — WireGuard itself decides what is genuine.
func looksLikeWireGuard(pkt []byte) bool {
	return len(pkt) >= 4 && pkt[0] >= 1 && pkt[0] <= 4 && pkt[1] == 0 && pkt[2] == 0 && pkt[3] == 0
}

// deliverWG hands an inbound WireGuard packet to the bind. The buffer is reused
// by the read loop, so the handler must copy what it keeps.
func (m *magicSock) deliverWG(from netip.AddrPort, pkt []byte) {
	m.mu.Lock()
	h := m.onWG
	m.mu.Unlock()
	if h != nil {
		h(from, pkt)
	}
}

// handleDisco answers a peer's DISCO ping (so we're reachable at whatever path it
// probed) and routes an authenticated pong to the prober. A packet that fails the
// box (forged / not for us) is dropped by openDisco.
func (m *magicSock) handleDisco(pkt []byte, from netip.AddrPort) {
	sender, msg, ok := openDisco(m.disco, pkt)
	if !ok {
		return
	}
	if msg.Type == discoRDPQuery || msg.Type == discoRDPReply {
		// A status query must never change a peer's direct path.
		m.mu.Lock()
		handle := m.onRDP
		m.mu.Unlock()
		if handle != nil {
			handle(sender, msg)
		}
		return
	}
	if m.logger != nil {
		kind := "ping"
		if msg.Type == discoPong {
			kind = "pong"
		}
		m.logger.Debug("mesh disco recv", "kind", kind, "from", from.String())
	}
	// Authenticated: remember where this peer reaches us from. Its WireGuard
	// traffic shares this socket, so it will arrive from the same address.
	m.mu.Lock()
	src := m.onSrc
	m.mu.Unlock()
	if src != nil {
		src(sender, from)
	}
	switch msg.Type {
	case discoPing:
		m.mu.Lock()
		requested := m.onPing
		queue := m.pongQueue
		m.mu.Unlock()
		if requested != nil {
			requested(sender, from)
		}
		// Reply with a pong echoing the tx and reporting where we saw the ping —
		// this both confirms the path and tells the pinger its per-peer reflexive
		// address. Send it straight back to the source.
		if queue != nil {
			queue(sender, msg.Tx, from)
		} else {
			_ = m.sendDisco(from, sender, discoMessage{Type: discoPong, Tx: msg.Tx, Src: from})
		}
	case discoPong:
		m.mu.Lock()
		h := m.onPong
		m.mu.Unlock()
		if h != nil {
			h(sender, msg.Tx, from)
		}
	}
}

// setPongHandler registers the callback invoked for each authenticated pong.
func (m *magicSock) setPongHandler(h func(meshproto.DiscoKey, discoTxID, netip.AddrPort)) {
	m.mu.Lock()
	m.onPong = h
	m.mu.Unlock()
}

func (m *magicSock) setPingHandler(h func(meshproto.DiscoKey, netip.AddrPort)) {
	m.mu.Lock()
	m.onPing = h
	m.mu.Unlock()
}

// SetAdvertisedEndpoints caches the node's latest candidate endpoints so
// relay-borne CallMeMaybe frames can include them without blocking on STUN or
// interface enumeration. Public endpoints are reserved first so many virtual
// private adapters cannot truncate them past callMeMaybeMaxEndpoints, while up
// to probePrivateBeforePublicLimit private endpoints are emitted first so
// same-LAN peers try direct LAN paths before hairpinned public endpoints.
func (m *magicSock) SetAdvertisedEndpoints(eps []netip.AddrPort) {
	public := make([]netip.AddrPort, 0, len(eps))
	private := make([]netip.AddrPort, 0, len(eps))
	seen := make(map[netip.AddrPort]bool, len(eps))
	for _, ep := range eps {
		if !ep.IsValid() || ep.Port() == 0 {
			continue
		}
		ep = netip.AddrPortFrom(ep.Addr().Unmap(), ep.Port())
		if seen[ep] {
			continue
		}
		seen[ep] = true
		if !ep.Addr().IsPrivate() {
			public = append(public, ep)
		} else {
			private = append(private, ep)
		}
	}
	if len(public) > callMeMaybeMaxEndpoints {
		public = public[:callMeMaybeMaxEndpoints]
	}
	maxPriv := callMeMaybeMaxEndpoints - len(public)
	if len(private) > maxPriv {
		private = private[:maxPriv]
	}
	frontPriv := min(len(private), probePrivateBeforePublicLimit)
	ordered := make([]netip.AddrPort, 0, len(public)+len(private))
	ordered = append(ordered, private[:frontPriv]...)
	ordered = append(ordered, public...)
	ordered = append(ordered, private[frontPriv:]...)
	m.mu.Lock()
	m.advertised = ordered
	m.mu.Unlock()
}

// AdvertisedEndpoints returns a copy of the node's most recently cached
// candidate endpoints.
func (m *magicSock) AdvertisedEndpoints() []netip.AddrPort {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.advertised) == 0 {
		return nil
	}
	return append([]netip.AddrPort(nil), m.advertised...)
}

func (m *magicSock) setPongQueue(h func(meshproto.DiscoKey, discoTxID, netip.AddrPort)) {
	m.mu.Lock()
	m.pongQueue = h
	m.mu.Unlock()
}

// setSourceHandler registers the callback told where each peer's DISCO traffic
// arrives from.
func (m *magicSock) setSourceHandler(h func(meshproto.DiscoKey, netip.AddrPort)) {
	m.mu.Lock()
	m.onSrc = h
	m.mu.Unlock()
}

// setWGHandler registers the bind's inbox for inbound WireGuard packets.
func (m *magicSock) setWGHandler(h func(netip.AddrPort, []byte)) {
	m.mu.Lock()
	m.onWG = h
	m.mu.Unlock()
}

// RememberReflexive caches a freshly STUN-confirmed public endpoint for the
// current UDP socket so a single transient STUN timeout does not wipe it out.
func (m *magicSock) RememberReflexive(ap netip.AddrPort, now time.Time) {
	if !ap.IsValid() || ap.Port() == 0 {
		return
	}
	ap = netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
	m.mu.Lock()
	m.lastReflexive = ap
	m.lastReflexiveAt = now
	m.stunFailStreak = 0
	m.mu.Unlock()
}

// FallbackReflexive returns the last STUN-confirmed public endpoint for the
// current UDP socket when a transient STUN lookup fails, up to
// stunFallbackMaxFailures consecutive misses and stunFallbackMaxAge.
func (m *magicSock) FallbackReflexive(now time.Time) (netip.AddrPort, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stunFailStreak++
	if !m.lastReflexive.IsValid() || m.stunFailStreak > stunFallbackMaxFailures {
		return netip.AddrPort{}, false
	}
	if !m.lastReflexiveAt.IsZero() && now.Sub(m.lastReflexiveAt) > stunFallbackMaxAge {
		return netip.AddrPort{}, false
	}
	return m.lastReflexive, true
}

// ClearReflexive drops the cached STUN reflexive endpoint (e.g. after a wake,
// network change, or UDP socket rebind when the old NAT mapping is invalid).
func (m *magicSock) ClearReflexive() {
	m.mu.Lock()
	m.lastReflexive = netip.AddrPort{}
	m.lastReflexiveAt = time.Time{}
	m.stunFailStreak = 0
	m.mu.Unlock()
}

// LastReflexive returns the most recently STUN-confirmed reflexive endpoint
// for the current socket, or the zero AddrPort if none has been observed yet.
func (m *magicSock) LastReflexive() netip.AddrPort {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastReflexive
}

// Rebind opens a fresh ephemeral UDP socket and swaps it in atomically,
// retiring the old socket once the new read loop is running. Used to break out
// of stale router/proxy conntrack entries or per-port NAT/CGNAT blackholes.
func (m *magicSock) Rebind() (oldPort, newPort uint16, err error) {
	pc, err := hostnet.ListenConfig().ListenPacket(context.Background(), "udp", ":0")
	if err != nil {
		return 0, 0, fmt.Errorf("mesh: rebind direct-path socket: %w", err)
	}
	newConn, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return 0, 0, fmt.Errorf("mesh: direct-path socket type %T", pc)
	}
	la, ok := newConn.LocalAddr().(*net.UDPAddr)
	if !ok {
		_ = newConn.Close()
		return 0, 0, fmt.Errorf("mesh: direct-path socket local addr type %T", newConn.LocalAddr())
	}
	newPort = uint16(la.Port)
	bufs := tuneSocketBuffers(newConn, m.logger)

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = newConn.Close()
		return 0, 0, net.ErrClosed
	}
	m.connMu.Lock()
	oldConn := m.conn
	oldPort = m.port
	m.conn = newConn
	m.port = newPort
	m.connMu.Unlock()
	m.bufs = bufs
	m.advertised = nil
	m.lastReflexive = netip.AddrPort{}
	m.lastReflexiveAt = time.Time{}
	m.stunFailStreak = 0
	m.mu.Unlock()

	go m.readLoopConn(newConn)
	if oldConn != nil {
		_ = oldConn.Close()
	}
	return oldPort, newPort, nil
}

// WriteTo sends one datagram on the direct socket. WireGuard data is the payoff
// of hole punching (no relay hop), but DISCO and STUN go through here too — the
// counters have to match what the far side reads off its socket, and its read
// loop cannot tell probes from data before counting them. Errors (a closed
// socket, an unreachable network) are the bind's signal to fall back.
func (m *magicSock) WriteTo(pkt []byte, to netip.AddrPort) error {
	conn := m.activeConn()
	if conn == nil {
		m.txErrors.Add(1)
		return net.ErrClosed
	}
	n, err := conn.WriteToUDPAddrPort(pkt, to)
	if err != nil {
		m.txErrors.Add(1)
		return err
	}
	m.txPackets.Add(1)
	m.txBytes.Add(uint64(n))
	return nil
}

// stats fills in this socket's half of DatapathStats.
func (m *magicSock) stats(st *DatapathStats) {
	m.mu.Lock()
	bufs := m.bufs
	m.mu.Unlock()
	st.SockRxPackets = m.rxPackets.Load()
	st.SockRxBytes = m.rxBytes.Load()
	st.SockTxPackets = m.txPackets.Load()
	st.SockTxBytes = m.txBytes.Load()
	st.SockTxErrors = m.txErrors.Load()
	st.SockRxBufBytes = bufs.Read
	st.SockTxBufBytes = bufs.Write
}

// sendDisco seals a DISCO message to peerDisco and writes it to `to`.
func (m *magicSock) sendDisco(to netip.AddrPort, peerDisco meshproto.DiscoKey, msg discoMessage) error {
	pkt, err := sealDisco(m.disco, peerDisco, msg)
	if err != nil {
		return err
	}
	return m.WriteTo(pkt, to)
}

// SendPing sends a DISCO ping to a peer's candidate endpoint and returns the tx
// id so the caller can match the pong that validates the path.
func (m *magicSock) SendPing(peerDisco meshproto.DiscoKey, ep netip.AddrPort) (discoTxID, error) {
	tx, err := newDiscoTxID()
	if err != nil {
		return discoTxID{}, err
	}
	return tx, m.sendDisco(ep, peerDisco, discoMessage{Type: discoPing, Tx: tx})
}

// deliverSTUN routes a STUN response to the probe waiting on its transaction id.
func (m *magicSock) deliverSTUN(pkt []byte) {
	tx := stun.TxOf(pkt)
	m.mu.Lock()
	ch := m.stunWait[tx]
	m.mu.Unlock()
	if ch == nil {
		return
	}
	if ap, ok := stun.ParseBindingResponse(pkt, tx); ok {
		select {
		case ch <- ap:
		default:
		}
	}
}

// Reflexive asks a relay's STUN endpoint for the public address it sees this
// socket at — the node's NAT-mapped endpoint, which peers use to reach it across
// NATs. It retransmits until stunProbeTimeout (UDP loses packets) and
// returns the reflexive address or an error. The result shares the socket's port,
// so the advertised endpoint is exactly where our DISCO/WG handler listens.
func (m *magicSock) Reflexive(ctx context.Context, stunServer netip.AddrPort) (netip.AddrPort, error) {
	tx, err := stun.NewTxID()
	if err != nil {
		return netip.AddrPort{}, err
	}
	ch := make(chan netip.AddrPort, 1)
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return netip.AddrPort{}, net.ErrClosed
	}
	m.stunWait[tx] = ch
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.stunWait, tx)
		m.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(ctx, stunProbeTimeout)
	defer cancel()
	req := stun.BindingRequest(tx)
	retransmit := time.NewTicker(300 * time.Millisecond)
	defer retransmit.Stop()
	for {
		if err := m.WriteTo(req, stunServer); err != nil {
			return netip.AddrPort{}, fmt.Errorf("mesh: send STUN to %s: %w", stunServer, err)
		}
		select {
		case <-ctx.Done():
			return netip.AddrPort{}, ctx.Err()
		case ap := <-ch:
			return ap, nil
		case <-retransmit.C:
		}
	}
}

// LocalPort is the UDP port the socket is bound to (the port advertised in every
// candidate endpoint).
func (m *magicSock) LocalPort() uint16 {
	m.connMu.RLock()
	port := m.port
	m.connMu.RUnlock()
	return port
}

// Endpoints returns the node's candidate direct endpoints: each usable local
// interface address paired with the socket's port. Best-effort — a discovery
// error yields no endpoints, leaving the node reachable via the relay.
func (m *magicSock) Endpoints() []netip.AddrPort {
	eps, err := localEndpoints(m.LocalPort())
	if err != nil {
		if m.logger != nil {
			m.logger.Warn("mesh: enumerate local endpoints failed", "err", err)
		}
		return nil
	}
	return eps
}

// Close releases the UDP socket. Idempotent.
func (m *magicSock) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.connMu.Lock()
	conn := m.conn
	m.conn = nil
	m.connMu.Unlock()
	m.mu.Unlock()
	if conn == nil {
		return nil
	}
	return conn.Close()
}
