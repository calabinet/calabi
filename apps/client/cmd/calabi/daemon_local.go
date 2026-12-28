// daemon_local.go — `calabi daemon --local --config calabi.yaml`.
//
// The LOCAL supervisor daemon: one process that establishes N tunnels from a
// local YAML config against your own edge, applies each tunnel's security
// policy locally (bcrypt'd, sent in NEW_PROXY), and auto-reconnects on drop.
// Unlike the platform-sync daemon it does NOT report presence, register the
// device, sync with bff-console, or claim CONFIG_PUSH-ed tunnels — it is the
// self-hoster's ngrok.yml-style runner.
//
// Routing: runDaemon hands off here when `--local` is passed or the client is
// in standalone mode.
// The local config's security blocks only take effect against an edge running
// `mode: standalone` (the self-hosted edge always does) — a managed/BYOI edge
// ignores client-supplied policy by design.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/creds"
	"github.com/calabinet/calabi/apps/client/internal/localweb"
	"github.com/calabinet/calabi/apps/client/internal/mesh"
	"github.com/calabinet/calabi/apps/client/internal/platform/statusapi"
	"github.com/calabinet/calabi/apps/client/internal/probe"
	cruntime "github.com/calabinet/calabi/apps/client/internal/runtime"
	"github.com/calabinet/calabi/apps/client/internal/session"
	"github.com/calabinet/calabi/apps/client/internal/status"
	"github.com/calabinet/calabi/apps/client/internal/transport"
	proto "github.com/calabinet/calabi/pkg/protocol"
	"gopkg.in/yaml.v3"
)

// daemonIsLocal decides whether `calabi daemon …` should run the LOCAL
// supervisor daemon instead of the platform-sync one: true when `--local` is
// present OR the client is in standalone mode (`calabi mode standalone` /
// CALABI_MODE=standalone). Shared by both deployments' runDaemon. Service
// subcommands (install/start/…) are routed before this is consulted.
func daemonIsLocal(args []string) bool {
	for _, a := range args {
		if a == "--local" || a == "-local" {
			return true
		}
	}
	return clientIsStandalone()
}

// localConfig is the on-disk YAML schema for the local supervisor daemon —
// the self-hosted analogue of ngrok.yml.
//
// Three blocks, and the order of the fields below is the order they are meant
// to be read in: WHICH SERVER this device belongs to, then the two data planes
// it may run once it is there (mesh, tunnels).
//
// It says nothing about the edge: a device gets the edge, its certificate and
// its sign-in from the self-hosted coordinator it joined.
// The settings that used to name
// the edge are refused in a hand-written file (removedEdgeKeys).
type localConfig struct {
	// Server is the coordinator this device joined and how it proves itself
	// there. It is NOT part of `mesh:`, and the reason is load-bearing rather
	// than tidy: `calabi http 8080` — a tunnel, no mesh anywhere — reaches its
	// edge by asking this coordinator (edge_dial.go). A machine that never turns
	// the mesh on still needs every field here, so nesting them under a block
	// named after the mesh made the tunnel path look optional when it is not.
	//
	// Until 2.0.0 these lived under `mesh:`. A file written that way still
	// loads (mergeServerBlock) and is rewritten into this shape the next time
	// anything saves it.
	Server serverConfig `yaml:"server,omitempty"`
	// Mesh is the WireGuard data plane only: whether to bring it up and how it
	// behaves. Which coordinator it registers with comes from Server.
	Mesh meshConfig `yaml:"mesh,omitempty"`
	// Tunnels has no omitempty: an empty list persists as `tunnels: []`, which is
	// a valid "connect, create tunnels in the console" config worth keeping explicit.
	Tunnels []localTunnelConfig `yaml:"tunnels"`
}

// serverConfig is the `server:` block: the coordinator, and this device's
// standing with it.
//
// These are the same settings meshConfig carries at runtime — meshConfig is the
// lease the daemon actually runs on, and the platform path builds one straight
// from creds with no file involved (daemon_mesh_platform.go). This type exists
// to give them a home in the FILE that matches what they do.
type serverConfig struct {
	Coord   string `yaml:"coord,omitempty"`    // coordinator host:port
	AuthKey string `yaml:"auth_key,omitempty"` // used on the first join only; afterwards the device key
	// Trust, Pins and CAFile say how the coordinator's certificate is checked:
	// "system", "pin" (with pins), "ca" (with ca_file), or unset to let the
	// daemon decide.
	Trust  string   `yaml:"trust,omitempty"`
	Pins   []string `yaml:"pins,omitempty"`
	CAFile string   `yaml:"ca_file,omitempty"`
	// Name is this device's name on the coordinator (default: the host name).
	// It is spent at registration, which happens whether or not the mesh runs —
	// which is why it belongs here and not with the mesh knobs.
	Name string `yaml:"name,omitempty"`
}

