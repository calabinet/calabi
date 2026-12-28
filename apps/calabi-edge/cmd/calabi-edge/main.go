// calabi-edge is the Calabi data-plane process.
//
// It accepts TLS-multiplexed client connections (control + data streams),
// a visitor HTTP listener that forwards traffic to clients by Host header,
// a TCP listener pool for L4 tunnels, a UDP listener pool +
// TLS-SNI passthrough listener, and HTTPS termination.
//
// Notable: transport is TLS-1.3 + yamux only.
//
// This file is the data-plane CORE and imports NO internal/platform/* package.
// All control-plane wiring lives behind a build tag; run() consumes the control
// plane only through the platformDeps bundle returned by wirePlatform (a stub in
// this build).
package main

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/calabinet/calabi/apps/calabi-edge/internal/config"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/configreload"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/listener"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/metrics"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/ratelimit"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/router"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/session"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/tlsutil"
	"github.com/calabinet/calabi/pkg/observability"

	"github.com/prometheus/client_golang/prometheus"
)

// version is the binary's version, stamped at link time with
// `-X main.version=<v>` - which is what the Dockerfile and
// scripts/package-release-edge.sh have always passed.
//
// It was `const edgeVersion = "0.1.0-m3-sprint5"` until 2026-09-05, and that
// spelling defeated the flag TWICE OVER: -X only rewrites a package-level
// string var (a const is compiled in, not linked), and the name did not match
// the flag anyway. The linker does not warn when -X names a symbol that does
// not exist, so this failed in total silence - the released binaries carried
// no version at all, and every edge reported "0.1.0-m3-sprint5" to the control
// plane for a year. TestVersionIsStampedByLdflags exists so it cannot recur.
//
// Keep it a var, keep it named `version`, and keep the test.
var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "calabi-edge: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	configPath := flag.String("config", "", "path to config YAML (optional)")
	// Until 2026-09-05 the only flag was -config: there was no way to ask an
	// edge binary which build it was, on a box or in a container.
	showVersion := flag.Bool("version", false, "print the version and exit")
	showFingerprint := flag.Bool("fingerprint", false, "print the control certificate's fingerprint (what clients pin) and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return nil
	}

	// File → env overrides → mode normalization → role + production-posture
	// checks. The hot-reloader runs the SAME function on every reload and diffs
	// against this cfg, so derive nothing from the file outside it — see
	// config.LoadEffective.
	cfg, notes, err := config.LoadEffective(*configPath)
	if err != nil {
		return err
	}
	if *showFingerprint {
		return printControlFingerprint(cfg)
	}
	logger := newLogger(cfg.Log)
	if notes.BYOIRefused {
		logger.Warn("mode=standalone ignored: edge is configured for bff-edge (BYOI / control-plane cert); keeping platform semantics")
	}
	// Settings the certificate already answers, and anything the load could not
	// check. One line each, straight from config.LoadEffective — see
	// config/certidentity.go.
	for _, w := range notes.Warnings {
		logger.Warn(w)
	}
	// A relay with no label can run, but it cannot be registered in the org's
	// DERP map (region code is "self-"+label) and its usage reports have no
	// self-<label> region to attribute to — so no mesh node will ever home on
	// it. Warn loudly rather than start a relay nobody can reach.
	if cfg.ServesMesh() && cfg.Mesh.Label == "" {
		logger.Warn("relay role has no mesh.label: the relay runs but cannot be registered in the DERP map or reported for usage — set mesh.label")
	}

	logger.Info("starting calabi-edge",
		"version", version,
		"node_label", cfg.NodeLabel,
		"region", cfg.Region,
		"control_addr", cfg.Tunnel.ControlAddr(),
		"http_addr", cfg.Tunnel.HTTPAddr(),
		"base_domain", cfg.Tunnel.BaseDomain,
		"mode", func() string {
			if cfg.IsStandaloneMode() {
				return "standalone"
			}
			return "platform"
		}(),
	)

	ctrlCert, err := resolveControlCert(cfg)
	if err != nil {
		return fmt.Errorf("tls bootstrap: %w", err)
	}
	switch {
	case ctrlCert.ephemeral:
		logger.Warn("control listener: a new self-signed certificate at every start (no state.dir, no tunnel.control_cert_pem) — clients cannot pin it; set state.dir",
			"fingerprint", ctrlCert.pin())
	case ctrlCert.fresh:
		logger.Info("control listener: generated a self-signed certificate; clients pin its fingerprint",
			"cert", ctrlCert.source, "fingerprint", ctrlCert.pin())
	default:
		logger.Info("control listener certificate", "cert", ctrlCert.source, "fingerprint", ctrlCert.pin())
	}
	tlsCfg := &tls.Config{
		// GetCertificate rather than a static Certificates slice: a certificate
		// held in files is rotated under this process (a BYOI node renews its
		// own with 30 days left of 90) and nothing restarts the edge when it is.
		// See controlCert.certificate.
		GetCertificate: ctrlCert.certificate,
		MinVersion:     tls.VersionTLS13,
		NextProtos:     []string{"calabi/1"},
	}

	obs := observability.New(logger, observability.Options{
		Service:   "calabi-edge",
		Version:   version,
		AdminAddr: cfg.Admin.Addr,
	})
	metricsSet := metrics.New(obs.Registry())

	r := router.New()
	mgr := session.NewManager(logger, metricsSet)
	domains := router.NewSubdomainAllocator(cfg.Tunnel.BaseDomain)
	// Persist the seq counter across restarts when state.dir is
	// configured (recommended). Without it, a fresh boot would rewind
	// to u000001 and collide with rows still in tunnel-svc — Claim
	// returns AlreadyExists, then Persist falls into the custom-domain
	// path demanding `calabi domains create ...`. With the file-backed
	// counter, restart picks up at u<last+1> with no extra bookkeeping.
	if cfg.State.Dir != "" {
		seqPath := filepath.Join(cfg.State.Dir, "subdomain.seq")
		if err := domains.UsePersistentSeq(seqPath, logger); err != nil {
			logger.Warn("subdomain seq persistence disabled; falling back to time-seeded counter",
				"path", seqPath, "err", err)
			domains.Seed(uint64(time.Now().Unix() % 1_000_000))
		} else {
			logger.Info("subdomain seq persisted", "path", seqPath)
		}
	} else {
		// No state dir → ugly-but-collision-free time-based offset.
		// See StateConfig docs for the recommended fix.
		domains.Seed(uint64(time.Now().Unix() % 1_000_000))
	}
	ports := router.NewPortPool(20000, 20999)

	// Port-pool utilization metric (2026-06-11): TCP/UDP tunnels each bind a
	// port from this finite pool (capped per-org by max_port_tunnels). Surface
	// in-use vs capacity as GaugeFuncs (read lazily on scrape) so ops can alert
	// before an edge exhausts its range.
	obs.Registry().MustRegister(
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "calabi_edge_port_pool_in_use",
			Help: "TCP/UDP remote ports currently occupied (allocated + boot-reserved).",
		}, func() float64 { return float64(ports.InUse()) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "calabi_edge_port_pool_capacity",
			Help: "Total TCP/UDP remote ports in this edge's range.",
		}, func() float64 { return float64(ports.Capacity()) }),
	)

	ctx, cancel := signal.NotifyContext(context.Background(),
		syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	// edgeID is this node's numeric self-id: the config-svc route filter, the
	// mesh resolver, the session-evict subject and the port-claim seed all
	// key on it, and every one of them compares against control-plane data
	// stamped from this node's CERTIFICATE. On a node wired to a control plane
	// cfg.EdgeNodeID therefore comes from that certificate too (see
	// config/certidentity.go) and the two cannot disagree.
	//
	// Zero means nobody assigned one: a standalone / dev edge, legitimately, or
	// a bff-edge node whose certificate could not be read — which
	// resolveCertIdentity has already warned about by the time we get here. The
	// hash keeps such a node internally consistent (it is the only one using
	// the number) without pretending it is anybody in particular.
	edgeID := cfg.EdgeNodeID
	if edgeID == 0 {
		edgeID = hashNodeIDForConfig(cfg.NodeLabel)
		// The hash always lands in the >= 1e9 BYOI reserved range, which
		// bff-console's /v1/edges hides from every client — fine for a node no
		// control plane knows about, wrong for one that should have had an
		// identity and did not.
		if cfg.MultiRegion.IsBFFEdge() {
			logger.Warn("no edge_node_id: this node's certificate did not give one, so it is running under a hash of node_label that no client can see",
				"node_label", cfg.NodeLabel, "derived_edge_node_id", edgeID)
		}
	}

	registrar := newRouterBridge(r, logger, metricsSet, metricsSet, acceptsTLSPassthrough(cfg))

	// presence-kick channel. The control listener pushes on session
	// close → the (platform) presence reporter drains it next select iteration
	// → identity-svc sees the device gone within seconds. Buffer of 32 absorbs
	// a brief storm of closes; a dropped kick is caught by the next regular
	// tick, so the contract degrades to "back to old behaviour", not "stale
	// forever". Created here in the core because the listener's OnSessionGone
	// hook feeds it; the platform reporter on the other end is optional.
	presenceKick := make(chan struct{}, 32)

	// global backpressure (2026-06-11): process-wide, org-agnostic
	// ceilings that protect THIS box regardless of how per-org caps sum up.
	// Opt-in via env (0/unset = unlimited, so dev behaves as before):
	//   EDGE_GLOBAL_MAX_CONNS            total concurrent visitor connections
	//   EDGE_GLOBAL_ACCEPT_RATE_PER_SEC  total new connections/sec accepted
	// On trip the listeners shed (close/drop). Core (env-driven) — independent
	// of the per-org, quota-fed limiters which the platform layer wires.
	gMaxConns := envInt64(logger, "EDGE_GLOBAL_MAX_CONNS")
	gAcceptRate := envInt64(logger, "EDGE_GLOBAL_ACCEPT_RATE_PER_SEC")
	globalLimiter := ratelimit.NewGlobalLimiter(gMaxConns, gAcceptRate)
	registrar.glob = globalLimiter
	if globalLimiter.Configured() {
		logger.Info("global backpressure wired",
			"max_conns", gMaxConns, "accept_rate_per_sec", gAcceptRate)
	}

	// Control-plane wiring. The platform build dials identity / tunnel / quota /
	// cert / config / usage / bff-edge and returns the deps below; a self-hosted node
	// build returns an all-nil bundle (data plane only). run() never imports a
	// platform package — it only consumes the returned interfaces.
	deps, err := wirePlatform(ctx, logger, platformInputs{
		cfg:            cfg,
		mgr:            mgr,
		domains:        domains,
		ports:          ports,
		registrar:      registrar,
		edgeID:         edgeID,
		presenceKick:   presenceKick,
		relayCert:      ctrlCert.certificate,
		tlsPassthrough: acceptsTLSPassthrough(cfg),
	})
	if err != nil {
		return err
	}
	defer closeAll(deps.closers)

	// How a client gets in: on the platform, the identity bff-edge verifies; on
	// a standalone edge, the grant its coordinator signed, checked against the
	// coordinator's key.
	// The static token table that used to sit between the two is gone.
	coordKey, err := loadCoordPubKey(ctx, cfg, logger)
	if err != nil {
		return err
	}
	var verifier session.TokenVerifier
	var grants session.GrantAuth
	switch {
	case deps.verifier != nil:
		verifier = deps.verifier
	case coordKey != nil:
		g := coordGrants{pub: coordKey, host: cfg.Public.Host}
		if cfg.ServesTunnels() {
			g.registry, err = newEndpointRegistry(logger, os.Getenv("CALABI_EDGE_REGISTRY_URL"),
				os.Getenv("CALABI_EDGE_REGISTRY_TOKEN_FILE"), os.Getenv("CALABI_EDGE_REGISTRY_PIN"))
			if err != nil {
				return err
			}
			if g.registry != nil {
				go g.registry.run(ctx)
			}
		}
		grants = g
		logger.Info("devices are accepted by their coordinator's grants",
			"coord_pubkey", base64.StdEncoding.EncodeToString(coordKey))
	case cfg.ServesTunnels():
		// ValidateClientAuth refuses this configuration; this is the backstop.
		return errors.New("no way to accept a client: no control plane (bff-edge) and no coordinator key")
	}

	// Effective "trust client-supplied security policy" decision. Standalone
	// normalization above already guarantees a standalone edge has no control
	// plane wired; the self-hosted build additionally compiles none in. We still
	// derive the decision through TrustsClientPolicy(deps.controlPlaneWired) as
	// defense in depth — if a control plane is wired the guard refuses to trust.
	trustClientPolicy := cfg.TrustsClientPolicy(deps.controlPlaneWired)
	if trustClientPolicy {
		logger.Info("standalone mode: trusting client-supplied per-proxy security policy")
	}

	// Org-wide bandwidth buckets.
	// Process-global and reference-counted by session: every tunnel of one org
	// on this edge draws from the same bucket, on top of its own per-tunnel
	// one. Always constructed — it costs an empty map, and a nil registry
	// would silently mean "no org tier" on an edge that does have quota.
	orgBandwidth := ratelimit.NewOrgRegistry()

	ctrl := listener.NewControl(logger, listener.ControlOptions{
		Addr:     cfg.Tunnel.ControlAddr(),
		TLS:      tlsCfg,
		ServerID: cfg.NodeLabel,
		Region:   cfg.Region,
		// surface base_domain to daemons so they render TCP/UDP
		// public addrs as `<base>:<port>` instead of the dev-confusing
		// `localhost:<port>`. Reuses HTTPListener.BaseDomain since TCP and
		// HTTP traffic both terminate on the same edge IP — a separate
		// tcp.<base> CNAME is fine but isn't needed for the URL display.
		BaseDomain:         cfg.Tunnel.BaseDomain,
		HTTPPort:           portFromAddr(cfg.Tunnel.HTTPAddr()),
		HTTPSPort:          portFromAddr(cfg.Tunnel.HTTPSAddr()),
		TrustClientPolicy:  trustClientPolicy,
		Manager:            mgr,
		Verifier:           verifier,
		Grants:             grants,
		Registrar:          registrar,
		Domains:            domains,
		Ports:              ports,
		Persister:          deps.persister,
		Router:             r,
		Observer:           metricsSet,
		BandwidthResolver:  deps.bandwidthResolver,
		OrgBandwidth:       orgBandwidth,
		ConnGuardInstaller: deps.connGuard,
		OnlineCapAdmit:     deps.onlineCap,
		PostHandshake:      deps.postHandshake,
		OnSessionGone: func() {
			// Non-blocking: if the buffer is full, the next regular
			// tick still catches the change.
			select {
			case presenceKick <- struct{}{}:
			default:
			}
		},
	})
	http := listener.NewHTTP(logger, listener.HTTPOptions{
		Addr:                  cfg.Tunnel.HTTPAddr(),
		Router:                r,
		Observer:              metricsSet,
		MeshResolver:          deps.meshResolver,
		SelfEdgeID:            edgeID,
		GlobalLimiter:         globalLimiter,
		ACMEChallengeResolver: deps.acmeChallengeResolver,
	})
	sni := listener.NewSNI(logger, listener.SNIOptions{
		Addr:          cfg.Tunnel.SNIAddr(),
		Router:        r,
		Observer:      metricsSet,
		MeshResolver:  deps.meshResolver,
		SelfEdgeID:    edgeID,
		GlobalLimiter: globalLimiter,
	})
	// peer-forward listener (owner side). Binds the VPC-internal
	// peer_forward.forward_addr and serves visitor connections relayed by a
	// same-region peer for tunnels THIS edge owns. Empty addr (peer
	// forwarding disabled / single-edge region) makes Run a no-op.
	forward := listener.NewForward(logger, listener.ForwardOptions{
		Addr:     cfg.Tunnel.PeerForward.ForwardAddr,
		Router:   r,
		Observer: metricsSet,
	})
	if cfg.PeerForwardEnabled() {
		logger.Info("edge mesh enabled",
			"forward_addr", cfg.Tunnel.PeerForward.ForwardAddr,
			"advertise_addr", cfg.Tunnel.PeerForward.AdvertiseAddr)
	}

	// HTTPS terminator: compose the platform cert-svc source (deps.getCertificate,
	// nil when self-hosted / no cert-svc) with the core self-signed wildcard dev
	// fallback. Returns an addr-less no-op listener when HTTPS is disabled.
	//
	// On a node that serves one organization the same port also passes TLS
	// through: a ClientHello for an sni tunnel's name goes to the sni
	// listener's own handling, untouched (tlsPassthroughOn443).
	var passthrough listener.PassthroughFunc
	if tlsPassthroughOn443(cfg) {
		passthrough = sni.ServePeeked
	}
	httpsListener, err := buildHTTPSListener(logger, cfg, r, metricsSet,
		deps.getCertificate, deps.meshResolver, edgeID, globalLimiter, passthrough)
	if err != nil {
		return err
	}

	// fsnotify hot-reload of the edge.yaml. Whitelist:
	// base_domain. Any other field change is refused with a logged warning
	// until the operator restarts. cfg must be exactly what
	// config.LoadEffective returned above: it is the baseline every reload is
	// diffed against.
	reloader := configreload.New(*configPath, cfg, &hotReloadApplier{
		domains: domains,
		logger:  logger,
	}, logger)

	// Everything long-lived this process runs, in one list: superviseTasks
	// starts them and ends the process when the first one returns, or when a
	// signal asks it to stop.
	var tasks []namedRunner
	// Tunnel datapath — started only for role tunnel/both. For role=mesh
	// these listeners are built above but never bind a port, so a relay-only node
	// serves no tunnels. Empty role ⇒ ServesTunnels()=true ⇒ every existing edge is
	// unchanged.
	if cfg.ServesTunnels() {
		tasks = append(tasks,
			namedRunner{"control", ctrl.Run},
			namedRunner{"http", http.Run},
			namedRunner{"https", httpsListener.Run},
			namedRunner{"sni", sni.Run},
			namedRunner{"forward", forward.Run},
		)
	}
	// Relay-only: state the isolation claim in the log so it can be checked
	// against reality (`ss -ltnp` should show ONLY these two ports). Since the
	// standalone derp-node binary was retired this is what replaces "you can see
	// it is a different process" — see internal/config/roleguard.go.
	if cfg.ServesMesh() && !cfg.ServesTunnels() {
		logger.Info("relay-only node: NO tunnel listener bound; this process serves the mesh relay data port (TLS or plaintext, the relay's own) and the STUN responder only",
			"derp_port", cfg.Mesh.RelayDERPPort(), "stun_port", cfg.Mesh.RelaySTUNPort())
	}
	// Mesh-relay datapath — started for role relay/both. Ciphertext-only, isolated
	// from the tunnel's TLS termination; its own TLS toward the
	// devices is relaytls.go.
	if cfg.ServesMesh() {
		// The relay checks the same coordinator's grants; a key read from a file
		// is handed to it here rather than written into cfg, which is the
		// hot-reload baseline.
		relayCfg := cfg.Mesh
		if coordKey != nil {
			relayCfg.CoordPubKey = base64.StdEncoding.EncodeToString(coordKey)
		}
		// A node's own relay on calabi.net admits its organization's devices
		// only: the one its certificate names, by the key its registration
		// returns (deps.relayAdmission, nil for every other relay).
		wiring := relayWiring{
			reporter:  deps.relayReporter,
			rate:      deps.relayRate,
			admission: deps.relayAdmission,
			org:       cfg.OrgID,
			// The relay port presents the same certificate as the control
			// listener, followed through renewals the same way (relaytls.go).
			cert: ctrlCert.certificate,
		}
		tasks = append(tasks, namedRunner{"relay", func(ctx context.Context) error {
			return runRelay(ctx, relayCfg, logger, wiring)
		}})
	}
	tasks = append(tasks,
		namedRunner{"admin", obs.Run},
		namedRunner{"configreload", reloader.Run},
	)
	// Platform background goroutines (usage / access / deny-sweeper / presence /
	// edge-registrar / evict, plus the cert renewer, mesh resolver and relay
	// registrar where they apply) — see wirePlatform.
	tasks = append(tasks, deps.runners...)

	return superviseTasks(ctx, logger, obs.SetReady, tasks)
}

