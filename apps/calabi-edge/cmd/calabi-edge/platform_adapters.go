package main

// platform_adapters.go holds the control-plane adapters that bridge the
// data-plane core interfaces (session.ProxyPersister, configclient.Applier,
// meshresolver sources) to the platform clients. It compiles in the DEFAULT
// build but is the platform-only half of the wiring seam — every type here imports an
// internal/platform/* package, so none of it links into the self-hosted binary.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/calabinet/calabi/apps/calabi-edge/internal/meshresolver"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/platform/configclient"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/platform/identity"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/platform/tunnelstore"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/platform/usage"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/policy"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/session"
	proto "github.com/calabinet/calabi/pkg/protocol"
)

// tunnelIDIndex maps tunnel-svc row ids to local proxy ids so the
// configclient applier can unregister a proxy when a remote control-plane
// delete arrives. Safe for concurrent use.
type tunnelIDIndex struct{ m sync.Map }

func (t *tunnelIDIndex) set(tunnelID int64, proxyID string) { t.m.Store(tunnelID, proxyID) }
func (t *tunnelIDIndex) del(tunnelID int64)                 { t.m.Delete(tunnelID) }
func (t *tunnelIDIndex) get(tunnelID int64) (string, bool) {
	v, ok := t.m.Load(tunnelID)
	if !ok {
		return "", false
	}
	pid, ok := v.(string)
	return pid, ok
}

// tunnelPersisterAdapter satisfies session.ProxyPersister by translating
// the session-domain Proxy + Session into tunnel-svc CreateTunnel /
// ReportStatus / DeleteTunnel calls. All calls are best-effort: on
// transport failure we log and let the edge keep serving locally.
type tunnelPersisterAdapter struct {
	tc        *tunnelstore.Client
	logger    *slog.Logger
	edgeLabel string
	index     *tunnelIDIndex // populated so configclient applier can find proxy_id by tunnel_id
	// ports is this edge's TCP/UDP allocator. Held here for exactly one job:
	// when a Claim is refused because the port is already bound, the pool is
	// what was wrong, and reserving the port is what stops it happening again
	// for the life of the process.
	ports portReserver
	// usage is the metering reporter, held for one job too: a closing proxy is
	// the last moment its byte counters are readable, and the reporter only
	// ever walks LIVE sessions. nil on a node that reports no usage (SettleProxy
	// tolerates it). Set after construction — the reporter is wired later.
	usage *usage.Reporter
}

// portReserver is the sliver of router.PortPool this adapter needs. An
// interface so the failure path can be tested without a real pool.
type portReserver interface{ Reserve(port uint32) }

// portUnreserver is the other half, for routeApplier: a DELETE is the one
// event that frees a reserved number again.
type portUnreserver interface{ Unreserve(port uint32) }

// portInUseReason is the status_reason prefix stamped on a tunnel whose claim
// was refused because its remote port is bound to another row on this edge.
// The port number follows, e.g. "port_in_use:20000". Same shape as
// store.IdleDisableReason: a code the consoles translate, never a sentence —
// this column is read by three UIs in ten languages.
const portInUseReason = "port_in_use:"