// mergeServerBlock folds the file's `server:` block into the runtime lease, so
// everything downstream keeps reading cfg.Mesh and nothing else has to know the
// file grew a second place to say "coord".
//
// Only the six settings that moved are named here (and in splitServerBlock,
// which is this inverted). Everything else stays in `mesh:` by not being
// mentioned — a whitelist of what to KEEP would silently strand every mesh
// field added after today.
func (c *localConfig) mergeServerBlock() {
	// The old shape is the fallback, never the winner: a file with both is one
	// the console half-rewrote, and `server:` is the half that is current.
	s := c.Server
	if s.Coord != "" {
		c.Mesh.Coord = s.Coord
	}
	if s.AuthKey != "" {
		c.Mesh.AuthKey = s.AuthKey
	}
	if s.Trust != "" {
		c.Mesh.Trust = s.Trust
	}
	if len(s.Pins) > 0 {
		c.Mesh.Pins = s.Pins
	}
	if s.CAFile != "" {
		c.Mesh.CAFile = s.CAFile
	}
	if s.Name != "" {
		c.Mesh.Name = s.Name
	}
	c.Server = serverConfig{} // the runtime reads Mesh; keep one truth in memory
}

// splitServerBlock is mergeServerBlock inverted, for writing: the file gets the
// new shape no matter which shape it was read from.
func (c *localConfig) splitServerBlock() {
	c.Server = serverConfig{
		Coord:   c.Mesh.Coord,
		AuthKey: c.Mesh.AuthKey,
		Trust:   c.Mesh.Trust,
		Pins:    c.Mesh.Pins,
		CAFile:  c.Mesh.CAFile,
		Name:    c.Mesh.Name,
	}
	c.Mesh.Coord, c.Mesh.AuthKey, c.Mesh.Trust = "", "", ""
	c.Mesh.Pins, c.Mesh.CAFile, c.Mesh.Name = nil, "", ""
}

// removedEdgeKeys are the top-level settings that named the edge and how to
// sign in to it, before the coordinator did.
//
// `server` is on this list as the SCALAR it used to be (`server: https://…`).
// It is now also the name of a block, so stripRemovedEdgeKeys checks the node's
// kind before taking it: a mapping is the current schema and is left alone.
var removedEdgeKeys = []string{"server", "token", "token_env", "insecure", "ca_file", "trust", "pins"}

// localTunnelConfig is one tunnel in the local config.
type localTunnelConfig struct {
	Name       string               `yaml:"name"`
	Type       string               `yaml:"type"`                // http | tcp | udp | sni
	Local      string               `yaml:"local"`               // host:port (bare port → 127.0.0.1:port)
	Domain     string               `yaml:"domain"`              // http / sni (full host; wins over subdomain)
	Subdomain  string               `yaml:"subdomain,omitempty"` // http/https prefix → <subdomain>.<edge base_domain>
	RemotePort uint32               `yaml:"remote_port"`         // tcp / udp
	Disabled   bool                 `yaml:"disabled,omitempty"`
	Security   *localSecurityConfig `yaml:"security,omitempty"`
	// SecurityConfigJSON is a raw {"security":{…}} blob (bcrypt'd). The local
	// console writes this form when it edits a tunnel's policy (round-trip-safe:
	// the structured `security` block can't be reconstructed once passwords are
	// hashed). Takes precedence over `security` when both are present.
	SecurityConfigJSON string `yaml:"security_config_json,omitempty"`
}

// localSecurityConfig mirrors the `calabi http --ip-allow/--basic-auth/…`
// flags so the YAML and the CLI build an identical config_json `security`
// block (passwords bcrypt'd locally at load).
type localSecurityConfig struct {
	IPAllow []string `yaml:"ip_allow"`
	IPDeny  []string `yaml:"ip_deny"`
	Rate    int      `yaml:"rate"`
	// HTTP-only (ignored — and rejected — on tcp/udp/sni):
	BasicAuth         []string `yaml:"basic_auth"` // "user:pass"
	SetHeader         []string `yaml:"set_header"` // "Name: Value"
	DelHeader         []string `yaml:"del_header"`
	OAuthProvider     string   `yaml:"oauth_provider"`
	OAuthClientID     string   `yaml:"oauth_client_id"`
	OAuthClientSecret string   `yaml:"oauth_client_secret"`
	OAuthAllowEmail   []string `yaml:"oauth_allow_email"`
	OAuthAllowDomain  []string `yaml:"oauth_allow_domain"`
	// File is an optional path to a full {"security":{…}} JSON blob the
	// fields above merge on top of.
	File string `yaml:"security_file"`
}