// buildHTTPSListener composes the HTTPS terminator. The platform cert-svc
// source (certFromPlatform, may be nil) is tried first; a self-signed wildcard
// for cfg.Tunnel.BaseDomain is the dev/standalone fallback. Mirrors the pre-split
// inline logic exactly: cert-svc + self-signed (dev), cert-svc only (prod),
// self-signed only (standalone), or an addr-less no-op listener when HTTPS is
// disabled. The self-signed path is CORE so a self-hosted / standalone edge can
// terminate HTTPS without cert-svc.
func buildHTTPSListener(
	logger *slog.Logger,
	cfg config.Config,
	r *router.Router,
	metricsSet *metrics.Set,
	certFromPlatform func(*tls.ClientHelloInfo) (*tls.Certificate, error),
	meshResolver listener.OwnerResolver,
	edgeID int64,
	globalLimiter *ratelimit.GlobalLimiter,
	passthrough listener.PassthroughFunc,
) (*listener.HTTPS, error) {
	if cfg.Tunnel.HTTPSAddr() == "" {
		// Pass an addr-less listener so the goroutine slot stays uniform.
		return listener.NewHTTPS(logger, listener.HTTPSOptions{}), nil
	}

	// loadSelfSigned builds (or loads from state.dir) a cached self-signed
	// wildcard cert for HTTP.BaseDomain. Dev / standalone only.
	loadSelfSigned := func() (*tls.Certificate, error) {
		certPath, keyPath := "", ""
		if cfg.State.Dir != "" {
			certPath = filepath.Join(cfg.State.Dir, "edge-https.crt")
			keyPath = filepath.Join(cfg.State.Dir, "edge-https.key")
		}
		cert, certErr := tlsutil.LoadOrGenerateWildcard(certPath, keyPath, cfg.Tunnel.BaseDomain)
		if certErr != nil {
			return nil, certErr
		}
		cached := cert
		return &cached, nil
	}

	var getCert func(*tls.ClientHelloInfo) (*tls.Certificate, error)
	switch {
	case certFromPlatform != nil && cfg.Tunnel.HTTPSSelfSigned && cfg.Tunnel.BaseDomain != "":
		// Dev (multi-edge / bff-edge): serve cert-svc certs when the bridge has
		// one for the requested SNI, else fall back to a self-signed wildcard so
		// HTTPS works locally without provisioning a real cert. Gated by
		// https.self_signed — NEVER enable in prod (see HTTPSListener doc).
		fallback, certErr := loadSelfSigned()
		if certErr != nil {
			return nil, fmt.Errorf("https self-signed wildcard cert: %w", certErr)
		}
		getCert = func(hi *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if c, err := certFromPlatform(hi); err == nil {
				return c, nil
			}
			return fallback, nil
		}
		logger.Warn("https listener: cert-svc certs + self-signed wildcard fallback (dev only)",
			"addr", cfg.Tunnel.HTTPSAddr(), "base_domain", cfg.Tunnel.BaseDomain)
	case certFromPlatform != nil:
		// Production path: real certs streamed from cert-svc, hot rotated as new
		// orgs/domains come online.
		getCert = certFromPlatform
	case cfg.Tunnel.BaseDomain != "":
		// Dev / standalone path: self-signed wildcard for the base domain.
		// Cached under state.dir so the trust-store import survives restarts;
		// without state.dir the cert is regenerated each boot.
		cached, certErr := loadSelfSigned()
		if certErr != nil {
			return nil, fmt.Errorf("https self-signed wildcard cert: %w", certErr)
		}
		getCert = func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return cached, nil }
		logger.Warn("https listener using self-signed wildcard cert (dev fallback)",
			"addr", cfg.Tunnel.HTTPSAddr(),
			"base_domain", cfg.Tunnel.BaseDomain,
			"hint", "import the generated edge-https.crt under state.dir into your OS trust store to silence browser warnings")
	default:
		return nil, fmt.Errorf("config error: https.addr=%q requires either cert.addr (prod) or http.base_domain (dev self-signed)", cfg.Tunnel.HTTPSAddr())
	}

	return listener.NewHTTPS(logger, listener.HTTPSOptions{
		Addr:           cfg.Tunnel.HTTPSAddr(),
		Router:         r,
		Observer:       metricsSet,
		GetCertificate: getCert,
		MeshResolver:   meshResolver,
		SelfEdgeID:     edgeID,
		GlobalLimiter:  globalLimiter,
		Passthrough:    passthrough,
	}), nil
}

