package mesh

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// DefaultMTU is a conservative tunnel MTU that leaves room for the WireGuard +
// relay framing overhead over most paths. 1280 inner bytes become ~1340 on the
// wire (WireGuard header + tag + UDP + IPv4), which clears PPPoE and most
// tunnels.
//
// It is a DEFAULT rather than a constant because "most paths" is not "this
// path": a link whose real MTU sits below that black-holes every full-size
// packet while small ones sail through — pings fine, transfers dead — and the
// only way to confirm that diagnosis is to try a lower value. Until this was
// overridable, testing the hypothesis meant recompiling the client.
const DefaultMTU = 1280

// MTU bounds.
//
// The floor is NOT 1280. It was, briefly, and that was a mistake worth naming:
// 1280 is also DefaultMTU, so the override could only ever raise the MTU —
// while the entire reason it exists is to LOWER it and see whether a path stops
// black-holing full-size packets. An escape hatch that cannot do the one thing
// it was built for is worse than none, because it looks like it works.
//
// 1280 is IPv6's minimum link MTU, and it does not apply here: this overlay is
// IPv4-only (100.64.0.0/10, the alias pool, and the router's NETMAP rules all
// are), so nothing on the tun needs an IPv6-legal MTU. 576 is IPv4's guaranteed
// reassembly size — small enough to clear anything, large enough that the
// validation still catches a typo. The ceiling is plain Ethernet: above it the
// outer UDP datagram fragments and the point of a conservative inner MTU is lost.
const (
	MinMTU = 576
	MaxMTU = 1500
)

// ValidMTU reports whether n is a usable tun MTU. Callers differ in what they do
// with a no: a value typed on the command line should fail loudly, a value found
// in a config file must not take the whole mesh session down with it (one bad
// field killing every other route is a worse outcome than one ignored field).
func ValidMTU(n int) bool { return n >= MinMTU && n <= MaxMTU }

// tunName is the requested mesh interface name; it is platform-specific because
// macOS only accepts "utun"/"utunN" (see tunname_*.go). The OS may still adjust
// it — the authoritative name comes from tunDev.Name().

// meshOverlayCIDR is the overlay CGNAT range (100.64.0.0/10, matching calabi-coord
// IPAM). configureLink routes it at the tun so overlay traffic enters WireGuard.
const meshOverlayCIDR = "100.64.0.0/10"

// errLinkConfigManual is returned by configureLink on platforms where the tun
// address/route step isn't automated yet; SetConfig degrades it to a warning
// (the WG device is already up) so the operator can configure the link by hand.
var errLinkConfigManual = errors.New("mesh: automatic tun link configuration is not supported on this platform")

// WGDatapath is the REAL Datapath: a wireguard-go device on a tun interface whose
// transport is meshBind — the relay, upgraded to a direct UDP path
// per peer wherever hole punching finds one. It requires a tun device and
// elevated privileges (wintun.dll on Windows), so it can only run on a real
// machine — NOT in CI.
//
// ⚠ COMPILE-VERIFIED ONLY. Written against wireguard-go's real API; the runtime
// packet path + the OS-level tun address/route step (see SetConfig TODO) need a
// two-machine ping-over-DERP run to validate.
type WGDatapath struct {
	priv   PrivateKey
	self   meshproto.NodeKey
	ifname string
	tun    tun.Device
	// ftun is the same device wrapped in the inbound access-rule filter — the
	// thing actually handed to WireGuard. Held separately only so Snapshot can
	// read its drop counter; everything else goes through dev.
	ftun   *filteredTUN
	dev    *device.Device
	bind   *meshBind
	relays *relayPool
	// relayMeter is the client's self-limit on relayed traffic: the bind charges
	// it, the tun reader waits on it, SetConfig re-rates it from each netmap.
	// Held here because all three need the same one (relayrate.go).
	relayMeter *relayMeter
	// filter drops inbound packets the meshnet's access rules don't allow.
	// Installed on the tun; updated from every netmap.
	filter *PacketFilter
	uapi   net.Listener // WireGuard UAPI socket (for `wg show`); nil off Linux
	// routing points the host's addresses and routes at the tun: this process's
	// own OS calls on a desktop, the platform's VPN API on a phone.
	routing Routing
	logger  *slog.Logger

	// curOverlay is the address last applied to the tun link, so SetConfig only
	// (re)runs the OS address/route step when the node's overlay IP changes.
	// Guarded by statMu (written on SetConfig's goroutine, read by Snapshot).
	statMu     sync.Mutex
	curOverlay netip.Addr
	// curAliases is the stand-in mapping the coordinator published for THIS
	// node's subnet routes, reported by Snapshot. Same guard, same reason.
	// curUnaliased / aliasBudget / aliasUsed are the other half of that report:
	// what could NOT be aliased, and the org's budget picture that explains it.
	curAliases   []SubnetAlias
	curUnaliased []SubnetAlias
	aliasBudget  int
	aliasUsed    int
	// curPublished are this node's own routes the coordinator currently routes to
	// it; netmapSeen is whether any netmap has been applied, without which an
	// empty curPublished means "not told yet" rather than "nothing approved".
	curPublished []netip.Prefix
	netmapSeen   bool

	// lastPeerConf is the canonical UAPI peer string last written to the device.
	// SetConfig compares against it and skips the write — and its replace_peers
	// reset — when a netmap re-push carries an identical peer set. That is MOST
	// pushes: the coordinator re-sends each node's netmap on a 15-min grant-refresh
	// timer and on every endpoint/home report (several times a minute), and none of
	// those change the peers. SetConfig goroutine only.
	lastPeerConf       string
	peerConfigMu       sync.Mutex
	routeConfigMu      sync.Mutex
	configGeneration   atomic.Uint64
	knownPeers         map[meshproto.NodeKey]bool
	keepaliveOverrides map[meshproto.NodeKey]time.Duration
	repairDesired      *WGConfig
	repairNeeded       bool
	repairRunning      bool
	repairStop         chan struct{}
	repairWG           sync.WaitGroup
	configClosed       bool

	// curSubnets are the subnet-router prefixes this datapath currently has an OS
	// route installed for. Every apply diffs the netmap's selection against it
	// (diffSubnetRoutes) so a CIDR a peer STOPPED advertising loses its route
	// instead of blackholing traffic to it. Guarded by routeConfigMu.
	curSubnets []netip.Prefix

	// curDroppedFP fingerprints the local-wins drops last logged. The netmap is
	// re-pushed several times a minute (grant refresh, endpoint reports), and
	// none of those pushes change this — logging per apply turned one standing
	// fact into an endless WARN stream, which is how a log stops being read.
	// Guarded by routeConfigMu.
	curDroppedFP string

	// Exit-node state, all touched only on SetConfig's goroutine.
	// bypassHosts are the control-plane endpoints (coord + relay, host:port) that
	// MUST keep flowing over the physical link when a full-tunnel exit node is
	// selected — otherwise WireGuard's own transport to the relay would loop back
	// into the tun. curExit is the exit peer whose split-default routes are
	// currently installed; exitCleanup removes them.
	bypassHosts []string
	curExit     meshproto.NodeKey
	exitCleanup func()
	// exitPinnedNames / exitPinned are what the installed exit routes keep on the
	// physical link, as named (host:port) and as resolved. A relay that appears
	// later — a peer homed somewhere new, a relay added to the map — is pinned
	// before anything dials it (widenExitBypass).
	exitPinnedNames map[string]bool
	exitPinned      map[netip.Addr]bool
}