// runLocalDaemon is the entry point for `calabi daemon --local`, and for the
// daemon of a machine the console connected to a self-hosted server.
func runLocalDaemon(args []string) int {
	fs := flag.NewFlagSet("daemon --local", flag.ContinueOnError)
	_ = fs.Bool("local", false, "run the local supervisor daemon (this flag)")
	configPath := fs.String("config", envOr("CALABI_DAEMON_CONFIG", ""),
		"path to the daemon's YAML config (default: the one the console manages, in the data directory)")
	statusAddr := registerStatusAddrFlag(fs)
	if err := fs.Parse(reorderArgs(args, valueFlagsOf(fs))); err != nil {
		return 2
	}
	statusWarning, saErr := applyStatusAddr(*statusAddr)
	if saErr != nil {
		fmt.Fprintln(os.Stderr, "calabi daemon --local:", friendlyCLIError(saErr))
		return 2
	}
	// No --config: the console's own file
	// — what a machine connected to a self-hosted server from the console
	// runs, and what an unconfigured one starts from. It used to be an error.
	managed := *configPath == ""
	if managed {
		adoptLegacyManagedConfig(nil)
		*configPath = managedConfigPath()
	}
	// Held in this mode by the command line or the environment: the console
	// cannot switch this process to calabi.net.
	forced := os.Getenv("CALABI_MODE") != ""
	for _, a := range args {
		if a == "--local" || a == "-local" {
			forced = true
		}
	}

	cfg, dropped, err := loadLocalConfigOrEmpty(*configPath, managed)
	if err != nil {
		fmt.Fprintln(os.Stderr, "calabi daemon --local:", friendlyCLIError(err))
		return 1
	}
	// Zero tunnels is allowed: the daemon still establishes the control session
	// and serves the local console, where tunnels can be created live.

	logger := setupDaemonLogger()
	if statusWarning != "" {
		logger.Warn("console: " + statusWarning)
	}
	if len(dropped) > 0 {
		// The console wrote them, when a device had to be told its edge.
		logger.Warn("dropped settings this client no longer reads: the edge and how to sign in to it come from the self-hosted server this device joined",
			"settings", strings.Join(dropped, ", "), "config", *configPath)
		if err := writeLocalConfig(*configPath, *cfg); err != nil {
			logger.Warn("could not rewrite the config without them", "err", err)
		}
	}

	// Single-instance lock, shared with the platform daemon — only one calabi
	// daemon of either flavour may run per machine (they'd otherwise compete
	// for the same device id / port claims).
	lock, err := cruntime.AcquireDaemonLock()
	if err != nil {
		fmt.Fprintln(os.Stderr, "calabi daemon --local:", friendlyCLIError(err))
		fmt.Fprintln(os.Stderr, "  stop the other instance first, or use `calabi daemon stop`.")
		return 3
	}
	defer lock.Release()

	// Build the tunnel plan once: stable ids (config index) + normalized local
	// addr + bcrypt'd security blob. Invalid entries are dropped with a log so
	// one bad tunnel doesn't sink the rest.
	// May be empty (no tunnels in config, or all entries invalid — planTunnels
	// already logged the dropped ones). That's fine: start anyway and let the
	// console manage tunnels.
	planned := planTunnels(logger, cfg.Tunnels)

	// Mint a local-token so the SPA's eager /v1/local-token fetch succeeds.
	// Writes are still refused in standalone (localweb returns 501).
	if _, err := creds.MintLocalToken(); err != nil {
		logger.Warn("local-token mint failed", "err", err)
	}

	state := status.New(version, "")
	insp := newDaemonInspector()

	// The supervisor owns the mutable tunnel plan + reconcile signal and persists
	// console edits back to the YAML. It is the source of truth for both the
	// reconnect loop (which tunnels to register) and localweb (list + writes).
	sv := newLocalSupervisor(logger, *cfg, *configPath, planned)

	// Local traffic meter: the standalone substitute for metering-svc. Persists
	// per-day byte totals next to the pidfile so the console's today / month
	// traffic survive restarts. Started below once we have a context.
	meter := newUsageMeter(filepath.Join(filepath.Dir(lock.Path()), "usage.json"))
	// Mesh traffic meter — the 组网流量 counterpart, per-machine daily
	// buckets behind the overview's mesh today/month + the chart's second series.
	meshMeter := newMeshUsageMeter(filepath.Join(filepath.Dir(lock.Path()), "mesh-usage.json"))

	// Per-tunnel upstream health prober: the same loop the platform daemon runs,
	// reading the live tunnel set from status.State. Without it the console shows
	// a perpetual "Probing..." dot in standalone (localweb's stub returned no
	// health items). Surfaced under /v1/probe/health; started below with a ctx.
	health := probe.New(logger)
	health.SetSource(stateProbeSource{state: state})

	// Mesh (WireGuard): the runner is rebuilt whenever the console changes its
	// settings, so the API is handed the holder; started below with a context.
	// This daemon's tunnels are reported to a self-hosted coordinator for the
	// meshnet's phones and consoles; the meter outlives every runner.
	meshL := newLocalMesh(logger, sv, managed, mesh.NewTunnelMeter(func() []mesh.TunnelState { return sv.tunnelStates(state) }))
	sh := &localSelfHosted{logger: logger, sv: sv, mesh: meshL, state: state, managed: managed, forced: forced}

	// Local console: serve the embedded SPA + a LOCAL /v1/* API (no bff-console)
	// with plain-browser access allowed. The SPA renders in standalone (its
	// /v1/me reports plan.code="standalone"); create / delete / edit-security
	// write through the supervisor (live reconcile + YAML persistence). See
	// internal/localweb.
	lw := localweb.New(localweb.Config{
		Lister:    sv,
		Writer:    sv,
		Inspector: insp,
		Usage:     meter,
		Health:    health,
		Mesh:      meshL,
		EdgeAddr:  sv.edgeAddr,
	})
	traffic := newTrafficWatch()
	busy := func() bool { return traffic.busy(time.Now()) }
	updateAgent := newUpdateAgent(logger, version, "", busy)
	desktopAgent := newDesktopUpdateAgent(logger, "", busy)
	updateConfig := statusapi.Config{}
	if updateAgent != nil {
		updateConfig.Update = updateAgent
	}
	if desktopAgent != nil {
		updateConfig.DesktopUpdate = desktopAgent
	}
	updates := statusapi.New(logger, updateConfig)
	ctx, cancel := withSignalContext()
	defer cancel()
	console, consoleDone, err := startDaemonConsole(ctx, logger, state, func(mux *http.ServeMux) {
		lw.Register(mux)
		updates.RegisterUpdates(mux)
		mux.HandleFunc("/v1/usage/mesh", meshMeter.handleMeshUsage)
		sh.register(mux)
	})
	if err != nil {
		logger.Error("daemon management startup failed", "err", err)
		return 1
	}
	stopFiles := startFileControl(ctx, logger, meshL, console)
	defer stopFiles()
	// Registered after cancel's defer, so it runs first: cancel, then wait for
	// the listener to go (daemon_restart.go).
	defer func() {
		cancel()
		<-consoleDone
	}()
	if console == "" {
		console = "http://" + envOr("CALABI_STATUS_ADDR", defaultStatusAddr)
	}

	if updateAgent != nil {
		go updateAgent.Run(ctx, updateCheckInterval)
	}
	if desktopAgent != nil {
		go desktopAgent.Run(ctx, updateCheckInterval)
	}
	if updateAgent != nil || desktopAgent != nil {
		go traffic.run(ctx, 30*time.Second, func() int64 {
			var total int64
			for _, t := range state.SnapshotNow().Tunnels {
				total += t.BytesIn + t.BytesOut
			}
			for _, p := range meshL.MeshStatus().Peers {
				total += p.RxBytes + p.TxBytes
			}
			return total
		})
	}
	go meter.run(ctx, state, 5*time.Second)
	go meshMeter.run(ctx, func() []meshPeerBytes {
		st := meshL.MeshStatus()
		out := make([]meshPeerBytes, 0, len(st.Peers))
		for _, p := range st.Peers {
			out = append(out, meshPeerBytes{Key: p.PublicKey, Bytes: p.RxBytes + p.TxBytes, Path: p.Path})
		}
		return out
	}, 5*time.Second)
	go health.Run(ctx)

	// Mesh (WireGuard): bring the node onto its meshnet in the background
	// alongside the tunnels. Stopped on shutdown before the daemon returns.
	meshL.Start(ctx)
	defer meshL.Stop()

	logger.Info("local daemon starting",
		"coord", cfg.Mesh.Coord, "tunnels", len(planned),
		"config", *configPath, "managed", managed, "pidfile", lock.Path(),
		"console", console)
	if !meshL.joined() {
		// Nothing to dial: the edge is the one the coordinator names.
		logger.Info("not connected to a self-hosted server yet — connect one in the console", "console", console)
		<-ctx.Done()
		logger.Info("local daemon stopped")
		return 0
	}
	if len(planned) == 0 {
		logger.Info("no tunnels configured — add them in the console", "console", console)
	}

	// Reconnect loop: exponential back-off capped at 30s, reset to 1s whenever
	// we had at least one live tunnel (a real drop should reconnect promptly; a
	// persistently-unreachable edge or all-bad config backs off instead of
	// spinning).
	const minBackoff = time.Second
	const maxBackoff = 30 * time.Second
	backoff := minBackoff
	for ctx.Err() == nil {
		connected, runErr := runLocalSession(ctx, logger, sv, meshL.read, meshL.nodeKey, state, insp)
		if ctx.Err() != nil {
			break
		}
		sv.setEdgeErr(runErr)
		if connected {
			backoff = minBackoff
			logger.Info("session ended; reconnecting", "err", runErr)
		} else {
			logger.Warn("connect failed; retrying", "backoff", backoff.String(), "err", runErr)
		}
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		case <-sv.retryNow:
			// The coordinator's new certificate was just confirmed in the console.
			backoff = minBackoff
			continue
		}
		if !connected {
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}
	logger.Info("local daemon stopped")
	return 0
}