func (a *tunnelPersisterAdapter) OnProxyOpened(sess *session.Session, p *session.Proxy) (int64, error) {
	orgID, wsID := tunnelstore.ParseTenant(sess.TenantID, sess.WorkspaceID)
	// What the proxy opened with. A policy edit can land while the calls below
	// are in flight; it is newer than their answer and must not be overwritten.
	initial := p.LoadPolicy()

	// NEW_PROXY carried claim_tunnel_id ⇒ the client is claiming
	// a console-pre-created row, not creating a fresh one. Try Claim first;
	// if it fails for a reason that's safe to retry as a fresh insert
	// (most commonly: the pending row got deleted between push and claim),
	// fall through to the normal Persist path so the proxy still works.
	if p.ClaimTunnelID != 0 {
		res, err := a.tc.Claim(context.Background(), tunnelstore.ClaimInput{
			TunnelID:      p.ClaimTunnelID,
			OrgID:         orgID,
			ClientID:      sess.DeviceID,
			EdgeNodeLabel: a.edgeLabel,
			Domain:        p.Domain,
			RemotePort:    int32(p.RemotePort),
		})
		if err == nil {
			a.tc.ReportStatus(context.Background(), res.TunnelID, "enabled", "")
			if a.index != nil {
				a.index.set(res.TunnelID, p.ID)
			}
			applyProxyPolicy(a.logger, a.tc, sess, p, res.TunnelID, initial, res.ConfigJSON)
			a.logger.Info("claimed pending tunnel",
				"id", res.TunnelID, "proxy_id", p.ID, "type", string(p.Type))
			return res.TunnelID, nil
		}
		// an admin-disabled tunnel must HARD-FAIL here. Falling
		// through to Persist would mint a brand-new enabled row for the
		// same domain (reviving the tunnel) and then orphan-delete the
		// disabled row below — completely defeating the admin disable.
		// Return the error so handleNewProxy rolls back the local proxy and
		// the daemon surfaces a clear refusal instead of silently forwarding.
		if errors.Is(err, tunnelstore.ErrTunnelDisabled) {
			a.logger.Warn("claim refused: tunnel disabled (user or admin) — not reviving",
				"claim_tunnel_id", p.ClaimTunnelID, "proxy_id", p.ID,
				"type", string(p.Type), "domain", p.Domain)
			return 0, err
		}
		// The org reviews the tunnels its members create and this one is still
		// queued. Hard-fail for the same reason as the disable above, plus one
		// of its own: the Persist fallback would create ANOTHER row, which is
		// another member create in the same org and would queue as well — one
		// new pending tunnel per reconnect. Tagged with the session sentinel so
		// the daemon gets a code that means "waiting", not "duplicate".
		if errors.Is(err, tunnelstore.ErrTunnelAwaitingApproval) {
			a.logger.Info("claim refused: tunnel awaiting approval — not creating a second row",
				"claim_tunnel_id", p.ClaimTunnelID, "proxy_id", p.ID,
				"type", string(p.Type), "domain", p.Domain)
			return 0, fmt.Errorf("%w: %v", session.ErrProxyAwaitingApproval, err)
		}
		// a genuine ownership conflict (FailedPrecondition) must ALSO
		// hard-fail here. Falling through to Persist would mint a brand-new row
		// for this tunnel and orphan-delete the conflicting one — the exact loop
		// that left bursts of identical deleted TCP rows when a port tunnel
		// bounced between same-region edges. tunnel-svc now re-homes
		// same-client/same-region claims in place (base_domain match), so
		// reaching this branch means a real conflict (cross-region, different
		// client, or a still-live previous owner) that must surface — not be
		// papered over with a duplicate.
		if errors.Is(err, tunnelstore.ErrClaimConflict) {
			a.logger.Warn("claim refused: tunnel owned by another edge / conflict — not minting duplicate",
				"claim_tunnel_id", p.ClaimTunnelID, "proxy_id", p.ID,
				"type", string(p.Type), "domain", p.Domain, "remote_port", p.RemotePort)
			return 0, err
		}
		// The port this edge picked is still bound to another live row. Same
		// hard-fail as the two above — falling through to Persist would adopt
		// the row that holds the port and then SOFT-DELETE the one the user
		// created, so the tunnel they just made vanishes and somebody else's
		// older row takes its place. That is the loop the ErrClaimConflict
		// comment above describes; this is the case it missed.
		//
		// Unlike those two, this one is ours to fix: the number came out of this
		// process's pool, so reserve it. The pool then never offers it again for
		// the life of the edge, and the next attempt — a reconnect, or the
		// client's next NEW_PROXY — gets a port that is actually free.
		if errors.Is(err, tunnelstore.ErrPortBound) {
			if a.ports != nil && p.RemotePort != 0 {
				a.ports.Reserve(p.RemotePort)
			}
			// Say it on the ROW, not only in this log. The list otherwise goes
			// on showing 待接入 — the state of a tunnel nothing has picked up
			// yet — about one a running client already tried and was refused,
			// and since nothing retries a refused claim it says that forever.
			// A code, like tunnel-svc's idle_auto_disabled, not a sentence:
			// the consoles localize it. The next successful claim reports
			// "enabled" and clears it.
			if p.ClaimTunnelID != 0 {
				a.tc.ReportStatus(context.Background(), p.ClaimTunnelID, "error",
					fmt.Sprintf("%s%d", portInUseReason, p.RemotePort))
			}
			a.logger.Warn("claim refused: this port is already bound on this edge — "+
				"reserving it and refusing the proxy rather than replacing the user's tunnel row. "+
				"A cold port pool is the usual cause; check for a port pool DB-seed failure at boot",
				"claim_tunnel_id", p.ClaimTunnelID, "proxy_id", p.ID,
				"type", string(p.Type), "remote_port", p.RemotePort,
				"edge_node_id", a.tc.EdgeNodeID(), "err", err)
			return 0, err
		}
		// log every relevant scoping field at WARN so operators
		// can tell from the log whether the failure was NotFound, an
		// Org/Client precondition, or a Unique-index collision.
		a.logger.Warn("claim failed, falling back to Persist — orphan source row will be cleaned up post-Persist",
			"claim_tunnel_id", p.ClaimTunnelID,
			"err", err,
			"proxy_id", p.ID,
			"org_id", orgID,
			"workspace_id", wsID,
			"device_id", sess.DeviceID,
			"edge_node_id", a.tc.EdgeNodeID(),
			"edge_node_label", a.edgeLabel,
			"type", string(p.Type),
			"name", p.Name,
			"domain", p.Domain,
			"remote_port", p.RemotePort,
		)
	}

	res, err := a.tc.Persist(context.Background(), tunnelstore.PersistInput{
		OrgID:       orgID,
		WorkspaceID: wsID,
		ClientID:    sess.DeviceID,
		Name:        p.Name,
		Type:        string(p.Type),
		LocalAddr:   p.LocalAddr,
		Domain:      p.Domain,
		RemotePort:  int32(p.RemotePort),
		// What the user typed (`--ip-allow …`). Untrusted; tunnel-svc keeps
		// only the addresses. Sending it is what makes those flags mean
		// anything on a managed edge — they used to stop here.
		ProposedSecurityJSON: p.ProposedSecurityJSON,
	})
	if err != nil {
		// with the (edge_node_id, remote_port) unique check
		// now firing on the Persist path (CreateTunnel respects req.
		// edge_node_id), AlreadyExists here means a real port collision
		// — likely a race where two NEW_PROXYs landed on the same
		// freshly-restarted edge before its port pool was DB-seeded, or
		// a misuse where the same port was requested twice. Return the
		// error so handleNewProxy rolls back the local proxy and
		// surfaces it in NEW_PROXY_RESP. Without this rollback the
		// proxy would serve traffic locally but have no DB row → SPA
		// ghost + quota miscount.
		a.logger.Warn("persist tunnel failed",
			"err", err, "proxy_id", p.ID, "type", string(p.Type),
			"remote_port", p.RemotePort, "edge_node_id", a.tc.EdgeNodeID())
		// Tag the refusal so the session layer can give the client a code that
		// means what happened. This side is the only one that may import gRPC
		// status codes — internal/session matches the sentinel with errors.Is
		// instead (see internal/session/persist_error.go).
		if kind := persistRefusalKind(err); kind != nil {
			return 0, session.Refused(kind, status.Convert(err).Message())
		}
		return 0, err
	}
	// The create SUCCEEDED and the row is parked: the org reviews what its
	// members publish. Refuse the proxy here — this is the CLI's only gate,
	// because on this path there is no claim to refuse. The row is kept (that
	// is the point: an admin has something to review), so nothing is rolled
	// back at the control plane; only the local proxy is.
	//
	// No ReportStatus either: "enabled" on a tunnel nothing serves would show
	// the member a live-looking row in the console and tell the offline-alert
	// sweep a lie.
	if res.Approval == "pending" {
		a.logger.Info("proxy refused: the organization reviews member tunnels and this one is queued",
			"tunnel_id", res.TunnelID, "proxy_id", p.ID, "type", string(p.Type),
			"domain", p.Domain, "org_id", orgID)
		return 0, session.ErrProxyAwaitingApproval
	}
	if res.TunnelID != 0 {
		// Mark online via ReportStatus so the row gets last_seen_at
		// stamped right at registration time.
		a.tc.ReportStatus(context.Background(), res.TunnelID, "enabled", "")
		if a.index != nil {
			a.index.set(res.TunnelID, p.ID)
		}
	}
	// orphan cleanup: when we got here via fallback (Claim
	// failed → Persist created a new row), the original row at
	// ClaimTunnelID is stranded — soft-delete it. Safe because the
	// only path setting ClaimTunnelID is the daemon's autoClaimOne,
	// which fires only after a CONFIG_PUSH that's already filtered to
	// sess.DeviceID == row.client_id; we're cleaning up our own orphan.
	if p.ClaimTunnelID != 0 && res.TunnelID != 0 && res.TunnelID != p.ClaimTunnelID {
		a.logger.Warn("cleaning up orphan row left by failed Claim",
			"orphan_tunnel_id", p.ClaimTunnelID,
			"new_tunnel_id", res.TunnelID,
			"proxy_id", p.ID)
		a.tc.Delete(context.Background(), p.ClaimTunnelID)
	}
	applyProxyPolicy(a.logger, a.tc, sess, p, res.TunnelID, initial, res.ConfigJSON)
	a.logger.Debug("persisted tunnel", "id", res.TunnelID, "proxy_id", p.ID)
	return res.TunnelID, nil
}