// SetExitBypassHosts records the control-plane endpoints (coord + relay,
// host:port) to pin to the physical link while an exit node carries the default
// route. Call once before the datapath runs, from the layer that knows both
// addresses (the daemon / `mesh up`). No-op for nodes that never use an exit node.
func (d *WGDatapath) SetExitBypassHosts(hosts []string) {
	d.bypassHosts = hosts
}

func (d *WGDatapath) setAliasReport(cfg WGConfig) {
	d.statMu.Lock()
	d.curAliases = append([]SubnetAlias(nil), cfg.SubnetAliases...)
	d.curUnaliased = append([]SubnetAlias(nil), cfg.UnaliasedRoutes...)
	d.aliasBudget, d.aliasUsed = cfg.AliasBudgetAddrs, cfg.AliasUsedAddrs
	d.statMu.Unlock()
}

func (d *WGDatapath) aliasReport() (aliases, unaliased []SubnetAlias, budget, used int) {
	d.statMu.Lock()
	defer d.statMu.Unlock()
	return append([]SubnetAlias(nil), d.curAliases...),
		append([]SubnetAlias(nil), d.curUnaliased...), d.aliasBudget, d.aliasUsed
}

func (d *WGDatapath) setPublishedReport(cfg WGConfig) {
	d.statMu.Lock()
	d.curPublished = append([]netip.Prefix(nil), cfg.PublishedRoutes...)
	d.netmapSeen = true
	d.statMu.Unlock()
}

func (d *WGDatapath) publishedReport() (published []netip.Prefix, seen bool) {
	d.statMu.Lock()
	defer d.statMu.Unlock()
	return append([]netip.Prefix(nil), d.curPublished...), d.netmapSeen
}

func (d *WGDatapath) setOverlay(a netip.Addr) {
	d.statMu.Lock()
	d.curOverlay = a
	d.statMu.Unlock()
}

func (d *WGDatapath) overlay() netip.Addr {
	d.statMu.Lock()
	defer d.statMu.Unlock()
	return d.curOverlay
}

// Snapshot reports the datapath's live state (overlay + per-peer WireGuard
// stats) for `calabi mesh status` and the :7400 console. Safe to call from any
// goroutine.
func (d *WGDatapath) Snapshot() Status {
	st := Status{Relay: d.relays.Home()}
	// The leg to this node's OWN home relay — where peers send to reach it. The
	// console shows it beside the address: a home 190ms away while the org's own
	// relay answers in 5 is the whole story of a slow inbound path, and neither
	// number was on the page.
	st.RelayRTTMicros = d.bind.relayRTT(st.Relay)
	st.SubnetAliases, st.UnaliasedRoutes, st.AliasBudgetAddrs, st.AliasUsedAddrs = d.aliasReport()
	st.PublishedRoutes, st.NetMapSeen = d.publishedReport()
	if o := d.overlay(); o.IsValid() {
		st.Overlay = o.String()
	}
	if dump, err := d.dev.IpcGet(); err == nil {
		st.Peers = parseUAPI(dump)
		d.annotatePaths(st.Peers)
		sortPeersByOverlay(st.Peers)
	}
	// Per-peer rx/tx above is WireGuard's own accounting of what it encrypted and
	// decrypted. The datapath counters are the layer BELOW that — what reached
	// the socket, what our queue discarded, what the filter refused — which is
	// where the difference between "the network lost it" and "we lost it" lives.
	d.bind.stats(&st.Datapath)
	if d.ftun != nil {
		d.ftun.stats(&st.Datapath)
	}
	return st
}