// stateProbeSource adapts the live status.State into a probe.TunnelSource so the
// standalone daemon runs the same per-tunnel upstream health checks as the
// platform daemon. It reads the current live tunnels (proxy_id / type /
// local_addr) on each probe tick; pending placeholders are skipped (nothing to
// dial yet).
type stateProbeSource struct{ state *status.State }

func (s stateProbeSource) LiveTunnels() []probe.TunnelTarget {
	snap := s.state.SnapshotNow()
	out := make([]probe.TunnelTarget, 0, len(snap.Tunnels))
	for _, t := range snap.Tunnels {
		if t.Pending || t.ProxyID == "" || t.LocalAddr == "" {
			continue
		}
		out = append(out, probe.TunnelTarget{
			ProxyID:   t.ProxyID,
			Type:      t.Type,
			LocalAddr: t.LocalAddr,
		})
	}
	return out
}

// plannedTunnel is a config entry resolved once at boot: a stable id (1-based
// config index, stamped onto the live status.TunnelInfo so the SPA can join
// /v1/tunnels ↔ /tunnels), the YAML type string (for display), and the built
// session.Tunnel (normalized local addr + bcrypt'd security blob).
type plannedTunnel struct {
	id   int64
	kind string
	tun  session.Tunnel
	// yaml is the source form kept for persistence. For a hand-written tunnel
	// it's the original entry (structured `security:` preserved); for a
	// console-edited/created tunnel it carries security_config_json (the raw
	// bcrypt'd blob). See localSupervisor.persist.
	yaml localTunnelConfig
}