// hotReloadApplier wires the configreload package's whitelist callback to the
// subdomain allocator.
type hotReloadApplier struct {
	domains *router.SubdomainAllocator
	logger  *slog.Logger
}

func (a *hotReloadApplier) ApplyBaseDomain(base string) {
	old := a.domains.Base()
	if old == base {
		return
	}
	a.domains.SetBase(base)
	a.logger.Info("reload: base_domain", "old", old, "new", base)
}

// routerBridge implements session.ProxyRegistrar against *router.Router.
// It also owns the side-effect of opening per-proxy sockets (TCP / UDP).
//
// HTTP and SNI proxies don't need a per-proxy socket — the global HTTP
// (Host-routed) and SNI (server_name-routed) listeners handle them. The
// bridge just registers the route and returns nil for Listener.
type routerBridge struct {
	r      *router.Router
	logger *slog.Logger
	tcpObs listener.TCPObserver
	udpObs listener.UDPObserver
	// glob is the process-wide backpressure, passed to each
	// per-proxy TCP/UDP listener so their accept paths shed under machine
	// pressure. Set in run() after the limiter is built (registrar is
	// constructed earlier); nil = unlimited.
	glob *ratelimit.GlobalLimiter
	// sniIngress: can a TLS passthrough visitor reach this node at all
	// (acceptsTLSPassthrough; fixed for the process — none of its inputs is
	// hot-reloaded). False makes RegisterSNI refuse rather than file a route
	// nothing reads. See session.ErrSNIIngressOff.
	sniIngress bool
}