// ConfigureReceiveSimulation is a bounded local diagnostic, disabled by default.
// Delay serializes receive processing (a low-throughput link), not a fixed RTT.
func (d *WGDatapath) ConfigureReceiveSimulation(delayMs, dropEvery uint32) {
	if delayMs > 100 {
		delayMs = 100
	}
	if dropEvery < 2 {
		dropEvery = 0
	}
	d.bind.simulatedDelayMs.Store(delayMs)
	d.bind.simulatedDropEvery.Store(dropEvery)
}

// sortPeersByOverlay puts the peer list in a STABLE, human-readable order:
// ascending overlay IP (100.64.0.4 before 100.64.0.5). WireGuard's IpcGet dumps
// peers in an internal order that reshuffles — especially right after a
// replace_peers re-add — which made the console's peer table jump around on
// every poll. A peer with no overlay address (shouldn't happen) sorts last, by
// node key, so the order is always total and deterministic.
func sortPeersByOverlay(peers []PeerStatus) {
	overlayPfx := netip.MustParsePrefix(meshOverlayCIDR)
	overlayOf := func(p PeerStatus) (netip.Addr, bool) {
		for _, s := range p.AllowedIPs {
			if px, err := netip.ParsePrefix(s); err == nil && overlayPfx.Contains(px.Addr()) {
				return px.Addr(), true
			}
		}
		return netip.Addr{}, false
	}
	sort.SliceStable(peers, func(i, j int) bool {
		ai, aok := overlayOf(peers[i])
		aj, bok := overlayOf(peers[j])
		switch {
		case aok && bok && ai != aj:
			return ai.Less(aj)
		case aok != bok:
			return aok // a peer with an overlay IP sorts before one without
		default:
			return peers[i].PublicKey < peers[j].PublicKey
		}
	})
}

// annotatePaths fills in each peer's live transport — the direct endpoint hole
// punching found, or the relay. Purely reported state: it re-reads exactly what
// the bind's Send would choose right now.
func (d *WGDatapath) annotatePaths(peers []PeerStatus) {
	d.bind.annotate(peers, d.relays.Home())
}

// The Controller finds this datapath by the directTransport interface, so a
// signature drift would silently leave every session relay-only — fail the build
// instead.
var _ directTransport = (*WGDatapath)(nil)

// attachDirect wires the hole-punching transport (the shared DISCO/WireGuard UDP
// socket + the prober that validates paths over it) into the running datapath.
// The control-plane loop owns both — they exist only once a session is up — so
// this is a seam, not a constructor argument: a datapath with nothing attached is
// exactly the relay-only datapath that shipped.
func (d *WGDatapath) attachDirect(ms *magicSock, paths pathFinder) {
	if p, ok := paths.(*discoProber); ok && d.ftun != nil {
		d.ftun.probes.Store(p.scheduler)
	}
	d.bind.attachDirect(ms, paths)
	d.logger.Info("mesh direct transport attached (hole punching active)", "port", ms.LocalPort())
}

// detachDirect drops the direct transport again (the socket is closing with the
// control-plane session); traffic returns to the relay.
func (d *WGDatapath) detachDirect() {
	if d.ftun != nil {
		d.ftun.probes.Store(nil)
	}
	d.bind.detachDirect()
}

// NewWGDatapath brings up the tun + WireGuard device + relay transport. relayAddr
// is the relay endpoint (host:port) this node uses as its DERP home. mtu is the
// tun MTU; 0 means DefaultMTU.
func NewWGDatapath(priv PrivateKey, relayAddr string, mtu int, logger *slog.Logger) (*WGDatapath, error) {
	// On Windows, stage + pre-load the bundled wintun.dll so CreateTUN finds the
	// driver without the user having to place the DLL by hand. Best-effort: no-op
	// off Windows, and a failure falls back to a system-installed wintun.dll.
	if err := ensureWintun(logger); err != nil {
		return nil, err
	}
	if mtu <= 0 {
		mtu = DefaultMTU
	}
	tunDev, err := tun.CreateTUN(tunName, mtu)
	if err != nil {
		return nil, fmt.Errorf("mesh: create tun (needs privileges / wintun): %w", err)
	}
	return newWGDatapath(tunDev, nil, priv, relayAddr, logger)
}

// NewWGDatapathOnTUN brings the datapath up on a tun device the platform already
// opened, with the platform also owning the routes: a phone app may neither
// create a tun nor touch the routing table, and gets both from its VPN API.
// The datapath takes ownership
// of tunDev: it is closed if bring-up fails, and by Close.
func NewWGDatapathOnTUN(tunDev tun.Device, routing Routing, priv PrivateKey, relayAddr string, logger *slog.Logger) (*WGDatapath, error) {
	if routing == nil {
		_ = tunDev.Close()
		return nil, errors.New("mesh: NewWGDatapathOnTUN needs the platform's Routing")
	}
	return newWGDatapath(tunDev, routing, priv, relayAddr, logger)
}