// planTunnels resolves the config into the boot-time tunnel plan, dropping
// invalid entries with a log. The id is the 1-based CONFIG index (stable across
// skips) so it stays consistent between the daemon and localweb's /v1/tunnels.
func planTunnels(logger *slog.Logger, tcs []localTunnelConfig) []plannedTunnel {
	out := make([]plannedTunnel, 0, len(tcs))
	for i, tc := range tcs {
		tun, err := toSessionTunnel(tc)
		if err != nil {
			logger.Error("skip tunnel: bad config", "name", tc.Name, "type", tc.Type, "err", err)
			continue
		}
		out = append(out, plannedTunnel{
			id:   int64(i + 1),
			kind: strings.ToLower(strings.TrimSpace(tc.Type)),
			tun:  tun,
			yaml: tc,
		})
	}
	return out
}

// How often a tunnel the edge refused is asked for again.
var (
	tunnelRetryFirst = 30 * time.Second
	tunnelRetryMax   = 5 * time.Minute
)

// runLocalSession does one fetch → dial → handshake → reconcile-loop cycle.
// The coordinator names the edge and its certificate and signs this device's
// grant (read: over the live mesh session, or a view session with the mesh
// off); the node key answers the edge's challenge. The initial reconcile
// registers the whole plan; thereafter it re-reconciles whenever a console
// write nudges sv.reconcileCh (register added / close removed /
// close+re-register policy-changed tunnels), all on this one goroutine so the
// registration ordering is race-free. Returns (hadLiveTunnel, runErr).
func runLocalSession(ctx context.Context, logger *slog.Logger, sv *localSupervisor, read coordReader, nodeKey func() (mesh.PrivateKey, error), state *status.State, insp *daemonInspector) (bool, error) {
	fctx, fcancel := context.WithTimeout(ctx, 20*time.Second)
	acc, err := fetchEdgeAccess(fctx, read)
	fcancel()
	if err != nil {
		return false, fmt.Errorf("edge access: %w", err)
	}
	if len(acc.Edges) == 0 {
		return false, errNoEdge
	}
	edge := acc.Edges[0]
	sv.setEdgeAddr(edge.Addr)
	state.SetServer(edge.Addr)
	key, err := nodeKey()
	if err != nil {
		return false, fmt.Errorf("device key: %w", err)
	}
	opts, err := edgeDialOptions(edge)
	if err != nil {
		return false, err
	}
	mux, err := transport.Dial(opts)
	if err != nil {
		return false, fmt.Errorf("dial: %w", err)
	}

	cli := session.New(logger, mux, "", "daemon-local")
	cli.SetDeviceCredential(deviceCredential(acc.Grant, key))
	cli.AttachTracker(state)
	cli.AttachInspector(insp) // powers /v1/inspect/* in the local console

	reg := newLocalRegistry()
	cli.OnServerClose(func(proxyID, reason string) {
		reg.serverClosed(proxyID, reason)
		sv.signalReconcile()
	})

	if err := cli.Handshake(ctx); err != nil {
		mux.Close()
		return false, fmt.Errorf("handshake: %w", err)
	}
	sv.setEdgeErr(nil)

	// Session-scoped context so we can tear the Run loop down if every tunnel
	// fails to register (otherwise Run would block until a natural drop).
	sctx, scancel := context.WithCancel(ctx)
	defer scancel()
	go keepGrantFresh(sctx, logger, cli, read, acc.Expiry)

	runErrCh := make(chan error, 1)
	// Start Run FIRST so NEW_PROXY_RESP frames are routed to RegisterTunnelLive
	// via the session's pending-response channel (a sequential pre-Run
	// RegisterTunnel would mis-read an interleaved NEW_CONN).
	go func() { runErrCh <- cli.Run(sctx, reg.resolve) }()

	// Initial registration: reg is empty, so every planned tunnel is "new".
	sv.reconcile(sctx, logger, cli, reg, state)
	planned := len(sv.activePlan())
	if planned > 0 && reg.count() == 0 && sctx.Err() == nil {
		// Had tunnels to register and every one failed — drop and back off
		// rather than hold a useless session. An EMPTY plan is fine: keep the
		// session up idle so the console can add tunnels onto it live.
		logger.Error("no tunnels registered; dropping session and backing off")
		scancel()
	}

	// A tunnel the edge refused is asked for again: its address may have come
	// free, or the server's administrator may have decided whose it is.
	wait := tunnelRetryFirst
	retry := time.NewTimer(wait)
	defer retry.Stop()
	for {
		select {
		case <-retry.C:
			if reg.count() < len(sv.activePlan()) {
				sv.reconcile(sctx, logger, cli, reg, state)
				wait = min(2*wait, tunnelRetryMax)
			}
			retry.Reset(wait)
		case runErr := <-runErrCh:
			// "established" = the session was usable: it carried a live tunnel,
			// or it was an intentionally-idle zero-tunnel session. Either way a
			// drop should reconnect promptly (reset backoff), not be treated as a
			// connect failure.
			established := planned == 0 || reg.count() > 0
			for id, entry := range reg.liveIDs() {
				sv.markDead(id)
				state.RemoveTunnel(entry.proxyID)
			}
			return established, runErr
		case <-sv.reconcileCh:
			// A console write changed the plan, or the edge ended a tunnel —
			// apply the diff live.
			sv.reconcile(sctx, logger, cli, reg, state)
			wait = tunnelRetryFirst
			retry.Reset(wait)
		}
	}
}