// newRouterBridge is run()'s constructor for the bridge, kept separate so a
// test builds it the same way.
func newRouterBridge(r *router.Router, logger *slog.Logger, tcpObs listener.TCPObserver, udpObs listener.UDPObserver, sniIngress bool) *routerBridge {
	return &routerBridge{r: r, logger: logger, tcpObs: tcpObs, udpObs: udpObs,
		sniIngress: sniIngress}
}

// tlsPassthroughOn443 reports whether this node passes TLS through on its
// HTTPS port: only a node that
// serves ONE organization — a self-hosted node, whose certificate names its org
// (cfg.OrgID), or a standalone node. A platform node serves every org; handing
// its port 443 to whoever registers a name there first is what this must never
// do.
func tlsPassthroughOn443(cfg config.Config) bool {
	return cfg.Tunnel.HTTPSAddr() != "" && (cfg.OrgID > 0 || cfg.IsStandaloneMode())
}

// acceptsTLSPassthrough reports whether a TLS passthrough (sni) visitor can
// reach this node at all: through the HTTPS port as above, or the dedicated
// sni_port listener. It decides whether sni tunnels may register here, and it
// is what the node reports to the edge directory (tls_passthrough), so the
// console offers TLS endpoints only on nodes that will serve them.
func acceptsTLSPassthrough(cfg config.Config) bool {
	return cfg.Tunnel.SNIAddr() != "" || tlsPassthroughOn443(cfg)
}