// newWGDatapath is the bring-up both constructors share. A nil routing means this
// process edits the OS routing table itself (osRouting).
func newWGDatapath(tunDev tun.Device, routing Routing, priv PrivateKey, relayAddr string, logger *slog.Logger) (*WGDatapath, error) {
	self := priv.Public()

	// The OS may adjust the requested name; the authoritative one drives the
	// address/route step in SetConfig.
	ifname, err := tunDev.Name()
	if err != nil {
		_ = tunDev.Close()
		return nil, fmt.Errorf("mesh: tun name: %w", err)
	}

	// One meter shared by the two halves of relay rate limiting: the bind
	// charges what it sends over the relay, the tun reader pays before its next
	// read. Created unconditionally and idle until a coordinator sends an
	// allowance (relayrate.go).
	meter := &relayMeter{}
	bind := newMeshBind(self, meter, logger)
	// The relay pool starts as the single bootstrap link this node was configured
	// with; once the netmap arrives it also links to the relays its peers are homed
	// at. Every link feeds the same inbound queue.
	relays := newRelayPool(self, [meshproto.KeyLen]byte(priv), func(src meshproto.NodeKey, ct []byte) {
		bind.deliver(src, ct)
	}, logger)
	// What WireGuard sent while no link was up goes out on the first one.
	relays.setOnLinkUp(func(string) { bind.retryHeld() })
	if relayAddr == "" {
		// No relay configured: the home comes from the coordinator's relay map
		// with the first netmap (relayPool.setHome). Until then only direct
		// paths can carry traffic, and before the netmap there are no peers.
		logger.Info("mesh: no relay configured; the home relay will come from the coordinator's relay map")
	} else if err := relays.DialHome(context.Background(), relayAddr); err != nil {
		// Not fatal any more. Hole punching means a node without a relay
		// link is degraded, not unreachable; and a relay that requires
		// authorization will refuse this very first dial, because the grant only
		// arrives with the netmap moments later. The send path re-dials the home
		// address on its own, by which point SetConfig has supplied the grant.
		logger.Warn("mesh: home relay not up yet; will re-dial (direct paths unaffected)", "relay", relayAddr, "err", err)
	}
	bind.attach(relays)

	// Wrap the tun so inbound packets pass the node's access rules before they
	// reach the OS. Until a netmap arrives the filter is disabled (= pass-through),
	// so this changes nothing for a coordinator that doesn't compile filters.
	filter := &PacketFilter{}
	ftun := newFilteredTUN(context.Background(), tunDev, filter, meter, logger)
	dev := device.NewDevice(ftun, bind, wgLogger(logger, wgLogLevel()))
	if err := dev.IpcSet(fmt.Sprintf("private_key=%s\nlisten_port=0\n", priv.Hex())); err != nil {
		dev.Close()
		_ = relays.Close()
		return nil, fmt.Errorf("mesh: set private key: %w", err)
	}
	if err := dev.Up(); err != nil {
		dev.Close()
		_ = relays.Close()
		return nil, fmt.Errorf("mesh: device up: %w", err)
	}

	// Expose the WireGuard UAPI socket (/var/run/wireguard/<ifname>.sock) so the
	// standard `wg` tool can introspect this in-process device out-of-process —
	// `mesh up` runs in the foreground, so operators query handshake/transfer
	// state from another shell (`wg show <ifname>`). Best-effort: on failure (or
	// off desktop Linux, where openUAPI is a no-op) the datapath still works, only
	// `wg` introspection is unavailable.
	var uapiLn net.Listener
	if ln, err := openUAPI(ifname); err != nil {
		logger.Warn("mesh: UAPI socket unavailable (`wg show` won't work)", "ifname", ifname, "err", err)
	} else if ln != nil {
		uapiLn = ln
		go serveUAPI(ln, dev, logger)
	}

	d := &WGDatapath{priv: priv, self: self, ifname: ifname, tun: tunDev, ftun: ftun, dev: dev, bind: bind, relays: relays, relayMeter: meter, filter: filter, uapi: uapiLn, routing: routing, logger: logger}
	if d.routing == nil {
		d.routing = osRouting{d}
	}
	return d, nil
}

// wgLogger routes wireguard-go's log lines into the daemon's logger. Its own
// logger (device.NewLogger) prints to stdout, which a daemon run as a service
// does not keep — its errors never reached the log file — and which a terminal
// shows as "ERROR:" even for the ones this datapath handles itself: a send that
// found no relay link yet (errNoRelayLink) is held and sent once one is up, so
// it is logged at debug.
func wgLogger(logger *slog.Logger, level int) *device.Logger {
	l := &device.Logger{Verbosef: device.DiscardLogf, Errorf: device.DiscardLogf}
	if logger == nil {
		return l
	}
	if level >= device.LogLevelVerbose {
		l.Verbosef = func(format string, args ...any) {
			logger.Info("mesh wireguard", "detail", fmt.Sprintf(format, args...))
		}
	}
	if level >= device.LogLevelError {
		l.Errorf = func(format string, args ...any) {
			lvl := slog.LevelError
			for _, a := range args {
				if err, ok := a.(error); ok && errors.Is(err, errNoRelayLink) {
					lvl = slog.LevelDebug
				}
			}
			logger.Log(context.Background(), lvl, "mesh wireguard", "detail", fmt.Sprintf(format, args...))
		}
	}
	return l
}

// wgLogLevel maps CALABI_MESH_WG_LOG to a wireguard-go device log level.
// Default is Error (quiet); "verbose"/"debug" surfaces the full handshake +
// routing trace for debugging the relay datapath.
func wgLogLevel() int {
	switch os.Getenv("CALABI_MESH_WG_LOG") {
	case "verbose", "debug":
		return device.LogLevelVerbose
	case "silent", "off":
		return device.LogLevelSilent
	default:
		return device.LogLevelError
	}
}

// serveUAPI accepts wg control connections and hands each to the device's UAPI
// handler until the listener is closed.
func serveUAPI(ln net.Listener, dev *device.Device, logger *slog.Logger) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return // listener closed on shutdown
		}
		go dev.IpcHandle(conn)
	}
}

// SetRelayGrant updates relay authorization without touching WireGuard peers,
// routes, packet filters, DNS or discovery state.
func (d *WGDatapath) SetRelayGrant(grant []byte) {
	d.peerConfigMu.Lock()
	defer d.peerConfigMu.Unlock()
	if d.configClosed {
		return
	}
	if d.repairDesired != nil {
		d.repairDesired.RelayGrant = append([]byte(nil), grant...)
	}
	if d.relays != nil {
		d.relays.SetGrant(append([]byte(nil), grant...))
	}
}