// liveEntry tracks a tunnel currently registered on the live session: its
// edge-assigned proxy_id + the config_json it was registered with (so reconcile
// can detect a security-policy change and re-register just that tunnel).
type liveEntry struct {
	proxyID    string
	configJSON string
	localAddr  string // the upstream this tunnel was registered with; reconcile re-homes on change
}

// localRegistry is the per-session registry the Run dispatcher consults for
// NEW_CONN (byProxyID, read on the hot path) and reconcile drives (byID). reg
// is owned by the single session goroutine for writes (only reconcile mutates
// it); resolve reads byProxyID concurrently, so it's mutex-guarded.
type localRegistry struct {
	mu        sync.RWMutex
	byProxyID map[string]session.Tunnel
	byID      map[int64]liveEntry
	closed    map[string]string // proxies the edge ended, and why
	refused   map[int64]string  // what was last said about a tunnel that is not up
}

func newLocalRegistry() *localRegistry {
	return &localRegistry{
		byProxyID: make(map[string]session.Tunnel),
		byID:      make(map[int64]liveEntry),
		closed:    make(map[string]string),
		refused:   make(map[int64]string),
	}
}

func (r *localRegistry) serverClosed(proxyID, reason string) {
	r.mu.Lock()
	r.closed[proxyID] = reason
	r.mu.Unlock()
}

// takeClosed returns the proxies the edge ended since the last call.
func (r *localRegistry) takeClosed() map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.closed
	r.closed = make(map[string]string)
	return out
}

// firstRefusal notes why a tunnel is not up, and says whether that is news: a
// refusal is retried for as long as it takes, and logged once.
func (r *localRegistry) firstRefusal(id int64, why string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	was := r.refused[id]
	r.refused[id] = why
	return was != why
}

func (r *localRegistry) resolve(proxyID string) (session.Tunnel, bool) {
	r.mu.RLock()
	t, ok := r.byProxyID[proxyID]
	r.mu.RUnlock()
	return t, ok
}

