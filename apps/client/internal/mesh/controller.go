package mesh

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/hostnet"
	"github.com/calabinet/calabi/apps/client/internal/rdpconfig"
	"github.com/calabinet/calabi/apps/client/internal/wake"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// directTransport is implemented by datapaths that can carry WireGuard over the
// node's direct-path UDP socket (hole punching) as well as the relay.
// Optional: the Controller offers the transport to a datapath that accepts it and
// otherwise changes nothing.
type directTransport interface {
	attachDirect(ms *magicSock, paths pathFinder)
	detachDirect()
}

// sleepResumer is implemented by datapaths whose transport has to be rebuilt
// after the machine wakes from suspend: the relay links, whose sockets the far
// side forgot while this one was asleep. Optional — a datapath that doesn't
// implement it simply isn't told (the dry-run logger, the test fakes).
type sleepResumer interface {
	resumeFromSleep()
}

// DNSSink receives the name→overlay records derived from each netmap, so the
// MagicDNS resolver tracks the live topology. Optional (nil = no MagicDNS).
type DNSSink interface {
	SetRecords(map[string]netip.Addr)
}

// Controller drives the mesh subsystem's control-plane loop: enroll with the
// coordinator, watch the netmap, and push each update through to the datapath as
// a WGConfig. The relay client (derp.Client) is wired into the real datapath in
// the real-machine slice; this controller owns enroll + netmap → config.
//
// A superseded map reauthenticates within the live discovery transport. Other
// stream failures return to the daemon lifecycle so it can rebuild the session.
type Controller struct {
	// RelayOnly disables UDP discovery/transport for controlled network diagnostics.
	// The authenticated relay and all ordinary identity checks remain in use.
	RelayOnly bool
	Coord     *CoordClient
	Datapath  Datapath
	DNS       DNSSink // optional MagicDNS record sink
	Params    RegisterParams
	// Reauth, if set, lets this session come back by proof of the node key
	// alone when an earlier one learned it may, and records what this one
	// learns. It outlives the Controller (see ReauthState). nil = always enroll
	// with Params.AuthKey, as before.
	Reauth *ReauthState
	// Tunnels, if set, are the reverse tunnels this daemon serves, reported to a
	// self-hosted coordinator for the meshnet's phones (tunnelreport.go). It
	// outlives the Controller, like Reauth. nil = report none.
	Tunnels *TunnelMeter
	// ExitNode, if set, is the local exit-node selection (peer name or overlay
	// IP) whose default route this node adopts. Resolved against each
	// netmap; the datapath installs the full-tunnel routes only for that peer.
	ExitNode string
	// BlockIncoming refuses every inbound CONNECTION to this machine, whatever
	// the org's access rules say. Replies to conversations this machine started
	// still come back. Local-only, like ExitNode: the person at the keyboard
	// decides it, and it is re-applied on every netmap so a session restart
	// cannot drop it.
	BlockIncoming bool
	// HomePreference biases home-relay selection toward the org's own self-hosted
	// relays ("own") or the platform's ("platform"), mirroring the edge affinity
	// so switching "use my node" moves BOTH the edge egress and the mesh relay
	// home. Empty = no preference (pure latency — the default and the self-hosted
	// behavior). A soft preference: it never strands a node whose preferred class
	// has no reachable relay.
	//
	// Set before Run; once the session is up it changes only through
	// SetHomeSelection, which is what homeMu guards it for.
	HomePreference string
	// PinnedHomeRegion, when set, is the relay region this node homes on whenever
	// it answers a probe: the relay in the SAME facility as the edge the node's
	// tunnels are anchored to. It is what makes "switch my self-hosted node" move
	// the relay along with the edge instead of leaving it at whichever facility
	// measured fastest. Empty = pure latency within the preferred class. Same
	// rule as HomePreference: SetHomeSelection after Run.
	PinnedHomeRegion string
	// PlatformRelays says the coordinator is calabi.net — it was checked against
	// the CA compiled into this client (trust.Platform). Only then does a relay
	// the map asks to be checked the same way ("platform" trust) get dialed;
	// against any other coordinator such a relay is left alone, because a
	// self-hosted mesh must never trust that CA. Relays marked "system" or "pin"
	// are checked that way whatever this says.
	PlatformRelays bool
	// Routes is this node's stance on the subnet routes peers advertise. The zero
	// value refuses them all — callers resolve the user's setting and pass it in
	// explicitly, so "nobody wired it up" fails closed rather than quietly
	// installing whatever the mesh offers.
	Routes RoutePolicy
	// Timing is how often the session's periodic loops run. nil is
	// DesktopTiming; a phone passes its own (see Timing).
	Timing *Timing
	Logger *slog.Logger

	// disco is the per-session DISCO private key generated in Run; its public half
	// rides registration (Params.DiscoKey) and the direct-path socket carries it
	// for the hole-punching exchange. Zero if generation failed.
	disco DiscoPrivateKey

	// netmapSelf holds what each netmap says about THIS node: its overlay
	// address, so the service self-check can dial the address peers use, and the
	// coordinator's registry of its services, which is the only way it learns
	// about ones a manager entered in the console.
	netmapSelf

	// healthGuard holds the last service self-check, so the machine's own :7400
	// console can show it without going through the control plane.
	healthGuard

	// paramsMu guards the MUTABLE half of Params — Services and
	// DeviceFingerprint, which UpdateDeclarations can revise mid-session so a
	// later re-registration sends the current values rather than the ones the
	// session happened to start with. Everything else in Params is fixed for the
	// session's lifetime and read without it.
	paramsMu sync.Mutex
	// Serialize declaration edits with full reauthentication so a retry cannot
	// restore an older declaration after an edit has committed.
	registrationOnce sync.Once
	registrationGate chan struct{}

	// stunMu guards stunServer, the resolved STUN endpoint (a relay's STUN port)
	// this node probes for its reflexive address. It's derived from the DERP map +
	// the node's home region on each netmap; zero until a usable one appears.
	stunMu     sync.Mutex
	stunServer netip.AddrPort

	// peersMu guards curPeers, the latest netmap's peers — the set the DISCO prober
	// re-pings on its periodic tick (between netmap pushes).
	peersMu                sync.Mutex
	curPeers               []Peer
	membershipReady        atomic.Bool
	fileTransferNegotiated atomic.Bool
	fileTransferMap        atomic.Bool
	fileRelayLimit         atomic.Uint32
	fileGeneration         atomic.Int64
	fileNodeID             atomic.Int64

	// homeMu guards the home-relay selection: the DERP map from the
	// latest netmap, and the region this node measured as its closest relay. The
	// home is reported with every endpoint report; the coordinator distributes it
	// to peers as this node's derp_home.
	homeMu     sync.Mutex
	derpMap    DERPMap
	homeRegion string

	// homeProbeMu serialises homeProbe. Several things start one — the first
	// netmap, the periodic loop, a wake, a network change, a changed selection —
	// and two overlapping probes would each decide from their own measurement
	// and write the home in whichever order they happened to finish.
	homeProbeMu sync.Mutex

	// rehome carries SetHomeSelection's "re-select now" to the session's probe
	// loop. Buffered by one, so a burst coalesces and the caller never blocks.
	// Created on first use (rehomeKicks).
	rehomeOnce sync.Once
	rehome     chan struct{}

	// homeMissRetry overrides homeMissRetryDelay when non-zero. Same-package
	// tests set it before the probe so a confirmation can be watched without
	// waiting out the real delay.
	homeMissRetry time.Duration

	// netChanged carries NetworkChanged signals to the running session's loop.
	// Buffered by one so NetworkChanged never blocks and a burst of changes
	// coalesces into one repair. Created on first use (netChanges).
	netChangedOnce sync.Once
	netChanged     chan struct{}
	watchWake      chan struct{}

	// registered is set once this session's Register has been accepted: the
	// coordinator knows the node and Coord carries a live session token.
	registered atomic.Bool

	// reportEvery overrides endpointReportInterval when non-zero. Same-package
	// tests set it before Run so the loop can be watched in milliseconds; the
	// daemon never touches it. A field rather than a mutable package var, so
	// nothing writes it while a loop is reading it.
	reportEvery time.Duration
	// rebindPrePunchDelay overrides rebindPrePunchWait in same-package tests.
	rebindPrePunchDelay time.Duration
}