// baselineReason is the google.rpc.ErrorInfo reason tunnel-svc puts on every
// refusal by the org security baseline (its baselineReason; this module cannot
// import it). Change both or neither.
const baselineReason = "ORG_PROTECTION_REQUIRED"

// persistRefusalKind says which session sentinel a CreateTunnel error is, or
// nil for one that is not the control plane refusing the proxy (a transport
// failure, a collision — those keep their old handling).
//
// The baseline is told apart by its reason, NOT by its code. FailedPrecondition
// is also what the custom-domain gate and the zone check return, and reading
// every one as the baseline is how `calabi http 8080 --domain <unverified>`
// came to print "this organization requires every tunnel to have access
// protection" in front of a sentence about a domain. See
// persist_refusal_test.go.
func persistRefusalKind(err error) error {
	st, ok := status.FromError(err)
	if !ok {
		return nil
	}
	switch st.Code() {
	case codes.FailedPrecondition:
		for _, d := range st.Details() {
			if info, ok := d.(*errdetails.ErrorInfo); ok && info.GetReason() == baselineReason {
				return session.ErrProxyPolicyRequired
			}
		}
		return session.ErrProxyRefused
	case codes.InvalidArgument, codes.PermissionDenied:
		// A request tunnel-svc will not record as asked (a platform name on an
		// sni tunnel, a platform name on a BYOI edge…). Its message says why.
		return session.ErrProxyRefused
	}
	return nil
}