func (r *localRegistry) set(id int64, proxyID, configJSON string, t session.Tunnel) {
	r.mu.Lock()
	r.byProxyID[proxyID] = t
	delete(r.refused, id)
	r.byID[id] = liveEntry{proxyID: proxyID, configJSON: configJSON, localAddr: t.LocalAddr}
	r.mu.Unlock()
}

func (r *localRegistry) has(id int64) bool {
	r.mu.RLock()
	_, ok := r.byID[id]
	r.mu.RUnlock()
	return ok
}

// removeID drops both indexes for a tunnel id and returns its proxy_id ("" if
// absent).
func (r *localRegistry) removeID(id int64) string {
	r.mu.Lock()
	e, ok := r.byID[id]
	if ok {
		delete(r.byID, id)
		delete(r.byProxyID, e.proxyID)
	}
	r.mu.Unlock()
	return e.proxyID
}

// liveIDs returns the (id → liveEntry) snapshot reconcile diffs against the plan.
func (r *localRegistry) liveIDs() map[int64]liveEntry {
	r.mu.RLock()
	out := make(map[int64]liveEntry, len(r.byID))
	for id, e := range r.byID {
		out[id] = e
	}
	r.mu.RUnlock()
	return out
}

func (r *localRegistry) count() int {
	r.mu.RLock()
	n := len(r.byID)
	r.mu.RUnlock()
	return n
}

// loadLocalConfig reads + parses the YAML config (strict: unknown keys error
// so a typo'd field doesn't silently disable a policy). A file that still names
// the edge (removedEdgeKeys) is refused: those settings would otherwise look
// like they still did something.
func loadLocalConfig(path string) (*localConfig, error) {
	cfg, removed, err := readLocalConfig(path)
	if err != nil {
		return nil, err
	}
	if len(removed) > 0 {
		return nil, fmt.Errorf("config %s sets %s, which this client no longer reads: a device gets its edge, and how to sign in to it, "+
			"from the self-hosted server it joined (calabi join <invite>) — remove them", path, strings.Join(removed, ", "))
	}
	return cfg, nil
}

// readLocalConfig is loadLocalConfig that sets the removed edge settings aside
// and names them instead of refusing the file: the console's own file, which
// the console wrote them into, is rewritten without them.
func readLocalConfig(path string) (*localConfig, []string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read config %s: %w", path, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	removed := stripRemovedEdgeKeys(&doc)
	if len(removed) > 0 {
		if raw, err = yaml.Marshal(&doc); err != nil {
			return nil, nil, fmt.Errorf("parse config %s: %w", path, err)
		}
	}
	var cfg localConfig
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return nil, nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	cfg.mergeServerBlock()
	return &cfg, removed, nil
}

// stripRemovedEdgeKeys takes removedEdgeKeys out of the document's top level
// and returns the ones it found.
//
// `server` is the exception, and it is the whole reason this function inspects
// value nodes at all: `server: https://edge…` is the withdrawn edge setting,
// while `server:` opening a block is the coordinator the device joined. Taking
// the block would delete a joined device's identity and then blame the person
// for a setting they never wrote.
func stripRemovedEdgeKeys(doc *yaml.Node) []string {
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	m := doc.Content[0]
	var removed []string
	kept := m.Content[:0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v := m.Content[i], m.Content[i+1]
		if slices.Contains(removedEdgeKeys, k.Value) && !(k.Value == "server" && v.Kind == yaml.MappingNode) {
			removed = append(removed, k.Value)
			continue
		}
		kept = append(kept, k, v)
	}
	m.Content = kept
	return removed
}

// validateLocalUpstream enforces that a tunnel forwards to a LOCAL/intranet
// upstream, never an arbitrary public address (which would turn the client into
// an open relay).
//
// The rule itself lives in internal/probe (localaddr.go) because the wizard's
// reachability check needs exactly the same guard before it dials — see
// probe.ValidateLocalTarget for the cases it covers.
func validateLocalUpstream(local string) error {
	return probe.ValidateLocalTarget(local)
}

// resolveSubdomainDomain mirrors the edge's host resolution: an explicit full
// Domain always wins; otherwise a requested subdomain PREFIX expands to
// <subdomain>.<base>. Returns "" (→ edge auto-allocates a random subdomain)
// when there is neither a domain nor a (subdomain + base) pair.
func resolveSubdomainDomain(domain, subdomain, base string) string {
	if d := strings.TrimSpace(domain); d != "" {
		return d
	}
	subdomain = strings.ToLower(strings.TrimSpace(subdomain))
	base = strings.TrimSpace(base)
	if subdomain != "" && base != "" {
		return subdomain + "." + base
	}
	return ""
}