func (b *routerBridge) RegisterHTTP(domain string, sess *session.Session, proxyID string) error {
	return b.r.RegisterHTTP(domain, sess, sess.ID, proxyID)
}

func (b *routerBridge) RegisterSNI(domain string, sess *session.Session, proxyID string) error {
	if !b.sniIngress {
		return session.ErrSNIIngressOff
	}
	return b.r.RegisterSNI(domain, sess, sess.ID, proxyID)
}

func (b *routerBridge) RegisterTCP(port uint32, sess *session.Session, proxyID string) (io.Closer, error) {
	if err := b.r.RegisterTCP(port, sess, sess.ID, proxyID); err != nil {
		return nil, err
	}
	ln, err := listener.StartTCPProxy(b.logger, port, sess, proxyID, b.tcpObs, b.glob)
	if err != nil {
		// Roll back the route registration if the listener fails to bind.
		b.r.UnregisterByProxyID(proxyID)
		return nil, err
	}
	return ln, nil
}

func (b *routerBridge) RegisterUDP(port uint32, sess *session.Session, proxyID string) (io.Closer, error) {
	if err := b.r.RegisterUDP(port, sess, sess.ID, proxyID); err != nil {
		return nil, err
	}
	ln, err := listener.StartUDPProxy(b.logger, port, sess, proxyID, b.udpObs, b.glob)
	if err != nil {
		b.r.UnregisterByProxyID(proxyID)
		return nil, err
	}
	return ln, nil
}