// applyProxyPolicy parses the tunnel row's server-authoritative config_json
// into the proxy's enforced security policy (IP allowlist, …). The blob comes
// from tunnel-svc's response — never from the daemon — so a tampered client
// can't strip its own restrictions. A blob that cannot be read, or a login that
// cannot be completed, installs a policy that refuses HTTP/HTTPS visitors; the
// second kind is retried in the background. See apps/calabi-edge/internal/policy.
//
// Platform-only: a standalone edge applies client-supplied policy directly in
// session/controlloop.go, not via this server-authoritative path.
//
// tunnelID is passed rather than read from p: p.TunnelID is assigned only after
// OnProxyOpened returns, and reading it here was how every org login came up
// without its secret. initial is the policy p opened with; anything else found
// there now came from a newer edit and stays.
func applyProxyPolicy(logger *slog.Logger, secrets oauthSecretFetcher, sess *session.Session, p *session.Proxy,
	tunnelID int64, initial *policy.Policy, configJSON string) {
	pol, err := policy.Parse(configJSON)
	if err != nil {
		logger.Error("parse tunnel security policy failed; refusing HTTP/HTTPS visitors",
			"proxy_id", p.ID, "tunnel_id", tunnelID, "domain", p.Domain, "err", err)
		pol = policy.Unavailable()
	}
	resolveOAuthSecret(context.Background(), logger, secrets, p, tunnelID, pol)
	if !p.SwapPolicy(initial, pol) {
		logger.Info("tunnel security policy was edited while registering; keeping the newer one",
			"proxy_id", p.ID, "tunnel_id", tunnelID)
		return
	}
	logUnusableLogin(logger, p, tunnelID, pol)
	if pol.NeedsOAuthSecret() && secrets != nil && tunnelID != 0 {
		go retryOAuthSecret(logger, secrets, sess, p, tunnelID, pol, configJSON)
	}
	if pol.HasIPRules() {
		logger.Info("tunnel security policy applied",
			"proxy_id", p.ID, "domain", p.Domain,
			"ip_allow", len(pol.IPAllow), "ip_deny", len(pol.IPDeny))
	}
}