// SetConfig applies the peer set via the WireGuard UAPI, then (on the first
// apply / whenever the overlay IP changes) assigns the node's overlay /32 to the
// tun and routes meshOverlayCIDR at it via configureLink. Idempotent
// (replace_peers=true rewrites the full set each call; link config is guarded by
// curOverlay).
//
// The link step goes through d.routing: on a desktop this process's own OS calls
// (Linux iproute2, Windows winipcfg, macOS ifconfig/route; elsewhere
// errLinkConfigManual and we warn once with the exact address/route the operator
// must set by hand — see linkconfig_*.go), on a phone the platform's VPN API.
func (d *WGDatapath) SetConfig(cfg WGConfig) error {
	d.peerConfigMu.Lock()
	defer d.peerConfigMu.Unlock()
	if d.configClosed {
		return fmt.Errorf("mesh: datapath closed")
	}
	d.configGeneration.Add(1)
	err := d.setConfigLocked(cfg)
	if err != nil || d.repairNeeded {
		owned := cloneRepairConfig(cfg)
		d.repairDesired = &owned
		if !d.repairRunning {
			if d.repairStop == nil {
				d.repairStop = make(chan struct{})
			}
			d.repairRunning = true
			d.repairWG.Add(1)
			go d.repairConfigLoop()
		}
	} else {
		d.repairDesired = nil
	}
	return err
}

// Caller owns peerConfigMu. Retrying shares the same operation and always uses
// the latest desired state, including grant renewals and permission withdrawal.
func (d *WGDatapath) setConfigLocked(cfg WGConfig) error {
	d.repairNeeded = false
	if err := d.applyPeerConfigLocked(cfg); err != nil {
		return err
	}
	// A background OS call must never make the next control-plane permission
	// update wait. Its routing target is replaced by SetConfig's caller below.
	if !d.routeConfigMu.TryLock() {
		d.repairNeeded = true
		return nil
	}
	needed, err := d.applyRouteConfig(cfg)
	d.routeConfigMu.Unlock()
	d.repairNeeded = needed
	d.relays.Reconcile(cfg.SelfRelay, peerRelayAddrs(cfg))
	return err
}