func (b *routerBridge) UnregisterByProxyID(proxyID string) {
	b.r.UnregisterByProxyID(proxyID)
}

func newLogger(c config.LogConfig) *slog.Logger {
	level := slog.LevelInfo
	switch strings.ToLower(c.Level) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	handlerOpts := &slog.HandlerOptions{Level: level}
	var h slog.Handler
	if strings.ToLower(c.Format) == "json" {
		h = slog.NewJSONHandler(os.Stdout, handlerOpts)
	} else {
		h = slog.NewTextHandler(os.Stdout, handlerOpts)
	}
	return slog.New(h)
}

// hashNodeIDForConfig mirrors tunnelstore.hashToID so the same edge_node_id
// is used in both tunnel-svc and config-svc registrations.
func hashNodeIDForConfig(label string) int64 {
	if label == "" {
		return 1
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(label))
	v := int64(h.Sum64() & 0x7fffffffffffffff)
	if v == 0 {
		v = 1
	}
	return v
}

// onlineCapAdapter implements listener.OnlineCapAdmit by combining
// identity-svc (current online count) + quota-svc (the configured
// limit). Both upstreams MUST be wired — if either is nil the adapter
// returns Allowed=true so the edge keeps working in dev modes that
// don't bring up the full control plane.
//
// Fail-closed policy: the adapter returns Allowed=false on any
// transport / parse error. Admitting on error silently breaks the
// cap; we'd rather see a bug report ("can't connect") than a quota
// leak in the wild.
//
// Defined in the core (no platform import) so admit_test.go can exercise
// it without the platform build tag; the platform wiring feeds it the real
// identity / quota clients via the narrow interfaces below.
type onlineCapAdapter struct {
	identityCli onlineCapIdentity
	quotaCli    onlineCapQuota
	logger      *slog.Logger
}