// oauthSecretFetcher is the control-plane call that hands this edge the login
// credential for one tunnel. Satisfied by tunnelstore.Client.
type oauthSecretFetcher interface {
	OAuthSecret(ctx context.Context, tunnelID int64) (string, error)
}

// resolveOAuthSecret completes a policy that references an ORG LOGIN POLICY.
//
// The secret is deliberately not in config_json — it lives once, in the control
// plane — so a policy that names one arrives incomplete and has to be finished
// here, on the edge that is actually serving the tunnel.
//
// A policy left unresolved refuses HTTP/HTTPS visitors: an SSO tunnel that stops
// responding is a bad afternoon, an SSO tunnel that silently stops asking who
// you are is a breach. The caller installs it either way and starts
// retryOAuthSecret, so a passing control-plane failure does not leave the tunnel
// closed.
func resolveOAuthSecret(ctx context.Context, logger *slog.Logger, secrets oauthSecretFetcher, p *session.Proxy, tunnelID int64, pol *policy.Policy) {
	if !pol.NeedsOAuthSecret() {
		return
	}
	// A hot-swap can reuse what the live policy already resolved; only a fresh
	// registration has to go and ask.
	if live := p.LoadPolicy(); live != nil && live.OAuthPolicyRef() == pol.OAuthPolicyRef() {
		if err := pol.ResolveOAuthSecret(live.OAuthSecret()); err == nil {
			return
		}
	}
	if secrets == nil || tunnelID == 0 {
		logger.Error("tunnel references an org login policy but this edge cannot fetch its secret; "+
			"refusing visitors",
			"proxy_id", p.ID, "tunnel_id", tunnelID, "policy", pol.OAuthPolicyRef())
		return
	}
	secret, err := secrets.OAuthSecret(ctx, tunnelID)
	if err != nil {
		logger.Error("fetching the org login secret failed; refusing visitors until it arrives",
			"proxy_id", p.ID, "tunnel_id", tunnelID, "policy", pol.OAuthPolicyRef(), "err", err)
		return
	}
	if err := pol.ResolveOAuthSecret(secret); err != nil {
		logger.Error("the org login secret did not produce a usable config; refusing visitors",
			"proxy_id", p.ID, "tunnel_id", tunnelID, "policy", pol.OAuthPolicyRef(), "err", err)
		return
	}
	logger.Info("org login policy resolved",
		"proxy_id", p.ID, "tunnel_id", tunnelID, "policy", pol.OAuthPolicyRef())
}

// How long retryOAuthSecret waits: doubling from the first to the second.
// Variables only so a test need not wait for them.
var (
	oauthRetryFirst = 2 * time.Second
	oauthRetryMax   = time.Minute
)

// retryOAuthSecret keeps asking for the secret of a login that was installed
// without one, and completes it when the secret arrives. It ends when it
// succeeds, when the proxy is gone, or when another policy has replaced waiting.
func retryOAuthSecret(logger *slog.Logger, secrets oauthSecretFetcher, sess *session.Session, p *session.Proxy,
	tunnelID int64, waiting *policy.Policy, configJSON string) {
	for wait := oauthRetryFirst; ; wait = min(wait*2, oauthRetryMax) {
		select {
		case <-sess.Done():
			return
		case <-time.After(wait):
		}
		if sess.Proxy(p.ID) != p || p.LoadPolicy() != waiting {
			return
		}
		secret, err := secrets.OAuthSecret(context.Background(), tunnelID)
		if err != nil {
			logger.Debug("org login secret still unavailable", "tunnel_id", tunnelID, "err", err)
			continue
		}
		// A fresh parse: waiting is being read by listeners and is not modified.
		next, err := policy.Parse(configJSON)
		if err != nil {
			return
		}
		if err := next.ResolveOAuthSecret(secret); err != nil {
			logger.Debug("org login still not usable", "tunnel_id", tunnelID, "err", err)
			continue
		}
		if p.SwapPolicy(waiting, next) {
			logger.Info("org login policy resolved after a retry",
				"proxy_id", p.ID, "tunnel_id", tunnelID, "policy", next.OAuthPolicyRef())
		}
		return
	}
}

