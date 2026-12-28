// calabi-coord is the mesh coordinator — the control plane for Calabi's Connect
// (WireGuard mesh) data plane: node registry, IPAM (100.64.0.0/10),
// ACL-filtered netmap, MagicDNS, and the DERP relay map. It is the mesh's
// "brain".
//
// The first slice closed the minimal loop: the Coordinator gRPC service
// (RegisterNode / PullNetMap stream / ReportEndpoints) served over the
// standard svcboot server, backed by the core through the wire.go seam.
// Netmaps started out full-mesh (AllowAllPolicy); ACLs, hole punching and
// MagicDNS came in later slices.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"

	"google.golang.org/grpc"

	"github.com/calabinet/calabi/apps/calabi-coord/internal/adminhttp"
	"github.com/calabinet/calabi/apps/calabi-coord/internal/core"
	"github.com/calabinet/calabi/apps/calabi-coord/internal/platform/identity"
	"github.com/calabinet/calabi/apps/calabi-coord/internal/rpc"
	meshpb "github.com/calabinet/calabi/pkg/mesh-proto/meshpb"
	"github.com/calabinet/calabi/pkg/svcboot"
)

// version is stamped at link time with `-X main.version=<v>` (Dockerfile).
// It was `serviceVersion = "0.0.0-mesh.1"` inside this const block, which the
// linker cannot rewrite and which no build flag named - see the long note in
// apps/calabi-edge/cmd/calabi-edge/main.go; coord had the identical bug. svcboot
// logs this at startup and reports it on the admin surface, so until now both
// said "0.0.0-mesh.1" no matter what shipped.
var version = "dev"

const (
	serviceName = "calabi-coord"
	// Provisional dev ports — the next free slots after config-svc (:7010 /
	// :9121) and audit-svc (:7011). Overridable via CALABI_COORD_GRPC_ADDR /
	// CALABI_COORD_ADMIN_ADDR (see env.go).
	defaultGRPC  = ":7012"
	defaultAdmin = ":9122"
)

func main() {
	// Before anything else: let the binary say which build it is. coord ships to
	// people who run it themselves now, and until 2026-09-05 there was no way to
	// ask it - the version was a const the linker could not stamp (see `version`
	// above), so even the startup log lied.
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	switch args := flag.Args(); {
	case len(args) == 0:
	case args[0] == "fingerprint":
		os.Exit(runFingerprint())
	case args[0] == "pubkey":
		os.Exit(runPubkey())
	case args[0] == "authkey":
		os.Exit(runAuthKey(args[1:]))
	case args[0] == "invite":
		os.Exit(runInvite(args[1:]))
	case args[0] == "device":
		os.Exit(runDevice(args[1:]))
	case args[0] == "endpoint":
		os.Exit(runEndpoint(args[1:]))
	case args[0] == "route":
		os.Exit(runRoute(args[1:]))
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q (commands: fingerprint, pubkey, authkey, invite, device, route, endpoint; flags: -version)\n", args[0])
		os.Exit(2)
	}

	logger := svcboot.NewLogger()

	// Decide the mesh-admin posture BEFORE anything starts serving: an
	// unauthenticated /admin/* surface is a cross-meshnet takeover, so a missing
	// token aborts the process rather than degrading (see meshadminauth.go).
	meshAdmin, err := resolveMeshAdmin()
	if err != nil {
		logger.Error("calabi-coord refusing to start", "err", err)
		os.Exit(1)
	}
	// Same idea, wider net: in production none of the dev fallbacks may be
	// active (see prodguard.go). Checked before wire() so the process dies
	// before it authenticates anything.
	if err := checkProductionPosture(); err != nil {
		logger.Error("calabi-coord refusing to start", "err", err)
		os.Exit(1)
	}

	// Every setting has now been read, so say once which deprecated names were
	// used — after configuration rather than during it, so a var read twice does
	// not warn twice (see env.go).
	reportLegacyEnv(logger)

	coord, auth, err := wire(logger)
	if err != nil {
		logger.Error("calabi-coord wiring failed", "err", err)
		os.Exit(1)
	}
	if coord.SelfHosted() && env("EDGE_TOKEN_FILE") != "" {
		if meshAdmin.Addr == "" {
			logger.Error("CALABI_COORD_EDGE_TOKEN_FILE has no effect without CALABI_COORD_MESH_ADMIN_ADDR: edges ask about devices on that listener")
		}
	}
	if coord.SelfHosted() {
		logNameEnforcement(context.Background(), coord, logger)
	}
	logger.Info("calabi-coord core wired")
	// Listener security, resolved once: the gRPC server serves it, and the
	// admin API reports it (invite links carry its fingerprint).
	listenerTLS, err := resolveCoordTLS()
	if err != nil {
		logger.Error("coord: refusing to start", "err", err)
		os.Exit(1)
	}
	coord.ListenerTLS = listenerTLS.listener()

	notif := core.NewNotifier()
	extra := withConnRecordPurge(coord, logger, withEdgeDirectory(edgeDirectoryOf(coord), withEdgeDERPWatcher(notif, meshAdminServer(meshAdmin, coord, notif, listenerTLS, logger))))
	if platform, ok := auth.(interface{ DevicePolicy() *identity.DevicePolicy }); ok {
		if policy := platform.DevicePolicy(); policy != nil {
			coord.PlatformDeviceAllowed = policy.Allows
			next := extra
			extra = func(ctx context.Context) error {
				go policy.Run(ctx, notif)
				return next(ctx)
			}
		}
	}
	// Hot-reload the ACL policy file and re-push netmaps on change (platform mode
	// only; self-hosted coordinators always run full-mesh allow-all).
	if !coord.SelfHosted() {
		startPolicyWatcher(logger, notif)
	}
	startAuthKeysWatcher(logger)
	srv := rpc.New(coord, auth, notif, logger)

	if err := svcboot.Run(svcboot.Options{
		Name:    serviceName,
		Version: version,
		// State the env namespace instead of letting svcboot derive it from Name.
		// The export used to rename Name (coord-svc -> calabi-coord), so a derived
		// prefix made the two trees read DIFFERENT variables from the same source
		// while every comment named the same one. Both trees agree since 2026-09-20,
		// but a prefix derived from branding is a config change waiting to happen,
		// so it stays explicit. See env.go.
		EnvPrefix:        envPrefix,
		LegacyEnvPrefix:  legacyEnvPrefix,
		DefaultGRPCAddr:  defaultGRPC,
		DefaultAdminAddr: defaultAdmin,
		// Coord's gRPC is the one control-plane surface a client dials over the
		// public internet, so it serves TLS itself rather than needing a front
		// proxy: the configured certificate, else a self-signed one it keeps
		// (tls.go). Plaintext only with CALABI_COORD_TLS=off.
		// The keepalive options are what let a daemon detect a control connection
		// that died without a RST (see keepalive.go — ship this before the client).
		GRPCServerOptions: append(coordServerCreds(logger, listenerTLS), coordKeepaliveOptions()...),
		Register: func(s *grpc.Server) error {
			meshpb.RegisterCoordinatorServer(s, srv)
			return nil
		},
		// Node-admin HTTP surface: list / disable / enable nodes. Served
		// only when CALABI_COORD_MESH_ADMIN_ADDR is set, on a PRIVATE address (the
		// bff-admin gateway is its authenticated front door).
		Extra: extra,
	}); err != nil {
		os.Exit(1)
	}
}