// reportInterval is the cadence endpointReportLoop actually runs at; 0 = off.
func (c *Controller) reportInterval() time.Duration {
	if c.reportEvery > 0 {
		return c.reportEvery
	}
	return c.timing().EndpointReport
}

// endpointReportInterval re-reports candidate endpoints periodically so a roam
// (new Wi-Fi, VPN up/down, a fresh reflexive address) is picked up without waiting
// for a full reconnect.
const (
	endpointReportInterval = 60 * time.Second
	// rebindPrePunchWait is how long socketRebindLoop waits after resetting the
	// scheduler on a fresh local UDP port before publishing that new port to
	// peers. Giving local outbound probes a 1.5s head start lets them clear up
	// to probePrivateBeforePublicLimit (4 x 333ms) private candidates and open
	// an outbound stateful-firewall session to the peer's public IP before the
	// peer can send an unsolicited inbound packet that would poison the new port.
	rebindPrePunchWait = 1500 * time.Millisecond
)

func (c *Controller) rebindPrePunch() time.Duration {
	if c.rebindPrePunchDelay > 0 {
		return c.rebindPrePunchDelay
	}
	return rebindPrePunchWait
}

// dnsRecords maps each node in the netmap (self + peers) to its overlay IP for
// MagicDNS. Nameless or address-less entries are skipped.
func dnsRecords(nm NetMap) map[string]netip.Addr {
	recs := make(map[string]netip.Addr, len(nm.Peers)+1)
	add := func(name string, ip netip.Addr) {
		if name != "" && ip.IsValid() {
			recs[name] = ip
		}
	}
	add(nm.Self.Name, nm.Self.Overlay)
	for _, p := range nm.Peers {
		add(p.Name, p.Overlay)
	}
	return recs
}