// Only bounded in-process peer/policy changes here; slow OS/DNS work uses the
// separate route lock. The repair worker never holds peerConfigMu during it.
func (d *WGDatapath) applyPeerConfigLocked(cfg WGConfig) error {
	cfg.Peers = append([]WGPeer(nil), cfg.Peers...)
	wantedPeers := make(map[meshproto.NodeKey]bool, len(cfg.Peers))
	for i := range cfg.Peers {
		wantedPeers[cfg.Peers[i].PublicKey] = true
		if interval, ok := d.keepaliveOverrides[cfg.Peers[i].PublicKey]; ok {
			cfg.Peers[i].PersistentKeepalive = interval
		}
	}
	if d.ftun != nil {
		if s := d.ftun.probes.Load(); s != nil {
			s.setRoutes(cfg)
		}
	}
	// Give the bind its per-peer routing tables BEFORE the peers go live, so the
	// first direct packet from a newly-added peer is already attributable and the
	// first relayed one already takes that peer's own relay.
	d.bind.setPeers(cfg)
	// Reported state only: the datapath routes nothing on these (the rewrite is
	// the kernel's, installed by the controller). It carries them because
	// Snapshot is what the console reads, and an alias nobody can see is an
	// address nobody can dial.
	d.setAliasReport(cfg)
	// Same reasoning for which of this node's own routes are live: an advertised
	// route nobody approved looks, from here, exactly like one that works.
	d.setPublishedReport(cfg)
	// The relay self-limit, refreshed from every netmap. kbps → bytes/sec uses
	// the same ×1024/8 the edge does, so the rate the client paces itself by and
	// the rate the relay polices it by are the same number.
	d.relayMeter.SetRelayRate(
		relayRateBytesPerSec(cfg.RelayBandwidthKbps),
		relayRateBytesPerSec(cfg.RelayBandwidthBurstKbps),
	)
	// Access rules for INBOUND traffic. Applied before the peers go live so a
	// packet can't slip in during the window between the two.
	if _, standard := meshproto.RemoteLoginService(runtime.GOOS); standard != 0 && d.ftun != nil {
		rdp := runtime.GOOS == "windows"
		sources := cfg.SSHOwners
		if rdp {
			sources = cfg.RDPOwners
		}
		guard := &remoteLoginFilter{local: cfg.OverlayAddr, rdp: rdp,
			owners:     make(map[netip.Addr]bool, len(sources)),
			sameOwners: make(map[netip.Addr]bool, len(cfg.SSHOwners)),
			ports:      map[uint16]bool{standard: true},
			grants:     make(map[remoteLoginGrant]bool, len(cfg.RemoteLoginGrants)),
		}
		if rdp {
			guard.winRemotePort = meshproto.WinRemotePort
			for _, ip := range cfg.SSHOwners {
				guard.sameOwners[ip] = true
			}
		}
		for _, ip := range sources {
			guard.owners[ip] = true
		}
		for _, port := range cfg.RemoteLoginPorts {
			guard.ports[port] = true
		}
		for _, grant := range cfg.RemoteLoginGrants {
			guard.grants[grant] = true
		}
		d.ftun.remoteLogin.Store(guard)
	}
	if d.filter.SetRules(cfg.FilterEnabled, cfg.Filter) {
		d.logger.Info("mesh access rules applied (inbound)",
			"enforcing", cfg.FilterEnabled, "rules", len(cfg.Filter))
	}
	// This machine's own switch, applied in the same breath so the two can never
	// be one netmap apart.
	if d.filter.SetShields(cfg.BlockIncoming) {
		d.logger.Info("mesh: inbound connections blocked by this machine's own setting",
			"blocked", cfg.BlockIncoming)
	}
	// Keep the relay links aligned with the map: our own home relay (where peers
	// reach us) plus a warm link to every relay a peer is homed at.
	// First of all, how each relay is reached: the grant below may re-dial the
	// home relay at once, and that dial must already go the way this map says —
	// over TLS for a relay it marks TLS (relaytls.go).
	d.relays.SetTransports(cfg.RelayTLS, cfg.RelayPlatformTrust)
	// Before Reconcile: the dials it starts must already carry the current
	// authorization, or a relay that requires one would reject them.
	d.relays.SetGrant(cfg.RelayGrant)

	// Build the UAPI peer string from a key-sorted copy so it is CANONICAL: the
	// coordinator doesn't guarantee a stable peer order across pushes, and an
	// order-only difference must not read as a change. WireGuard is order-
	// independent, so sorting the applied set is harmless.
	sorted := append([]WGPeer(nil), cfg.Peers...)
	sort.Slice(sorted, func(i, j int) bool {
		return bytes.Compare(sorted[i].PublicKey[:], sorted[j].PublicKey[:]) < 0
	})
	var b strings.Builder
	fmt.Fprintf(&b, "private_key=%s\n", d.priv.Hex())
	b.WriteString("replace_peers=true\n")
	isExit := func(k meshproto.NodeKey) bool { return !cfg.ExitNode.IsZero() && cfg.ExitNode.Equal(k) }
	for _, p := range sorted {
		fmt.Fprintf(&b, "public_key=%s\n", hex.EncodeToString(p.PublicKey[:]))
		// The endpoint names the PEER, not an address: the node key, which
		// meshBind.ParseEndpoint decodes back. The bind then picks the transport per
		// packet (direct when hole punching validated a path, else the relay), so a
		// path change never needs a config rewrite.
		fmt.Fprintf(&b, "endpoint=%s\n", p.PublicKey.String())
		for _, aip := range p.AllowedIPs {
			// A default route (0.0.0.0/0 // ::/0) is the exit-node signal. Give it to
			// WireGuard ONLY for the peer this node picked as its exit node; otherwise
			// merely advertising an exit node would hijack every other node's default
			// route. Overlay /32s and subnet-router CIDRs are unaffected.
			if isDefaultRoute(aip) && !isExit(p.PublicKey) {
				continue
			}
			fmt.Fprintf(&b, "allowed_ip=%s\n", aip.String())
		}
		if p.PersistentKeepalive > 0 {
			fmt.Fprintf(&b, "persistent_keepalive_interval=%d\n", int(p.PersistentKeepalive.Seconds()))
		}
	}
	// Only touch WireGuard when the peer set actually changed. replace_peers=true
	// tears down and re-adds every peer, ZEROING each peer's rx/tx counters and
	// forcing a fresh handshake — so re-applying an identical set on every grant-
	// refresh / endpoint-report netmap (several times a minute) makes the live peer
	// view reset for nothing. The grant refresh itself already ran above via
	// relays.SetGrant, independent of this write.
	peerConf := b.String()
	peersChanged := peerConf != d.lastPeerConf
	if peersChanged {
		if err := d.dev.IpcSet(peerConf); err != nil {
			return fmt.Errorf("mesh: apply peers: %w", err)
		}
		d.lastPeerConf = peerConf
		d.logger.Info("mesh WG peers applied", "peers", len(cfg.Peers), "overlay", cfg.OverlayAddr)
	}
	d.knownPeers = wantedPeers
	for key := range d.keepaliveOverrides {
		if !wantedPeers[key] {
			delete(d.keepaliveOverrides, key)
		}
	}
	return nil
}