// toSessionTunnel maps one config entry to a session.Tunnel, building the
// security config_json (bcrypt'ing basic-auth passwords) when present.
func toSessionTunnel(tc localTunnelConfig) (session.Tunnel, error) {
	kind, err := parseProxyKind(tc.Type)
	if err != nil {
		return session.Tunnel{}, err
	}
	local := normalizeLocalAddr(tc.Local)
	if local == "" {
		return session.Tunnel{}, fmt.Errorf("missing `local` address")
	}
	name := strings.TrimSpace(tc.Name)
	if name == "" {
		name = tc.Type
	}
	var secJSON string
	switch {
	case strings.TrimSpace(tc.SecurityConfigJSON) != "":
		// Console-managed: a pre-built (bcrypt'd) blob, used verbatim.
		secJSON = tc.SecurityConfigJSON
	case tc.Security != nil:
		secJSON, err = tc.Security.toConfigJSON(kind == proto.ProxyKindHTTP)
		if err != nil {
			return session.Tunnel{}, fmt.Errorf("security: %w", err)
		}
	}
	return session.Tunnel{
		Name:               name,
		Type:               kind,
		LocalAddr:          local,
		Domain:             strings.TrimSpace(tc.Domain),
		Subdomain:          strings.ToLower(strings.TrimSpace(tc.Subdomain)),
		RemotePort:         tc.RemotePort,
		SecurityConfigJSON: secJSON,
	}, nil
}

// toConfigJSON reuses the CLI's securityFlags builder so the YAML produces a
// byte-identical `security` block. l7=false (tcp/udp/sni) rejects HTTP-only
// knobs rather than silently dropping them.
func (s *localSecurityConfig) toConfigJSON(l7 bool) (string, error) {
	if !l7 {
		if len(s.BasicAuth) > 0 || len(s.SetHeader) > 0 || len(s.DelHeader) > 0 ||
			strings.TrimSpace(s.OAuthProvider) != "" {
			return "", fmt.Errorf("basic_auth / set_header / del_header / oauth_* are HTTP-only (this tunnel is not type http)")
		}
	}
	sf := &securityFlags{
		l7:         l7,
		standalone: true, // local daemon always targets its own edge; suppress the managed-edge warning
		file:       s.File,
		ipAllow:    stringList(s.IPAllow),
		ipDeny:     stringList(s.IPDeny),
		rate:       s.Rate,
	}
	if l7 {
		sf.basicAuth = stringList(s.BasicAuth)
		sf.setHeader = stringList(s.SetHeader)
		sf.delHeader = stringList(s.DelHeader)
		sf.oauthProvider = s.OAuthProvider
		sf.oauthClientID = s.OAuthClientID
		sf.oauthClientSecret = s.OAuthClientSecret
		sf.oauthEmail = stringList(s.OAuthAllowEmail)
		sf.oauthDomain = stringList(s.OAuthAllowDomain)
	}
	return sf.buildConfigJSON()
}

// parseProxyKind maps the YAML `type` to a wire ProxyKind.
func parseProxyKind(t string) (proto.ProxyKind, error) {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "http":
		return proto.ProxyKindHTTP, nil
	case "https":
		// HTTPS tunnel = the LOCAL upstream speaks TLS; dialUpstream TLS-dials it
		// (the edge registers an HTTP domain the same as a plain http tunnel).
		return proto.ProxyKindHTTPS, nil
	case "tcp":
		return proto.ProxyKindTCP, nil
	case "udp":
		return proto.ProxyKindUDP, nil
	case "sni":
		return proto.ProxyKindSNI, nil
	default:
		return "", fmt.Errorf("unknown tunnel type %q (want http|https|tcp|udp|sni)", t)
	}
}

// normalizeLocalAddr accepts "host:port" verbatim or a bare numeric port (→
// 127.0.0.1:port). Delegates to internal/probe so the wizard's check normalizes
// an address exactly the way the tunnel that follows it will.
func normalizeLocalAddr(s string) string {
	return probe.NormalizeLocalTarget(s)
}

// localPublicAddr formats the public address for the /status page (display
// only — traffic flows regardless of this string).
func localPublicAddr(kind, edgeHost string, a session.Assigned) string {
	switch strings.ToLower(kind) {
	case "http", "https":
		if a.Domain != "" {
			return "https://" + a.Domain
		}
	case "sni":
		if a.Domain != "" {
			return "tls://" + a.Domain
		}
	case "tcp":
		return fmt.Sprintf("tcp://%s:%d", edgeHost, a.RemotePort)
	case "udp":
		return fmt.Sprintf("udp://%s:%d", edgeHost, a.RemotePort)
	}
	return ""
}

// hostOnly strips a trailing :port from a host:port (for public-addr display).
func hostOnly(server string) string {
	if i := lastIndexByte(server, ':'); i > 0 {
		return server[:i]
	}
	return server
}

// firstNonEmpty returns the first non-empty string.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