// Run registers the node and applies its netmaps until cancellation or a stream
// failure other than a superseded map. Supersession repeats full authentication
// without rebuilding the live discovery transport.
func (c *Controller) Run(ctx context.Context) error {
	// Everything this session starts is bound to a context of its OWN, cancelled
	// when Run returns.
	//
	// The caller's ctx lives as long as the daemon and survives any number of
	// reconnects — the runner retries runOnce on the very same one. Binding the
	// loops below to it leaked a full set of goroutines per reconnect, each still
	// holding the closed coord connection and closed direct-path socket of a
	// session that had ended, re-reporting endpoints into them forever. The
	// symptom was several "report endpoints failed: the client connection is
	// closing" a minute, at as many distinct tick phases as there had been
	// reconnects, and it only cleared on a daemon restart.
	ctx, stopSession := context.WithCancel(ctx)
	defer stopSession()

	// A network change signalled while no session ran is reflected in the fresh
	// sockets and first endpoint report this session is about to make. Dropped
	// HERE, before any of that, so a change arriving mid-setup is still acted on.
	select {
	case <-c.netChanges():
	default:
	}
	select {
	case <-c.watchWake:
	default:
	}

	// Fresh DISCO keypair per session; its public half rides registration so peers
	// can authenticate this node's hole-punching probes (used from the probe slice).
	// Best-effort: a failure just leaves this session relay-only.
	if disco, err := GenerateDiscoKey(); err != nil {
		c.Logger.Warn("mesh: disco key generation failed; hole punching disabled this session", "err", err)
	} else {
		c.disco = disco
		c.Params.DiscoKey = disco.Public()
	}

	// registerParams, not c.Params: a mid-session UpdateDeclarations may have
	// revised the declarations, and a re-registration that sent the session's
	// original ones would quietly roll the user's edit back.
	params := c.registerParams()
	c.Reauth.apply(&params)
	reg, err := c.Coord.Register(ctx, params)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRegister, err)
	}
	c.Reauth.record(reg)
	c.fileTransferMap.Store(false)
	c.membershipReady.Store(false)
	defer c.membershipReady.Store(false)
	defer c.fileTransferMap.Store(false)
	c.fileNodeID.Store(reg.NodeID)
	c.fileGeneration.Store(time.Now().UnixNano())
	c.fileTransferNegotiated.Store(reg.Capabilities.Supports(meshproto.CapFileTransfer))
	defer c.fileTransferNegotiated.Store(false)
	c.registered.Store(true)
	c.Logger.Info("mesh node registered", "node_id", reg.NodeID, "overlay", reg.Overlay, "by_proof_alone", reg.Reauth)

	// The system daemon has a mesh session even before interactive logon.
	// Attach independently of the user agent and direct UDP availability.
	if wg, ok := c.Datapath.(*WGDatapath); ok && wg.bind != nil && !c.disco.IsZero() {
		defer c.attachRDPSwitch(ctx, wg, rdpconfig.Current)()
	}

	// Open the direct-path UDP socket and advertise our candidate endpoints so
	// peers can (from the probe slice on) reach us directly.
	// Best-effort: if the socket can't open, we log and keep working over the relay
	// — the existing relay datapath is untouched by this.
	var ms *magicSock
	var prober *discoProber
	if !c.disco.IsZero() && !c.RelayOnly {
		if s, err := newMagicSock(c.disco, c.Logger); err != nil {
			c.Logger.Warn("mesh: direct-path socket unavailable; relay-only this session", "err", err)
		} else {
			ms = s
			// Cancel BEFORE closing the socket the loops use: a loop that happened
			// to tick between the two would report a failure that is nothing but
			// this session shutting down. The Run-level defer above is idempotent;
			// this one only moves it earlier in the LIFO order.
			defer func() { stopSession(); ms.Close() }()
			// DISCO prober: ping peers' candidate endpoints and record which reach
			// them.
			prober = newDiscoProber(ms, c.Logger)
			// A phone's sockets stay out of the tunnel whatever the routes say.
			if wg, ok := c.Datapath.(*WGDatapath); ok && !wg.routing.OwnSocketsBypassTunnel() {
				prober.viaTunnel = func(a netip.Addr) bool { return osRoutesInto(wg.overlay(), a) }
			}
			// Adaptive discovery needs the real, authenticated inner-packet hook.
			// Legacy mode is a session-level rollback, including WG keepalives.
			var rebindCh chan struct{}
			if wg, ok := c.Datapath.(*WGDatapath); ok && c.timing().DiscoProbe > 0 && os.Getenv("CALABI_MESH_LEGACY_PROBING") != "1" {
				rate := c.timing().ProbeRate
				if rate <= 0 {
					rate = 50
				}
				prober.scheduler = newProbeScheduler(prober, rate)
				ifname := wg.ifname
				prober.scheduler.localSubnets = func() []netip.Prefix {
					subnets, err := localDirectSubnets(ifname)
					if err != nil {
						return nil
					}
					return subnets
				}
				rebindCh = make(chan struct{}, 1)
				prober.scheduler.setSocketStuckHandler(func() {
					select {
					case rebindCh <- struct{}{}:
					default:
					}
				})
			}
			go prober.run(ctx, c.timing().DiscoProbe, c.peers)
			if rebindCh != nil {
				go c.socketRebindLoop(ctx, reg.NodeID, ms, prober, rebindCh)
			}
			// Hand the socket + prober to the datapath, so WireGuard traffic can
			// take a validated direct path instead of the relay. A
			// datapath that doesn't support it (the dry-run logger, test fakes) just
			// isn't offered the transport and stays relay-only — as does this whole
			// session if the socket above failed to open.
			if dt, ok := c.Datapath.(directTransport); ok {
				dt.attachDirect(ms, prober)
				defer dt.detachDirect() // runs BEFORE ms.Close() above (defer is LIFO)
			}
			c.reportEndpoints(ctx, reg.NodeID, ms)       // initial (local only; no netmap yet)
			go c.endpointReportLoop(ctx, reg.NodeID, ms) // periodic re-report on roam
			// Who this node actually exchanged traffic with (connreport.go). Bound
			// to the same session context, so it stops when the session does and
			// a fresh one starts with a fresh baseline rather than attributing a
			// reconnect's counter reset to one window.
			go c.connReportLoop(ctx)
			go c.homeProbeLoop(ctx, reg.NodeID, ms) // periodic re-measure of the closest relay
		}
	}

	// Self-check the declared services and report what this machine actually
	// observes. No-op when nothing is declared.
	go c.serviceHealthLoop(ctx, reg.NodeID)
	rdpCertificateRefresh := make(chan struct{}, 1)
	startRDPCertificateReporter(ctx, c.Coord, c.Logger, rdpCertificateRefresh)
	// The tunnels this daemon serves, for a self-hosted coordinator's phones.
	// Relay-only sessions too: it needs the coordinator, not a direct path.
	go c.tunnelReportLoop(ctx)

	// Watch for the machine having been suspended. Every socket and NAT mapping
	// this session holds is invalid on the far side of a sleep, and none of the
	// loops above would notice for the better part of a minute.
	if c.timing().WakeDetect {
		go c.wakeLoop(ctx, reg.NodeID, ms, prober)
	}
	// And for the platform saying the network itself changed (NetworkChanged).
	go c.networkChangeLoop(ctx, reg.NodeID, ms, prober)

	// Session-local: the refused set last logged. Owned by the callback below,
	// which Watch invokes sequentially, so it needs no lock.
	lastRefused := ""
	// Session-local too: the alias rewrite rules currently installed, and a
	// fingerprint of the set they came from. Same ownership, same reason.
	dropAliases, aliasFP := func() {}, ""
	defer func() { dropAliases() }()
	// And the routes this node advertises that the coordinator is not routing to
	// it. waitingSeen separates "no netmap yet" from "nothing waiting", so a
	// session whose routes are all live from the first netmap stays quiet, while
	// one that later gets them approved still logs the change.
	waitingFP, waitingSeen := "", false
	// And what the chosen exit device offered when it could not be used as one
	// ("" while it can), so the WARN is said when that changes and not on each of
	// the several netmaps a minute that repeat it.
	exitGap := ""
	var onGrant func([]byte)
	if d, ok := c.Datapath.(interface{ SetRelayGrant([]byte) }); ok {
		onGrant = d.SetRelayGrant
	}
	return c.Coord.watchReauthenticated(ctx, reg.NodeID, watchRecovery{wake: c.watchWake, onTimeout: func() { c.Logger.Warn("mesh: initial netmap timed out; reauthenticating") }, interrupted: func() {
		c.fileTransferMap.Store(false)
		c.membershipReady.Store(false)
		c.fileTransferNegotiated.Store(false)
		// Keep the old stream-end alias cleanup. The next authoritative map
		// reinstalls only aliases still granted, and can retry a failed install.
		dropAliases()
		dropAliases, aliasFP = func() {}, ""
	}, refresh: func(ctx context.Context) error {
		unlock, err := c.lockRegistration(ctx)
		if err != nil {
			return err
		}
		defer unlock()
		params := c.registerParams()
		c.Reauth.apply(&params)
		fresh, err := c.Coord.Register(ctx, params)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrRegister, err)
		}
		if fresh.NodeID != reg.NodeID || fresh.Overlay != reg.Overlay {
			return fmt.Errorf("%w: identity changed during subscription recovery", ErrRegister)
		}
		c.Reauth.record(fresh)
		c.fileTransferNegotiated.Store(fresh.Capabilities.Supports(meshproto.CapFileTransfer))
		c.registered.Store(true)
		// The replacement registration withdrew the old RDP pin. Republish
		// immediately even when the listener certificate itself is unchanged.
		select {
		case rdpCertificateRefresh <- struct{}{}:
		default:
		}
		return nil
	}}, func(nm NetMap) {
		if prober != nil && prober.scheduler != nil {
			prober.Probe(nm.Peers)
		}
		c.setOverlay(nm.Self.Overlay)
		c.setSelfServices(nm.SelfServices)
		cfg := BuildWGConfig(nm)
		for i := range cfg.Peers {
			cfg.Peers[i].PersistentKeepalive = c.timing().PersistentKeepalive
			if prober != nil && prober.scheduler != nil && os.Getenv("CALABI_MESH_KEEP_PEER_KEEPALIVE") != "1" {
				cfg.Peers[i].PersistentKeepalive = 0
			}
		}
		// Consumer-side route policy, applied before anything sees the config: a
		// refused prefix never reaches WireGuard's allowed-ips, so it can neither
		// be routed to nor sourced from. Logged only when the refused SET changes —
		// the coordinator re-pushes an unchanged netmap every 15 minutes, and a
		// standing policy decision is not news each time.
		cfg, refused := applyRoutePolicy(cfg, c.Routes)
		if fp := refusedFingerprint(refused); fp != lastRefused {
			lastRefused = fp
			for _, r := range refused {
				c.Logger.Info("mesh: not installing a peer's advertised subnet route",
					"route", r.Prefix.String(), "peer", r.Peer.String(), "reason", r.Reason)
			}
		}
		cfg.BlockIncoming = c.BlockIncoming
		cfg.RelayPlatformTrust = c.PlatformRelays
		if c.ExitNode != "" {
			exit, gap := ResolveExitNode(nm, c.ExitNode), ""
			if exit.IsZero() {
				c.Logger.Warn("mesh: exit node not found in netmap; routing directly until it appears", "exit_node", c.ExitNode)
			} else if usable, offered := exitOffer(cfg, exit); usable {
				cfg.ExitNode = exit
			} else {
				// The chosen device is there and is not an exit: an admin revoked its
				// approval, or it stopped offering. Leaving ExitNode zero is what
				// makes the datapath take the full-tunnel routes down, and the next
				// netmap that carries the route again puts them back.
				gap = offered
			}
			if gap != "" && gap != exitGap {
				c.Logger.Warn("mesh: the chosen exit device is not offering the IPv4 default route (not approved as an exit device, or no longer offering to be one); routing directly until it does",
					"exit_node", c.ExitNode, "default_routes_offered", gap)
			}
			exitGap = gap
		}
		if err := c.Datapath.SetConfig(cfg); err != nil {
			c.Logger.Warn("mesh: datapath SetConfig failed", "err", err)
		}
		// An advertised route is a claim until the coordinator publishes it, and on
		// the platform that takes an admin. The node's own configuration reads the
		// same before and after, so say which routes nobody can reach yet — once
		// per change, since an unchanged netmap is re-pushed every 15 minutes. A
		// headless subnet router has no console to show this on.
		waiting := unpublishedRoutes(c.Params.AdvertiseRoutes, cfg.PublishedRoutes)
		if fp := routesFingerprint(waiting); !waitingSeen || fp != waitingFP {
			switch {
			case len(waiting) > 0:
				c.Logger.Warn("mesh: advertised routes are not published yet; peers cannot reach them until an admin approves them",
					"routes", fp)
			case waitingSeen:
				c.Logger.Info("mesh: all advertised routes are published")
			}
			waitingFP, waitingSeen = fp, true
		}
		// Subnet aliases (this node's own, assigned by the coordinator): install the
		// 1:1 rewrite so traffic arriving for the stand-in prefix reaches the real
		// LAN. Only when the SET changes — the coordinator re-pushes an unchanged
		// netmap every 15 minutes, and re-running iptables on each would churn the
		// NAT table for nothing.
		//
		// The fingerprint advances even when installing FAILED, so a host missing
		// the NETMAP target logs once per set rather than every quarter hour. The
		// retry is a session restart, which any reconnect already does.
		if fp := aliasFingerprint(nm.SubnetAliases); fp != aliasFP {
			dropAliases()
			dropAliases, aliasFP = func() {}, fp
			if len(nm.SubnetAliases) > 0 {
				cleanup, err := EnableSubnetAliases(c.Params.NodeKey, nm.SubnetAliases, c.Logger)
				// Record the outcome either way: having actually installed the
				// rules (or been refused) is far better evidence of what this host
				// can do than the console's separate probe, which used to be asked
				// the same question a second time and could answer it wrongly.
				noteAliasInstall(c.Logger, err)
				if err != nil {
					c.Logger.Warn("mesh: subnet aliases not installed; peers routing to the alias will not reach the LAN behind this node",
						"aliases", len(nm.SubnetAliases), "err", err)
				} else {
					dropAliases = cleanup
					for _, a := range nm.SubnetAliases {
						c.Logger.Info("mesh subnet alias active", "alias", a.Alias.String(), "real", a.Real.String())
					}
				}
			}
		}
		if c.DNS != nil {
			c.DNS.SetRecords(dnsRecords(nm))
		}
		// Relay selection. The DERP map lists the fleet; the node's own
		// measurement decides which region is its home, and that region's STUN
		// endpoint is where it asks for its reflexive address. Until the first
		// measurement lands, fall back to the home the coordinator stamped, so a
		// single-relay deployment behaves exactly as before.
		if ms != nil {
			if c.setDERPMap(nm.DERP, nm.Self.DERPHome) {
				go c.homeProbe(ctx, reg.NodeID, ms)
			}
			if c.getStunServer() == (netip.AddrPort{}) {
				if hp, ok := stunHostPortFor(nm); ok {
					if sa, ok := resolveSTUNServer(ctx, hp); ok && c.setStunServer(sa) {
						go c.reportEndpoints(ctx, reg.NodeID, ms)
					}
				}
			}
		}
		// Probe peers' endpoints immediately on a fresh netmap (new peers / new
		// endpoints), in addition to the prober's periodic tick.
		c.setPeers(nm.Peers)
		// Desktop IPC also needs the membership snapshot on relay-only nodes.
		c.fileTransferMap.Store(nm.FileTransferSupported)
		c.fileRelayLimit.Store(nm.RelayBandwidthKbps)
		if prober != nil && prober.scheduler == nil {
			prober.Probe(nm.Peers)
		}
	}, onGrant)
}