// edgeDERPWatcher refreshes the DERP map from the relay directory and re-pushes
// netmaps on change (see derpmap_edges.go). A plain func value, left nil when no
// platform hooks address is configured — a self-hosted coordinator with a static
// map wires nothing here.
var edgeDERPWatcher func(context.Context, *core.Notifier)

// withEdgeDERPWatcher starts the edge-derived DERP refresher (if the platform
// refresher set edgeDERPWatcher) bound to the Extra hook's shutdown context,
// then runs next. No-op when no platform hooks address is configured.
func withEdgeDERPWatcher(notif *core.Notifier, next func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		if edgeDERPWatcher != nil {
			go edgeDERPWatcher(ctx, notif)
		}
		return next(ctx)
	}
}

// withConnRecordPurge starts the retention sweep for the data-plane audit trail,
// bound to the same shutdown context. Wired here rather than where the store is
// built so it inherits the service lifecycle, and so a deployment that keeps no
// trail (ConnRecords nil) starts nothing at all.
func withConnRecordPurge(coord *core.Coordinator, logger *slog.Logger, next func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		if coord.ConnRecords != nil {
			go runConnRecordPurge(ctx, logger, coord)
		}
		// Tunnel traffic (self-hosted, with a database) has its own sweep.
		go runTunnelUsagePurge(ctx, logger, coord)
		return next(ctx)
	}
}

// meshAdminServer returns an svcboot Extra hook that serves the node-admin HTTP
// API on CALABI_COORD_MESH_ADMIN_ADDR. If that env is unset it serves nothing and
// simply blocks until shutdown, so no port is opened by default.
func meshAdminServer(set meshAdminSettings, coord *core.Coordinator, notif *core.Notifier, t coordTLS, logger *slog.Logger) func(context.Context) error {
	return func(ctx context.Context) error {
		if set.Addr == "" {
			<-ctx.Done()
			return nil
		}
		var h http.Handler = adminhttp.New(coord, notif, logger)
		if set.Token != "" {
			h = meshAdminAuth(set.Token, h)
		}
		edge := edgeChannel(coord, set.Token, env("EDGE_TOKEN_FILE"), logger)
		h = registryHandler(h, edge)
		go serveEdgeListener(ctx, env("EDGE_CHECK_ADDR"), edge, t, logger)
		srv := &http.Server{Addr: set.Addr, Handler: h}
		go func() {
			<-ctx.Done()
			_ = srv.Shutdown(context.Background())
		}()
		set.logPosture(logger)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			return err
		}
		return nil
	}
}