// Caller owns routeConfigMu, not peerConfigMu. A superseding map may already
// have withdrawn WireGuard peers and permissions while an OS call completes.
func (d *WGDatapath) applyRouteConfig(cfg WGConfig) (bool, error) {
	needed := d.widenExitBypass(cfg)

	// Assign the overlay address + route once (or when it changes) so the kernel
	// actually delivers overlay traffic into the tun. Without this the peers are
	// configured but no packets ever reach WireGuard.
	if cfg.OverlayAddr.IsValid() && cfg.OverlayAddr != d.overlay() {
		switch err := d.routing.ConfigureLink(cfg.OverlayAddr); {
		case err == nil:
			d.logger.Info("mesh tun link configured", "ifname", d.ifname, "overlay", cfg.OverlayAddr, "route", meshOverlayCIDR)
			d.setOverlay(cfg.OverlayAddr)
		case errors.Is(err, errLinkConfigManual):
			d.logger.Warn("mesh: configure the tun link manually", "hint", err.Error())
			d.setOverlay(cfg.OverlayAddr) // warn once, not on every netmap update
		default:
			return true, fmt.Errorf("mesh: configure link: %w", err)
		}
	}

	// a subnet-router peer's advertised CIDRs arrive as allowed-ips
	// outside the overlay range; add an OS route for each at the tun so
	// overlay-external destinations flow into WireGuard. Default routes are
	// handled separately (exit node, below) — never as a plain tun route. An
	// advertisement covered by a local directly-connected network — the whole
	// subnet, or one host inside it — is dropped (local wins) so it can't route
	// wire-adjacent traffic through WireGuard; a BROADER overlap is kept, since
	// longest-prefix match means it never wins for local addresses.
	overlayPfx := netip.MustParsePrefix(meshOverlayCIDR)
	locals, err := localDirectSubnets(d.ifname)
	if err != nil {
		d.logger.Warn("mesh: enumerate local subnets failed; advertised routes not filtered against local networks", "err", err)
	}
	extra, dropped := selectSubnetRoutes(cfg.Peers, overlayPfx, locals)
	// On CHANGE only. What is dropped is a standing property of this machine's
	// wiring, not an event: it holds for as long as the peer advertises the
	// prefix and this box sits on that LAN. Saying so once per netmap buries
	// everything else in the log.
	if fp := droppedFingerprint(dropped); fp != d.curDroppedFP {
		for _, dr := range dropped {
			d.logger.Warn("mesh: this machine is already on that network; not routing the advertised prefix into the mesh (local wins — its traffic stays on the local link, so the peer's subnet is unreachable from here if it is another site using this LAN's addresses, or if this link isolates clients)",
				"advertised", dr.Advertised, "local", dr.Local, "peer", dr.Peer.String())
		}
		// The transition back is worth exactly one line: without it, a log that
		// went quiet is indistinguishable from a daemon that stopped checking.
		if len(dropped) == 0 && d.curDroppedFP != "" {
			d.logger.Info("mesh: no advertised prefix is being dropped for a local network any more")
		}
		d.curDroppedFP = fp
	}
	// Diff against what we installed last time instead of re-adding the whole
	// selection: new prefixes get a route, VANISHED ones get theirs removed. The
	// diff also subsumes the old peersChanged gate — an unchanged peer set diffs to
	// empty, so a no-op netmap makes no OS call and logs nothing on its own. That
	// gate was in fact part of the bug: it also carried `len(extra) > 0`, so the
	// one case that most needs a withdrawal — a peer that stopped advertising
	// EVERYTHING — skipped the block entirely.
	add, del := diffSubnetRoutes(d.curSubnets, extra)
	addOK, delOK := true, true
	// Withdraw before adding: the peer write above has already removed these from
	// allowed-ips, so every moment the route still points at the tun is a moment
	// that subnet is blackholed rather than falling back to the physical link.
	if len(del) > 0 {
		if err := d.routing.DelSubnetRoutes(del); err != nil {
			delOK = false
			d.logger.Warn("mesh: withdraw subnet routes failed; those subnets stay blackholed until a later netmap retries",
				"routes", del, "err", err)
		} else {
			d.logger.Info("mesh subnet routes withdrawn", "routes", del)
		}
	}
	if len(add) > 0 {
		if err := d.routing.AddSubnetRoutes(add); err != nil {
			addOK = false
			d.logger.Warn("mesh: add subnet routes failed", "routes", add, "err", err)
		} else {
			d.logger.Info("mesh subnet routes applied", "routes", add)
		}
	}
	d.curSubnets = nextSubnetState(extra, add, del, addOK, delOK)

	d.applyExitNode(cfg)
	return needed || !addOK || !delOK || !d.curExit.Equal(cfg.ExitNode), nil
}