func (c *Controller) setPeers(peers []Peer) {
	c.peersMu.Lock()
	c.curPeers = peers
	c.membershipReady.Store(true)
	c.peersMu.Unlock()
}

// DeviceKeyForIP resolves the authoritative device address, never an advertised
// route or the ordering of WireGuard's allowed-IP dump.
func (c *Controller) DeviceKeyForIP(ip netip.Addr) string {
	if c == nil || !ip.IsValid() {
		return ""
	}
	c.peersMu.Lock()
	defer c.peersMu.Unlock()
	for _, peer := range c.curPeers {
		if peer.Overlay == ip {
			return peer.NodeKey.String()
		}
	}
	return ""
}

// PeerFacts is the netmap's description of a peer that a status surface needs:
// what the machine is called, and what it offers.
//
// Deliberately not the netmap Peer itself — that also carries disco keys and
// candidate endpoints, and a status page has no business with either.
type PeerFacts struct {
	Name          string
	Services      []PeerService
	OS            string
	SubnetAliases []SubnetAlias
}

// PeerFactsByKey maps each peer's node key (in the string form
// PeerStatus.PublicKey uses) to its facts, so live WireGuard state read from the
// datapath can be joined with the netmap that named it.
//
// A peer with neither a name nor a service is omitted: a caller falling back to
// the key is right, one rendering a blank where a machine name goes is not.
func (c *Controller) PeerFactsByKey() map[string]PeerFacts {
	c.peersMu.Lock()
	defer c.peersMu.Unlock()
	if len(c.curPeers) == 0 {
		return nil
	}
	out := make(map[string]PeerFacts, len(c.curPeers))
	for _, p := range c.curPeers {
		if p.Name == "" && len(p.Services) == 0 && p.OS == "" && len(p.SubnetAliases) == 0 {
			continue
		}
		out[p.NodeKey.String()] = PeerFacts{Name: p.Name, Services: p.Services, OS: p.OS, SubnetAliases: p.SubnetAliases}
	}
	return out
}