// logUnusableLogin says why a tunnel is answering 503, for the one cause
// resolveOAuthSecret does not log: the login's own settings are wrong.
func logUnusableLogin(logger *slog.Logger, p *session.Proxy, tunnelID int64, pol *policy.Policy) {
	if pol.LoginUnavailable() && !pol.NeedsOAuthSecret() {
		logger.Error("this tunnel's login settings are not usable; refusing HTTP/HTTPS visitors",
			"proxy_id", p.ID, "tunnel_id", tunnelID, "domain", p.Domain)
	}
}

func (a *tunnelPersisterAdapter) OnProxyClosed(sess *session.Session, p *session.Proxy, reason string) {
	// FIRST, and before the tunnel_id check below: this is the last moment the
	// proxy's byte counters can be read. The usage reporter only walks live
	// sessions, so whatever moved since its last tick — all of it, for a tunnel
	// that opened and closed inside one interval — is lost the instant this
	// returns. Unattributed bytes (tunnel_id 0) count too; they are what keeps
	// the org total whole.
	a.usage.SettleProxy(sess, p)
	if p.TunnelID == 0 {
		return
	}
	// We mark offline rather than delete: deleting on every session
	// drop would race against quick client reconnects.
	a.tc.ReportStatus(context.Background(), p.TunnelID, "offline", reason)
	if a.index != nil {
		a.index.del(p.TunnelID)
	}
}

// routeApplier wires configclient.Applier into the local router.
//
// scope:
//   - delete + local edge: unregister via registrar (achieves cross-process
//     "calabi delete" → all edges drop the route)
//   - upsert + local edge: no-op (the route is already in our local map
//     from the live client session; tunnel-svc is just confirming what we
//     already know)
//   - any kind + remote edge: log only; will route visitor traffic to
//     the right edge instead of returning 404
//
// Added with console-created tunnels:
//   - upsert (any edge) + Route.ClientID matches a live session on this
//     edge: forward the upsert to the client over CONFIG_PUSH so the
//     client's UI / future daemon can react. Routes with edge_node_id=0
//     (console-initiated, no edge claimed yet) reach every edge via
//     the relaxed hub filter; only the edge holding the matching client
//     session will actually forward.
type routeApplier struct {
	edgeNodeID int64
	registrar  session.ProxyRegistrar
	manager    *session.Manager
	index      *tunnelIDIndex
	logger     *slog.Logger
	// secrets fetches an org login policy's credential. nil on a standalone
	// edge, which has no control plane to ask — resolveOAuthSecret says so
	// loudly rather than serving the tunnel without its login.
	secrets oauthSecretFetcher
	// baseDomain is this edge's HTTPListener.BaseDomain, used to resolve a
	// console tunnel's requested subdomain PREFIX to <prefix>.<base> before
	// forwarding the CONFIG_PUSH to the daemon (Phase 2).
	baseDomain string
	// ports is this edge's TCP/UDP allocator, held for exactly one job: when a
	// row is deleted, the number it held becomes free again. Nothing else in
	// this type touches it.
	ports portUnreserver
}

func (a *routeApplier) OnSnapshot(routes []configclient.Route) {
	// log only. reconciles snapshot against local
	// router (delete locally-owned routes that the snapshot doesn't
	// mention, hint at remote routes).
	a.logger.Debug("snapshot received", "routes", len(routes))
}

func (a *routeApplier) OnLocalDelta(d configclient.Delta) {
	switch d.Kind {
	case "delete":
		// The row is gone, so the port it held is free again. This is the ONLY
		// place allowed to say that: a proxy merely closing leaves the row live
		// and still bound to its number — see session.PortAllocator.Reserve.
		// configclient only calls OnLocalDelta when route.edge_node_id is this
		// edge, so the number really is one of ours.
		if a.ports != nil && d.Route.RemotePort > 0 {
			a.ports.Unreserve(uint32(d.Route.RemotePort))
		}
		proxyID, ok := a.index.get(int64(d.Route.ID))
		if !ok {
			// Either we never knew this tunnel (stale delta after restart)
			// or it was already unregistered.
			a.logger.Debug("local delete: proxy_id not found in index",
				"tunnel_id", d.Route.ID)
		} else {
			a.registrar.UnregisterByProxyID(proxyID)
			a.index.del(int64(d.Route.ID))
			a.logger.Info("local delete applied",
				"tunnel_id", d.Route.ID, "proxy_id", proxyID, "domain", d.Route.Domain)
		}
	case "upsert":
		// Route already owned locally — nothing to do for the router itself,
		// BUT hot-update the live proxy's security policy from the edited
		// config_json so a console/SPA IP-allowlist change takes effect
		// WITHOUT a reconnect. Server-authoritative: the blob comes from
		// config-svc (tunnel-svc's row), not the daemon.
		a.applyPolicyDelta(d)
	}
	a.forwardToClient(d)
}