// exitBypassNames is every endpoint the tunnel itself travels over, which a full
// tunnel must leave on the physical link: the coordinator and bootstrap relay,
// every relay in the map (a peer's home, or this node's next one) and any link
// already up. Pinning the whole map rather than today's links is what keeps a
// relay dialled later — when a peer moves home — from looping into the tun.
func (d *WGDatapath) exitBypassNames(cfg WGConfig) []string {
	names := append([]string(nil), d.bypassHosts...)
	names = append(names, cfg.SelfRelay)
	for _, addr := range cfg.RelayByRegion {
		names = append(names, addr)
	}
	names = append(names, d.relays.Addrs()...)
	out := names[:0]
	for _, n := range names {
		if n != "" {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// widenExitBypass re-installs the exit routes when the relay map names an
// endpoint they do not pin yet. Names are compared first so the several netmaps
// a minute that change nothing cost no DNS lookup.
//
// The routes are replaced rather than extended: pinning a host needs its route
// over the physical link, and once the split default is in place that is not
// what the OS answers for it. The moment between the two leaves the default on
// the physical link, which is the safe way round for the tunnel itself, and it
// only happens when the relay map grows.
func (d *WGDatapath) widenExitBypass(cfg WGConfig) bool {
	if d.exitCleanup == nil {
		return false
	}
	names := d.exitBypassNames(cfg)
	fresh := false
	for _, n := range names {
		if !d.exitPinnedNames[n] {
			fresh = true
			break
		}
	}
	if !fresh {
		return false
	}
	bypass, err := resolveBypass(names)
	if err != nil {
		d.logger.Warn("mesh: a relay the exit routes do not pin yet could not be resolved; keeping the routes as they are", "err", err)
		return true
	}
	covered := true
	for _, a := range bypass {
		if !d.exitPinned[a] {
			covered = false
			break
		}
	}
	if covered {
		d.exitPinnedNames = setOf(names)
		return false
	}
	d.exitCleanup()
	d.exitCleanup = nil
	cleanup, err := d.routing.EnableExitRoutes(bypass, privateV4Blocks)
	if err != nil {
		d.logger.Warn("mesh: re-installing the exit routes for a new relay failed; the full tunnel is off until the next netmap", "err", err)
		d.curExit = meshproto.NodeKey{} // applyExitNode tries again
		d.bind.setDirectEnabled(true)
		return true
	}
	d.exitCleanup = cleanup
	d.exitPinnedNames, d.exitPinned = setOf(names), setOf(bypass)
	d.logger.Info("mesh: exit routes now also keep a new relay on the physical link", "bypass", names)
	return false
}

func setOf[T comparable](xs []T) map[T]bool {
	m := make(map[T]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

// peerRelayAddrs is the set of relay addresses this node's peers are homed at —
// the links the pool should hold so a relayed packet reaches a peer on its own
// relay. Deduplicated; peers with no resolvable home are skipped (they fall back
// to this node's home relay).
func peerRelayAddrs(cfg WGConfig) []string {
	seen := make(map[string]bool, len(cfg.Peers))
	var out []string
	for _, p := range cfg.Peers {
		addr := cfg.RelayByRegion[p.DERPHome]
		if addr == "" || seen[addr] {
			continue
		}
		seen[addr] = true
		out = append(out, addr)
	}
	return out
}

// isDefaultRoute reports whether pfx is the IPv4/IPv6 default route — the
// wire signal that a peer advertises itself as an exit node.
func isDefaultRoute(pfx netip.Prefix) bool { return pfx.Bits() == 0 }

// applyExitNode reconciles the OS-level full-tunnel routes with the selected
// exit peer. It only re-touches the routing table when the selection changes:
// on a switch it tears down the previous exit's split-default + bypass routes,
// then (if a valid exit is selected) pins the control-plane endpoints to the
// physical link and routes 0.0.0.0/1 + 128.0.0.0/1 at the tun so every non-mesh
// destination flows to the exit peer. Selecting the zero key removes them.
// Best-effort: a failure is logged, not fatal (the mesh itself still works).
func (d *WGDatapath) applyExitNode(cfg WGConfig) {
	sel := cfg.ExitNode
	if sel.Equal(d.curExit) {
		return
	}
	if d.exitCleanup != nil { // switching away from a previous exit node
		d.exitCleanup()
		d.exitCleanup = nil
		d.exitPinnedNames, d.exitPinned = nil, nil
	}
	d.curExit = sel
	if sel.IsZero() {
		d.bind.setDirectEnabled(true) // no full tunnel: direct paths are safe again
		if d.overlay().IsValid() {    // only log the transition once we were actually up
			d.logger.Info("mesh exit node cleared; default route restored to physical link")
		}
		return
	}
	// Every relay must stay on the physical path, not just the bootstrap one:
	// with a fleet, this node holds links to its peers' relays too, and may
	// dial another of the map's relays later (see exitBypassNames).
	names := d.exitBypassNames(cfg)
	bypass, err := resolveBypass(names)
	if err != nil {
		d.logger.Warn("mesh: exit node selected but control-plane bypass unresolved; not full-tunneling (would loop)", "err", err)
		d.curExit = meshproto.NodeKey{} // force a retry on the next netmap
		return
	}
	// privateV4Blocks stay on the physical link ("allow LAN access") so
	// full-tunnelling never cuts off the local network — directly-connected AND
	// one-hop-via-gateway private destinations. More-specific subnet-router routes
	// still win over these /8–/16 carves, so mesh-reachable remote subnets keep
	// working. Passed as lanKeep; the per-OS impl pins each to its physical nexthop.
	cleanup, err := d.routing.EnableExitRoutes(bypass, privateV4Blocks)
	if err != nil {
		d.logger.Warn("mesh: enable exit-node routes failed", "err", err)
		d.curExit = meshproto.NodeKey{}
		return
	}
	d.exitCleanup = cleanup
	d.exitPinnedNames, d.exitPinned = setOf(names), setOf(bypass)
	// A full tunnel captures every destination not explicitly bypassed — including
	// a peer's public IP. WireGuard's own transport must NOT be captured (it would
	// loop back through the tun), and only the relay is on the bypass list, so
	// direct paths stand down for as long as the exit node is engaged — unless
	// the platform keeps this process's sockets out of the tunnel anyway (a phone).
	if d.routing.OwnSocketsBypassTunnel() {
		d.logger.Info("mesh exit node engaged (full tunnel; direct paths kept, own sockets bypass the tunnel)",
			"exit_node", sel.String(), "lan_keep", privateV4Blocks)
		return
	}
	d.bind.setDirectEnabled(false)
	d.logger.Info("mesh exit node engaged (full tunnel; direct paths paused, relay only)",
		"exit_node", sel.String(), "bypass", names, "lan_keep", privateV4Blocks)
}

// Close tears down the exit-node routes (restoring the physical default route),
// the UAPI socket, the device (which closes the bind + tun) and the relay link.
// resumeFromSleep implements sleepResumer: rebuild the relay transport after the
// machine wakes. Only the relay links need it — the tun device and the WireGuard
// state survive a suspend, and the direct paths re-punch themselves once the
// prober runs.
func (d *WGDatapath) resumeFromSleep() {
	d.relays.ResetLinks()
}

func (d *WGDatapath) Close() error {
	d.peerConfigMu.Lock()
	if d.configClosed {
		d.peerConfigMu.Unlock()
		return nil
	}
	d.configClosed = true
	d.repairDesired = nil
	if d.repairStop != nil {
		close(d.repairStop)
	}
	d.peerConfigMu.Unlock()
	// Stop packet processing now; a pending OS route call may still take time
	// to finish. Down closes the bind and stops peers without closing the TUN.
	if d.dev != nil {
		_ = d.dev.Down()
	}
	d.repairWG.Wait()
	if d.exitCleanup != nil {
		d.exitCleanup()
		d.exitCleanup = nil
	}
	if d.uapi != nil {
		_ = d.uapi.Close()
	}
	if d.dev != nil {
		d.dev.Close()
	}
	if d.relays != nil {
		_ = d.relays.Close()
	}
	return nil
}