// peers returns the latest netmap's peer set for the prober's periodic re-probe.
func (c *Controller) peers() []Peer {
	c.peersMu.Lock()
	defer c.peersMu.Unlock()
	return c.curPeers
}

// setDERPMap stores the latest relay directory and seeds the home region from the
// coordinator's stamp the first time (before this node has measured anything).
// Reports whether a (re)measurement is worth running: the map changed, or we have
// never measured one.
func (c *Controller) setDERPMap(m DERPMap, coordHome string) bool {
	c.homeMu.Lock()
	defer c.homeMu.Unlock()
	same := len(m.Regions) == len(c.derpMap.Regions)
	if same {
		for i := range m.Regions {
			if m.Regions[i].Code != c.derpMap.Regions[i].Code {
				same = false
				break
			}
		}
	}
	c.derpMap = m
	if c.homeRegion == "" {
		c.homeRegion = coordHome // the coordinator's default, until we measure
	}
	return !same && len(m.Regions) > 0
}

func (c *Controller) getDERPMap() DERPMap {
	c.homeMu.Lock()
	defer c.homeMu.Unlock()
	return c.derpMap
}

func (c *Controller) getHome() string {
	c.homeMu.Lock()
	defer c.homeMu.Unlock()
	return c.homeRegion
}

// HomeRegion is the relay region this node is currently homed on — the one the
// status surface shows as "中继节点". A "self-<org>-<label>" code means the org's
// own relay (the co-switch landed the node there); anything else is a platform
// region. Exported for the daemon's MeshStatus; safe before any measurement
// (returns the coordinator's default, or "").
func (c *Controller) HomeRegion() string { return c.getHome() }

// STUNServers returns deduplicated STUN host:port endpoints from the latest
// DERP map, placing the node's home region first. Safe to call before the first
// netmap arrives (returns nil).
func (c *Controller) STUNServers() []string {
	c.homeMu.Lock()
	m := c.derpMap
	home := c.homeRegion
	c.homeMu.Unlock()
	if len(m.Regions) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	addRegion := func(r DERPRegion) {
		for _, n := range r.Nodes {
			if n.HostName == "" || n.STUNPort <= 0 {
				continue
			}
			hp := net.JoinHostPort(n.HostName, strconv.Itoa(n.STUNPort))
			if seen[hp] {
				continue
			}
			seen[hp] = true
			out = append(out, hp)
		}
	}
	if home != "" {
		for _, r := range m.Regions {
			if r.Code == home {
				addRegion(r)
			}
		}
	}
	for _, r := range m.Regions {
		if r.Code != home {
			addRegion(r)
		}
	}
	return out
}

// Registered reports whether this session got as far as the coordinator
// accepting its registration, so Coord can be read over.
func (c *Controller) Registered() bool { return c.registered.Load() }