// applyPolicyDelta hot-swaps a live proxy's security policy when its tunnel's
// config_json changes. No-op (and safe) when the tunnel isn't currently served
// by this edge — the proxy then picks up the policy at its next registration.
// A malformed blob keeps the current policy; a login that cannot be completed
// refuses visitors and is retried.
func (a *routeApplier) applyPolicyDelta(d configclient.Delta) {
	if a.manager == nil || a.index == nil {
		return
	}
	proxyID, ok := a.index.get(int64(d.Route.ID))
	if !ok {
		return // not live here yet — registration will apply the policy
	}
	pol, err := policy.Parse(d.Route.ConfigJSON)
	if err != nil {
		a.logger.Warn("hot policy update: parse config_json failed; keeping current",
			"tunnel_id", d.Route.ID, "err", err)
		return
	}
	// Find the live session that owns this proxy (the tunnel's client), then
	// swap the policy atomically — listeners reading it never see a torn value.
	var target *session.Session
	if d.Route.ClientID > 0 {
		a.manager.All(func(s *session.Session) bool {
			if s.DeviceID == d.Route.ClientID {
				target = s
				return false
			}
			return true
		})
	}
	if target == nil {
		return
	}
	p := target.Proxy(proxyID)
	if p == nil {
		return
	}
	// A delta never carries the login secret — config_json does not have one to
	// carry. resolveOAuthSecret reuses what the live policy holds, so an edit to
	// an unrelated field keeps the login working. When the edit points at another
	// login and its secret cannot be had, visitors are refused until it can:
	// keeping the old policy would leave a tunnel open that was just told to ask.
	tunnelID := int64(d.Route.ID)
	resolveOAuthSecret(context.Background(), a.logger, a.secrets, p, tunnelID, pol)
	previous := p.LoadPolicy()
	p.SetPolicy(pol)
	logUnusableLogin(a.logger, p, tunnelID, pol)
	if pol.NeedsOAuthSecret() && a.secrets != nil {
		go retryOAuthSecret(a.logger, a.secrets, target, p, tunnelID, pol, d.Route.ConfigJSON)
	}
	// Connections opened while the tunnel asked for nothing are not checked per
	// request. Close them, so a login or password applies to everyone at once.
	if (p.Type == proto.ProxyKindHTTP || p.Type == proto.ProxyKindHTTPS) &&
		pol.RequiresVisitorAuth() && !previous.RequiresVisitorAuth() {
		target.CloseProxyConns(proxyID)
	}
	// Cut any ESTABLISHED keep-alive connection the new policy now denies, so a
	// fresh denylist entry takes effect immediately instead of only on the next
	// new connection (a browser holds its connection open otherwise).
	cut := target.CloseProxyConnsDenied(proxyID, pol)
	a.logger.Info("hot policy update applied",
		"tunnel_id", d.Route.ID, "proxy_id", proxyID,
		"has_ip_rules", pol.HasIPRules(), "conns_cut", cut)
}

func (a *routeApplier) OnRemoteDelta(d configclient.Delta) {
	a.logger.Debug("remote delta noted",
		"kind", d.Kind, "edge", d.Route.EdgeNodeID,
		"tunnel_id", d.Route.ID, "domain", d.Route.Domain)
	// even a "remote" route may belong to a client currently
	// connected to THIS edge (unassigned edge_node_id=0 routes land here).
	a.forwardToClient(d)
}

// forwardToClient finds the live session whose DeviceID matches
// d.Route.ClientID and sends a CONFIG_PUSH frame announcing the
// upsert/delete. No-op when no matching session, when manager isn't
// wired, or when the route carries no client_id.
func (a *routeApplier) forwardToClient(d configclient.Delta) {
	if a.manager == nil || d.Route.ClientID <= 0 {
		return
	}
	var target *session.Session
	a.manager.All(func(s *session.Session) bool {
		if s.DeviceID == d.Route.ClientID {
			target = s
			return false // stop iteration
		}
		return true
	})
	if target == nil {
		return
	}
	push := buildConfigPushFromDelta(d, a.baseDomain)
	if push == nil {
		return
	}
	if err := target.SendControl(protocolFrameConfigPush, push); err != nil {
		a.logger.Debug("forward to client failed",
			"client_id", d.Route.ClientID, "err", err)
		return
	}
	a.logger.Info("delta forwarded to client",
		"client_id", d.Route.ClientID,
		"session_id", target.ID,
		"kind", d.Kind, "tunnel_id", d.Route.ID)
}