// onlineCapIdentity is the bit of *identity.Verifier the adapter
// uses. Narrow interface so we can fake it in tests without dragging
// in the full identity client.
type onlineCapIdentity interface {
	GetOrgOnlineCount(ctx context.Context, orgID int64) (int32, error)
}

// onlineCapQuota narrows *quotaclient.Client to just the call we need.
type onlineCapQuota interface {
	OnlineClientLimit(ctx context.Context, orgID int64) (int64, error)
}

func (a *onlineCapAdapter) AdmitNewSession(ctx context.Context, tenantID string) listener.AdmitDecision {
	if a == nil || a.identityCli == nil || a.quotaCli == nil {
		// Adapter not fully wired — admit. The dev shortcut path
		// (no quota / no identity) lands here.
		return listener.AdmitDecision{Allowed: true, Limit: -1}
	}
	orgID, err := strconvAtoi64(tenantID)
	if err != nil || orgID <= 0 {
		// Non-numeric tenant (static-YAML dev tokens) — these clients
		// never had a real org row, so there's nothing meaningful to
		// gate against. Admit. The presence reporter will also stamp
		// org_id=0 on these rows so they don't pollute the per-org
		// count anyway.
		return listener.AdmitDecision{Allowed: true, Limit: -1}
	}

	limit, lerr := a.quotaCli.OnlineClientLimit(ctx, orgID)
	if lerr != nil {
		a.logger.Warn("online-cap: quota lookup failed, refusing session",
			"org_id", orgID, "err", lerr)
		return listener.AdmitDecision{
			Allowed: false,
			Reason:  "quota lookup failed; please retry shortly",
		}
	}
	if limit < 0 {
		// Unlimited.
		return listener.AdmitDecision{Allowed: true, Limit: -1}
	}

	current, cerr := a.identityCli.GetOrgOnlineCount(ctx, orgID)
	if cerr != nil {
		a.logger.Warn("online-cap: presence lookup failed, refusing session",
			"org_id", orgID, "err", cerr)
		return listener.AdmitDecision{
			Allowed: false,
			Reason:  "presence lookup failed; please retry shortly",
		}
	}
	if int64(current)+1 > limit {
		return listener.AdmitDecision{
			Allowed: false,
			Current: current,
			Limit:   int32(limit),
			Reason:  fmt.Sprintf("您的套餐最多允许 %d 台客户端同时在线 (当前 %d)。请升级套餐或退出闲置客户端。", limit, current),
		}
	}
	return listener.AdmitDecision{
		Allowed: true,
		Current: current,
		Limit:   int32(limit),
	}
}

// bandwidthLookup is the narrow interface the adapter needs from the
// quota client. Both *quotaclient.Client and *quotaclient.CachedClient
// satisfy it, so the adapter compiles with or without the cache.
type bandwidthLookup interface {
	BandwidthLimitsBytesPerSec(ctx context.Context, orgID int64) (sustainedBps, peakBps int64)
	// OrgBandwidthLimitsBytesPerSec is the org-wide tier (2026-09-20). On the
	// cached client both methods read the same cached row, so asking for both
	// is one lookup.
	OrgBandwidthLimitsBytesPerSec(ctx context.Context, orgID int64) (sustainedBps, peakBps int64)
}

// quotaBandwidthAdapter bridges *quotaclient.Client (or its cached
// variant) to the listener.BandwidthResolver interface. tenantID is
// the string form of org_id wire shape (identity-
// svc emits numeric org ids); non-numeric tenants
// resolve to 0 = unlimited.
//
// Core type (no platform import): the self-hosted build constructs it with a
// nil cli, which still honours the EDGE_DEBUG_BANDWIDTH_BPS dev override and
// otherwise reports "unlimited".
type quotaBandwidthAdapter struct {
	cli    bandwidthLookup
	logger *slog.Logger
}

func (a *quotaBandwidthAdapter) BandwidthLimitsBytesPerSec(ctx context.Context, tenantID, _ string) listener.BandwidthCaps {
	// Test-only override: EDGE_DEBUG_BANDWIDTH_BPS=N forces all sessions
	// to N bytes/sec sustained (no peak tier) regardless of tenant /
	// quota-svc. Used by the e2e to assert the limiter wires
	// through to io.Copy. It sets the PER-TUNNEL tier only — the e2e asserts
	// one tunnel's throughput, and leaving the org tier off keeps the
	// override's meaning unchanged now that there are two tiers.
	if dbg := os.Getenv("EDGE_DEBUG_BANDWIDTH_BPS"); dbg != "" {
		if n, err := strconvAtoi64(dbg); err == nil && n > 0 {
			return listener.BandwidthCaps{Sustained: n}
		}
	}
	if a == nil || a.cli == nil {
		return listener.BandwidthCaps{}
	}
	orgID, err := strconvAtoi64(tenantID)
	if err != nil || orgID <= 0 {
		// Static-YAML / dev tenants like "dev" / "e2e" never had a real
		// org row; nothing to look up.
		return listener.BandwidthCaps{}
	}
	sustained, peak := a.cli.BandwidthLimitsBytesPerSec(ctx, orgID)
	orgSustained, orgPeak := a.cli.OrgBandwidthLimitsBytesPerSec(ctx, orgID)
	return listener.BandwidthCaps{
		Sustained:    sustained,
		Peak:         peak,
		OrgSustained: orgSustained,
		OrgPeak:      orgPeak,
	}
}