// MembershipReady distinguishes a new registration awaiting its first map from
// an authoritative empty member set. Registration alone cannot authorize RDP.
func (c *Controller) MembershipReady() bool { return c.membershipReady.Load() }

// setHome records a newly measured home, returning true if it changed.
func (c *Controller) setHome(region string) bool {
	c.homeMu.Lock()
	defer c.homeMu.Unlock()
	if c.homeRegion == region {
		return false
	}
	c.homeRegion = region
	return true
}

// homeProbe measures every relay region and applies the outcome: the chosen home
// (reported to the coordinator, which hands it to peers as this node's derp_home)
// and that region's STUN endpoint, which is where this node then asks for the
// reflexive address it advertises. A changed home is reported immediately rather
// than at the next tick — peers should stop relaying via a far hop promptly.
func (c *Controller) homeProbe(ctx context.Context, nodeID int64, ms *magicSock) {
	c.homeProbeMu.Lock()
	defer c.homeProbeMu.Unlock()
	m := c.getDERPMap()
	if len(m.Regions) == 0 || ctx.Err() != nil {
		return
	}
	measured := probeRegions(ctx, ms, m, c.Logger)
	cur := c.getHome()
	// The selection is read AFTER measuring, so a probe that was already in
	// flight when it changed still decides by the new one.
	pref, pin := c.homeSelection()
	// One silent round does not cost a home its place. Ask it once more, a few
	// seconds on: a home that is really gone is still left promptly, and one
	// that only lost a handful of datagrams is not moved off — moving is what
	// every peer's netmap and this node's relay link then have to follow.
	if homeWorthConfirming(cur, measured, pref, pin) {
		if r, ok := c.confirmHome(ctx, ms, m, cur); ok {
			c.Logger.Info("mesh: home relay missed a latency probe but answered the retry; keeping it in the running",
				"home_relay", cur, "rtt", r.RTT)
			measured = withRegion(measured, r)
		}
		pref, pin = c.homeSelection() // it may have changed while we waited
	}
	if len(measured) == 0 {
		c.Logger.Warn("mesh: no relay region answered a latency probe; keeping the coordinator's home",
			"regions", len(m.Regions))
		return
	}
	home := pickHome(cur, measured, pref, pin)
	stunChanged := false
	if sa, ok := stunFor(home, measured); ok {
		stunChanged = c.setStunServer(sa)
	}
	homeChanged := c.setHome(home)
	if !homeChanged && !stunChanged {
		return
	}
	if homeChanged {
		c.Logger.Info("mesh home relay selected by latency", "home_relay", home, "previous", cur,
			"rtt", rttOf(home, measured), "measured_regions", len(measured))
	}
	c.reportEndpoints(ctx, nodeID, ms)
}

// confirmHome waits a moment and measures ONE region again — the home that
// stayed silent this round. ok=false when it is still silent, is no longer in
// the map, or the session ended while waiting.
func (c *Controller) confirmHome(ctx context.Context, ms *magicSock, m DERPMap, home string) (regionRTT, bool) {
	var region DERPRegion
	found := false
	for _, r := range m.Regions {
		if r.Code == home {
			region, found = r, true
			break
		}
	}
	if !found {
		return regionRTT{}, false // the map dropped it; there is nothing to go back to
	}
	wait := c.homeMissRetry
	if wait <= 0 {
		wait = homeMissRetryDelay
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return regionRTT{}, false
	case <-t.C:
	}
	return probeRegion(ctx, ms, region, c.Logger)
}

// homeSelection is the current home-selection bias: the daemon's edge-affinity
// string mapped onto a preference — "use my node" (own) homes on a self-hosted
// relay, "platform" avoids it, anything else (the common case: no BYOI relay) is
// pure latency — and the pinned region.
func (c *Controller) homeSelection() (homePref, string) {
	c.homeMu.Lock()
	defer c.homeMu.Unlock()
	pref := homeAnyRelay
	switch c.HomePreference {
	case "own":
		pref = homePreferOwn
	case "platform":
		pref = homePreferPlatform
	}
	return pref, c.PinnedHomeRegion
}

// SetHomeSelection revises the home-relay preference and pin on the RUNNING
// session and re-selects the home at once. Reports whether anything changed.
//
// This is the cheap path for "the user flipped which node they use". It used to
// cost a whole new session — leave the meshnet, enroll again, reconfigure
// WireGuard, re-dial every relay, re-punch every direct path — to change a bias
// that only one function reads. Every peer connection dropped for a few seconds
// so that the next latency probe would pick from a different list.
//
// Nothing here talks to the network: the probe loop does, on its own goroutine.
// Before the first netmap there is no map to probe, and that is fine — the
// first netmap's own probe reads the selection set here.
func (c *Controller) SetHomeSelection(preference, pinnedRegion string) bool {
	c.homeMu.Lock()
	changed := c.HomePreference != preference || c.PinnedHomeRegion != pinnedRegion
	c.HomePreference, c.PinnedHomeRegion = preference, pinnedRegion
	c.homeMu.Unlock()
	if !changed {
		return false
	}
	select {
	case c.rehomeKicks() <- struct{}{}:
	default: // one already pending; it will read what was just written
	}
	return true
}

func (c *Controller) rehomeKicks() chan struct{} {
	c.rehomeOnce.Do(func() { c.rehome = make(chan struct{}, 1) })
	return c.rehome
}

// rttOf is the measured round trip of a region, for logging.
func rttOf(region string, measured []regionRTT) time.Duration {
	for _, m := range measured {
		if m.Region == region {
			return m.RTT
		}
	}
	return 0
}

// homeProbeLoop re-measures the fleet periodically so a node that moves (or whose
// path to its home degrades) re-homes without reconnecting.
//
// It also runs the probe a changed selection asks for (SetHomeSelection), which
// is why it keeps running where the periodic timer is off (a phone): there the
// home is otherwise re-measured on a changed relay map, a wake and a network
// change only.
func (c *Controller) homeProbeLoop(ctx context.Context, nodeID int64, ms *magicSock) {
	var tick <-chan time.Time // nil = never fires
	if every := c.timing().HomeProbe; every > 0 {
		t := time.NewTicker(every)
		defer t.Stop()
		tick = t.C
	}
	kick := c.rehomeKicks()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
			c.homeProbe(ctx, nodeID, ms)
		case <-kick:
			c.Logger.Info("mesh: relay home selection changed; re-selecting on the running session")
			c.homeProbe(ctx, nodeID, ms)
		}
	}
}