// runDenySweeper pumps state from the usage deny hook into the live
// session set. Runs every 2s — denial signals are NATS-driven so this
// is just a "did the deny set change, propagate to sessions" loop.
//
// Sessions whose tenantID parses to an org_id present in the hook get
// SetBlockReason(reason); on Allow the block is cleared.
func runDenySweeper(ctx context.Context, logger *slog.Logger, mgr *session.Manager, hook *usage.DenyHook) error {
	if hook == nil {
		<-ctx.Done()
		return nil
	}
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			mgr.All(func(s *session.Session) bool {
				org, err := strconvAtoi64(s.TenantID)
				if err != nil || org <= 0 {
					return true
				}
				blocked, reason := hook.IsBlocked(org)
				if blocked {
					if was, _ := s.IsBlocked(); !was {
						logger.Info("session blocked by usage deny",
							"session_id", s.ID, "org", org, "reason", reason)
					}
					s.SetBlockReason(reason)
				} else {
					if was, _ := s.IsBlocked(); was {
						logger.Info("session unblocked",
							"session_id", s.ID, "org", org)
					}
					s.SetBlockReason("")
				}
				return true
			})
		}
	}
}

// usageReportInterval reads CALABI_USAGE_REPORT_INTERVAL_MS to override
// the usage reporter cadence.
// Unset / 0 / invalid keeps the
// usage.DefaultReportInterval (60s). The metering bucket is still
// per-minute, so 60s is the finest useful setting; 300s ≈ ÷5 cost.
func usageReportInterval(logger *slog.Logger) time.Duration {
	v := os.Getenv("CALABI_USAGE_REPORT_INTERVAL_MS")
	if v == "" {
		return 0
	}
	ms, err := strconvAtoi64(v)
	if err != nil || ms <= 0 {
		logger.Warn("ignoring invalid CALABI_USAGE_REPORT_INTERVAL_MS", "value", v)
		return 0
	}
	d := time.Duration(ms) * time.Millisecond
	logger.Info("usage report interval overridden", "interval", d.String())
	return d
}

// meshOwnerSource adapts *tunnelstore.Client to meshresolver.OwnerSource,
// mapping the tunnelstore.OwnerEntry wire shape to meshresolver.Owner.
// Works in both cluster mode and bff-edge mode (bff-edge proxies
// ResolveOwners + ListEdges as of 2026-06-03, so same-region mesh runs
// over the bff-edge gateway too).
type meshOwnerSource struct{ tc *tunnelstore.Client }

func (m meshOwnerSource) ResolveOwners(ctx context.Context, baseDomain, knownGen string) ([]meshresolver.Owner, string, bool, error) {
	rows, gen, unchanged, err := m.tc.ResolveOwners(ctx, baseDomain, knownGen)
	if err != nil {
		return nil, "", false, err
	}
	if unchanged {
		return nil, gen, true, nil
	}
	out := make([]meshresolver.Owner, 0, len(rows))
	for _, r := range rows {
		out = append(out, meshresolver.Owner{Domain: r.Domain, EdgeNodeID: r.EdgeNodeID})
	}
	return out, gen, false, nil
}

// meshEdgeDirectory adapts *identity.Verifier to meshresolver.EdgeDirectory.
type meshEdgeDirectory struct{ v *identity.Verifier }

func (m meshEdgeDirectory) ListEdges(ctx context.Context, region string) ([]meshresolver.Edge, error) {
	rows, err := m.v.ListEdges(ctx, region)
	if err != nil {
		return nil, err
	}
	out := make([]meshresolver.Edge, 0, len(rows))
	for _, e := range rows {
		out = append(out, meshresolver.Edge{
			EdgeNodeID:   e.EdgeNodeID,
			Region:       e.Region,
			InternalAddr: e.InternalAddr,
			Healthy:      e.Healthy,
		})
	}
	return out, nil
}