// connLimitsLookup is the slice of the quota client the conn-guard needs.
// Both *quotaclient.Client and *quotaclient.CachedClient satisfy it.
type connLimitsLookup interface {
	ConnLimits(ctx context.Context, orgID int64) (maxConns, tcpRatePerMin, httpRatePerMin int64)
	DailyLimits(ctx context.Context, orgID int64) (dailyTCPConns, dailyHTTPReqs int64)
}

// connGuardAdapter implements listener.ConnGuardInstaller (anti-abuse, 2026-06-11).
// At handshake it resolves the session's org
// connection caps from quota-svc and installs a *session.ConnGuard
// pointing at the process-global limiters.
//
// Degrades open: non-numeric tenants (static-YAML dev) are left
// unguarded, and the quota client returns zeros (= unlimited) on any
// lookup error — so a quota-svc hiccup never blocks a paying user's
// visitors. SetCap / SetRatePerMin treat 0 as "unlimited for this org".
//
// Core type (ratelimit is core); the platform wiring constructs it with the
// process-global limiters + the quota client. The self-hosted build leaves
// connGuard nil entirely (no per-org caps without quota-svc).
type connGuardAdapter struct {
	conns     *ratelimit.ConnLimiter
	httpRate  *ratelimit.RateLimiter
	tcpRate   *ratelimit.RateLimiter
	tcpDaily  *ratelimit.DailyCounter
	httpDaily *ratelimit.DailyCounter
	quota     connLimitsLookup
	logger    *slog.Logger
}

func (a *connGuardAdapter) InstallConnGuard(ctx context.Context, sess *session.Session, tenantID string) {
	if a == nil || a.quota == nil {
		return
	}
	orgID, err := strconvAtoi64(tenantID)
	if err != nil || orgID <= 0 {
		// Static-YAML / dev tenants never had a real org row — nothing to
		// gate against. Leave the session unguarded.
		return
	}
	maxConns, tcpRPM, httpRPM := a.quota.ConnLimits(ctx, orgID)
	dailyTCP, dailyHTTP := a.quota.DailyLimits(ctx, orgID)
	// Hot-update the per-org caps on the process-global limiters (shared
	// across every session of this org). 0 == unlimited on each setter.
	a.conns.SetCap(orgID, maxConns)
	a.tcpRate.SetRatePerMin(orgID, tcpRPM)
	a.httpRate.SetRatePerMin(orgID, httpRPM)
	a.tcpDaily.SetLimit(orgID, dailyTCP)
	a.httpDaily.SetLimit(orgID, dailyHTTP)
	sess.SetConnGuard(&session.ConnGuard{
		OrgID:     orgID,
		Conns:     a.conns,
		HTTPRate:  a.httpRate,
		TCPRate:   a.tcpRate,
		TCPDaily:  a.tcpDaily,
		HTTPDaily: a.httpDaily,
	})
	if maxConns > 0 || tcpRPM > 0 || httpRPM > 0 || dailyTCP > 0 || dailyHTTP > 0 {
		a.logger.Debug("conn guard installed",
			"org", orgID, "max_conns", maxConns,
			"tcp_rate_per_min", tcpRPM, "http_rate_per_min", httpRPM,
			"daily_tcp_conns", dailyTCP, "daily_http_reqs", dailyHTTP)
	}
}

// envInt64 reads a non-negative int64 from env var `key`. Unset / 0 /
// invalid returns 0 (treated as "unlimited" by the global limiter). A
// non-numeric value is logged and ignored. Used for the global
// backpressure ceilings (EDGE_GLOBAL_MAX_CONNS / _ACCEPT_RATE_PER_SEC).
func envInt64(logger *slog.Logger, key string) int64 {
	v := os.Getenv(key)
	if v == "" {
		return 0
	}
	n, err := strconvAtoi64(v)
	if err != nil || n < 0 {
		logger.Warn("ignoring invalid env value", "key", key, "value", v)
		return 0
	}
	return n
}

// strconvAtoi64 is a tiny shim so we don't drag strconv into the main
// imports for one call site.
func strconvAtoi64(s string) (int64, error) {
	if s == "" {
		return 0, fmt.Errorf("empty")
	}
	var n int64
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("non-numeric tenant id")
		}
		n = n*10 + int64(c-'0')
	}
	return n, nil
}

// portFromAddr extracts the numeric port from a listen address like ":8080" or
// "0.0.0.0:8443"; returns 0 if empty or unparseable. Used to advertise the
// edge's public HTTP/HTTPS ports in AUTH_RESP.
func portFromAddr(addr string) uint32 {
	if addr == "" {
		return 0
	}
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p < 0 || p > 65535 {
		return 0
	}
	return uint32(p)
}