// setStunServer stores the resolved STUN endpoint, returning true if it changed
// (so the caller re-probes only on a new server, not on every netmap).
func (c *Controller) setStunServer(sa netip.AddrPort) bool {
	c.stunMu.Lock()
	defer c.stunMu.Unlock()
	if c.stunServer == sa {
		return false
	}
	c.stunServer = sa
	return true
}

func (c *Controller) getStunServer() netip.AddrPort {
	c.stunMu.Lock()
	defer c.stunMu.Unlock()
	return c.stunServer
}

// reportEndpoints uploads the node's current candidate endpoints: its local
// interface addresses plus, when a STUN server is known, its reflexive
// (NAT-mapped) address. Best-effort and quiet on a cancelled context.
func (c *Controller) reportEndpoints(ctx context.Context, nodeID int64, ms *magicSock) {
	if ctx.Err() != nil {
		return
	}
	eps := ms.Endpoints()
	var reflReported netip.AddrPort
	stunCached := false
	if sa := c.getStunServer(); sa.IsValid() {
		now := time.Now()
		if refl, err := ms.Reflexive(ctx, sa); err == nil && refl.IsValid() {
			ms.RememberReflexive(refl, now)
			eps = appendUniqueAddrPort(eps, refl)
			reflReported = refl
		} else if err != nil && ctx.Err() == nil {
			if fb, ok := ms.FallbackReflexive(now); ok {
				eps = appendUniqueAddrPort(eps, fb)
				reflReported = fb
				stunCached = true
				c.Logger.Debug("mesh: reflexive-address probe failed; keeping cached reflexive endpoint",
					"stun", sa.String(), "cached", fb.String(), "err", err)
			} else {
				c.Logger.Debug("mesh: reflexive-address probe failed", "stun", sa.String(), "err", err)
			}
		}
	}
	if len(eps) == 0 {
		return
	}
	ms.SetAdvertisedEndpoints(eps)
	if err := c.Coord.ReportEndpoints(ctx, nodeID, eps, c.getHome()); err != nil {
		if ctx.Err() == nil {
			c.Logger.Warn("mesh: report endpoints failed", "err", err)
		}
		return
	}
	reflStr := "none"
	if reflReported.IsValid() {
		reflStr = reflReported.String()
	}
	if stunCached {
		c.Logger.Info("mesh endpoints reported", "count", len(eps), "home_relay", c.getHome(),
			"reflexive", reflStr, "stun_cached", true)
	} else {
		c.Logger.Info("mesh endpoints reported", "count", len(eps), "home_relay", c.getHome(),
			"reflexive", reflStr)
	}
}

// stunHostPortFor returns the host:port of the STUN endpoint for the node's home
// DERP region, from the netmap's DERP map. ok=false if the node has no home, the
// region isn't in the map, or its relay advertises no STUN port. Pure.
func stunHostPortFor(nm NetMap) (string, bool) {
	home := nm.Self.DERPHome
	if home == "" {
		return "", false
	}
	for _, r := range nm.DERP.Regions {
		if r.Code != home {
			continue
		}
		for _, n := range r.Nodes {
			if n.HostName != "" && n.STUNPort > 0 {
				return net.JoinHostPort(n.HostName, strconv.Itoa(n.STUNPort)), true
			}
		}
	}
	return "", false
}

// resolveSTUNServer resolves a STUN host:port to a concrete UDP endpoint (literal
// IPs skip the resolver). ok=false on a bad host/port or a lookup failure.
func resolveSTUNServer(ctx context.Context, hostPort string) (netip.AddrPort, bool) {
	host, portStr, err := net.SplitHostPort(hostPort)
	if err != nil {
		return netip.AddrPort{}, false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return netip.AddrPort{}, false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return netip.AddrPortFrom(ip.Unmap(), uint16(port)), true
	}
	ips, err := hostnet.Resolver().LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(ips[0].Unmap(), uint16(port)), true
}

// appendUniqueAddrPort adds ap unless it's already present (the reflexive address
// can coincide with a local one when the node isn't behind a NAT).
func appendUniqueAddrPort(eps []netip.AddrPort, ap netip.AddrPort) []netip.AddrPort {
	for _, e := range eps {
		if e == ap {
			return eps
		}
	}
	return append(eps, ap)
}

// wakeLoop watches for the machine having been suspended, and rebuilds what a
// suspend invalidates. The detection is shared with the edge session (see
// internal/wake); what a resume costs, and how it is repaired, differs per
// datapath and lives in onWake.
func (c *Controller) wakeLoop(ctx context.Context, nodeID int64, ms *magicSock, prober *discoProber) {
	wake.Loop(ctx, func(gap time.Duration) {
		c.wakeWatchRecovery()
		c.Logger.Info("mesh: machine resumed from sleep; re-establishing the session",
			"gap", gap.Round(time.Second).String())
		c.onWake(ctx, nodeID, ms, prober)
	})
}

// NetworkChanged tells the running session that the device's network changed:
// Wi-Fi to cellular, a new Wi-Fi network, an interface coming back. What that
// invalidates is what a suspend invalidates — the relay links, every NAT mapping
// behind a direct path, this node's reflexive address — so it takes the same
// repair (onWake), now rather than after the next endpoint report or relay
// timeout.
//
// A desktop has no one to call this and relies on the timers; a phone's platform
// calls it from its network callback (NWPathMonitor, ConnectivityManager), since
// on a phone this is the common case, not the exception.
// Safe from any goroutine; never
// blocks; changes that arrive before the session handles the first coalesce.
func (c *Controller) NetworkChanged() {
	select {
	case c.netChanges() <- struct{}{}:
	default: // one already pending
	}
	c.wakeWatchRecovery()
}

func (c *Controller) wakeWatchRecovery() {
	c.netChanges()
	select {
	case c.watchWake <- struct{}{}:
	default:
	}
}

func (c *Controller) netChanges() chan struct{} {
	c.netChangedOnce.Do(func() { c.netChanged = make(chan struct{}, 1); c.watchWake = make(chan struct{}, 1) })
	return c.netChanged
}

// networkChangeLoop runs the wake repair for each NetworkChanged signal until
// the session ends.
func (c *Controller) networkChangeLoop(ctx context.Context, nodeID int64, ms *magicSock, prober *discoProber) {
	ch := c.netChanges()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ch:
			c.Logger.Info("mesh: network changed; re-establishing paths")
			c.onWake(ctx, nodeID, ms, prober)
		}
	}
}

// onWake redoes the three things a suspend invalidated, in the order that gets
// the node carrying traffic soonest.
func (c *Controller) onWake(ctx context.Context, nodeID int64, ms *magicSock, prober *discoProber) {
	// The relay links first: they are what carries traffic while direct paths are
	// re-punched, and they are the ones that fail silently rather than loudly.
	if r, ok := c.Datapath.(sleepResumer); ok {
		r.resumeFromSleep()
	}
	if prober != nil {
		if prober.scheduler != nil {
			prober.scheduler.reset()
		} else {
			prober.Probe(c.peers())
		}
	}
	if ms == nil || ctx.Err() != nil {
		return
	}
	ms.ClearReflexive()
	// This node's reflexive address almost certainly changed, and until the
	// coordinator has the new one no peer can open a direct path back to it.
	c.reportEndpoints(ctx, nodeID, ms)
	c.homeProbe(ctx, nodeID, ms)
}

// socketRebindLoop rotates magicSock's ephemeral UDP port when the scheduler
// observes repeated CallMeMaybe rounds with zero direct paths across the whole
// device. A fresh local port forces routers, transparent proxies, and CGNATs to
// allocate a new conntrack/NAT entry instead of keeping a wedged mapping alive.
func (c *Controller) socketRebindLoop(ctx context.Context, nodeID int64, ms *magicSock, prober *discoProber, ch <-chan struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-ch:
			if ctx.Err() != nil {
				return
			}
			oldRefl := ms.LastReflexive()
			oldPort, newPort, err := ms.Rebind()
			if err != nil {
				if ctx.Err() == nil {
					c.Logger.Warn("mesh: rotate direct-path UDP port failed", "err", err)
				}
				continue
			}
			oldReflStr := "none"
			if oldRefl.IsValid() {
				oldReflStr = oldRefl.String()
			}
			if prober != nil && prober.scheduler != nil {
				s := prober.scheduler
				c.Logger.Info("mesh: rotated direct-path UDP port after repeated relay-only hole-punch timeouts",
					"old_port", oldPort,
					"new_port", newPort,
					"old_reflexive", oldReflStr,
					"sync_sent", s.syncSent.Load(),
					"sync_recv", s.syncRecv.Load(),
					"sync_limited", s.syncLimited.Load(),
					"probes_sent", s.sent.Load(),
					"probes_confirmed", s.confirmed.Load(),
					"probes_timeouts", s.timeouts.Load(),
					"replies_recv", s.replyStats.received.Load(),
					"rebinds", s.rebinds.Load())
			} else {
				c.Logger.Info("mesh: rotated direct-path UDP port after repeated relay-only hole-punch timeouts",
					"old_port", oldPort, "new_port", newPort, "old_reflexive", oldReflStr)
			}
			// Pre-open our own outbound firewall/NAT session on the fresh port
			// BEFORE advertising the new port to peers. Otherwise a peer with
			// fewer private candidates probes our brand-new port first and can
			// trigger negative-cache/port-poisoning on strict enterprise firewalls.
			if prober != nil && prober.scheduler != nil {
				prober.scheduler.reset()
			}
			if wait := c.rebindPrePunch(); wait > 0 {
				t := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					t.Stop()
					return
				case <-t.C:
				}
			}
			c.reportEndpoints(ctx, nodeID, ms)
		}
	}
}

// endpointReportLoop re-reports endpoints on a fixed interval until ctx ends, so
// a network change is reflected without a reconnect.
func (c *Controller) endpointReportLoop(ctx context.Context, nodeID int64, ms *magicSock) {
	every := c.reportInterval()
	if every <= 0 {
		return // reported on a changed home, a wake and a network change only
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.reportEndpoints(ctx, nodeID, ms)
		}
	}
}

// UpdateDeclarations pushes revised declarations to the coordinator on the
// RUNNING session, and remembers them so a later re-registration sends the same
// thing.
//
// This is the cheap path for an edit that changes no addresses: what the node
// offers. The expensive path — stop the session, enroll again — reconfigures
// WireGuard, re-dials every relay and re-punches every direct path, which is
// what a service edit used to cost.
//
// ErrNotEnrolled means the coordinator has no such node (or predates this RPC);
// the caller re-enrolls instead.
func (c *Controller) UpdateDeclarations(ctx context.Context, services []DeclaredService, fingerprint string) error {
	unlock, err := c.lockRegistration(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	services = append([]DeclaredService(nil), services...)
	c.paramsMu.Lock()
	p := c.Params
	c.paramsMu.Unlock()
	p.BlockIncoming = c.BlockIncoming
	p.Services = services
	if fingerprint != "" {
		p.DeviceFingerprint = fingerprint
	}
	if c.Coord == nil {
		return ErrNotEnrolled
	}
	if err := c.Coord.UpdateDeclarations(ctx, p); err != nil {
		return err
	}
	c.paramsMu.Lock()
	c.Params.Services = services
	if fingerprint != "" {
		c.Params.DeviceFingerprint = fingerprint
	}
	c.paramsMu.Unlock()
	if c.Logger != nil {
		c.Logger.Info("mesh declarations updated without re-enrolling", "services", len(services))
	}
	return nil
}

// registerParams returns the params a (re)registration should send, including
// any revision UpdateDeclarations recorded since the session started.
func (c *Controller) registerParams() RegisterParams {
	c.paramsMu.Lock()
	defer c.paramsMu.Unlock()
	p := c.Params
	// Stamped here rather than stored in Params, so the switch has ONE source of
	// truth (the field the datapath enforces from) and the two can never report
	// different things to the console and the packet filter.
	p.BlockIncoming = c.BlockIncoming
	return p
}
