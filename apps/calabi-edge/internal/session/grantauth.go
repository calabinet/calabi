package session

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
	proto "github.com/calabinet/calabi/pkg/protocol"
)

// Grant authentication — how a self-hosted edge accepts a device.
//
// The device's coordinator is the one identity it has. The edge holds that
// coordinator's public key and checks two things:
//
//   - the grant: the coordinator's signed statement that a node key belongs to
//     one of its meshnets, authorized to publish until a deadline;
//   - the proof: the device answering this connection's challenge
//     (HELLO_ACK.auth_challenge) with that node key's private half, which is
//     what makes a grant anyone could have seen useless to anyone but its node.
//
// Publishing grants are short-lived. The device sends a renewed one (AUTH_REFRESH)
// before it runs out; a session whose grant expires unrenewed is ended.
//
// The coordinator is also asked directly, at sign-in and whenever it says that
// something changed, so that a device deleted, disabled or signed out there loses
// its tunnels at once. Only its refusal counts: a coordinator that is away says
// nothing about a device, whose grant then stands until it runs out.

var (
	// ErrPublishDenied: the coordinator says this device may not publish.
	ErrPublishDenied = errors.New("this device may not publish endpoints")
	// ErrRegistryUnavailable: the coordinator was not asked, or gave no answer.
	ErrRegistryUnavailable = errors.New("the coordinator could not be asked")
)

// NamesLostError says which of a session's names are not its device's (see
// Proxy.publicName). It is an ErrDomainReserved.
type NamesLostError struct{ Names []string }

func (e *NamesLostError) Error() string {
	return ErrDomainReserved.Error() + ": " + strings.Join(e.Names, ", ")
}
func (e *NamesLostError) Unwrap() error { return ErrDomainReserved }

// GrantAuth checks grants against the coordinator this edge belongs to.
type GrantAuth interface {
	// EndpointUpdates returns a channel closed when sessions should recheck
	// their device. Nil: never.
	EndpointUpdates() <-chan struct{}
	// CheckEndpoint asks the coordinator about a device now; RecheckEndpoint
	// asks along with every other session's recheck. Both return nil,
	// ErrPublishDenied, ErrDomainReserved (a recheck: *NamesLostError), or an
	// error that is no verdict.
	CheckEndpoint(context.Context, meshproto.EndpointCheck) error
	RecheckEndpoint(context.Context, meshproto.EndpointCheck) error
	// NamesEnforced is whether the coordinator last said that it enforces whose
	// a name is.
	NamesEnforced() bool
	// VerifyGrant checks the grant's signature and that it is valid at now and
	// good for this edge, and returns what it says.
	VerifyGrant(grant []byte, now time.Time) (meshproto.RelayGrant, error)
}

// authenticateGrant accepts auth by its grant and proof, and records on the
// session what the grant said.
func (s *Session) authenticateGrant(grants GrantAuth, ch meshproto.EdgeChallenge, ephPriv [meshproto.KeyLen]byte, auth *proto.AuthRequest) (tenantID, workspaceID, clientID string, err error) {
	if len(auth.Grant) == 0 {
		return "", "", "", fmt.Errorf("no grant: this edge accepts devices of its coordinator only")
	}
	g, err := grants.VerifyGrant(auth.Grant, time.Now())
	if err != nil {
		return "", "", "", err
	}
	if err := meshproto.OpenEdgeProof(ch, ephPriv, g.Node, auth.Proof); err != nil {
		return "", "", "", err
	}
	if err := grants.CheckEndpoint(context.Background(), meshproto.EndpointCheck{Node: g.Node, Meshnet: g.Meshnet}); errors.Is(err, ErrPublishDenied) {
		return "", "", "", err
	}
	s.mu.Lock()
	s.grants, s.grantNode, s.grantExpiry, s.grantMeshnet = grants, g.Node, g.Expiry, g.Meshnet
	s.grantDomains = g.DomainsRequired
	s.mu.Unlock()
	return strconv.FormatInt(g.Meshnet, 10), "default", g.Node.String(), nil
}

// handleAuthRefresh takes a renewed grant. It must be for the node this
// session proved; anything else ends the session.
func (s *Session) handleAuthRefresh(f proto.Frame) {
	s.mu.Lock()
	grants, node, meshnet := s.grants, s.grantNode, s.grantMeshnet
	s.mu.Unlock()
	if grants == nil {
		s.logger.Debug("AUTH_REFRESH on a session that did not authenticate by grant; ignored")
		return
	}
	var req proto.AuthRefresh
	if err := proto.Unmarshal(f.Payload, &req); err != nil {
		s.endForGrant("calabi.err.auth.invalid_grant", "malformed AUTH_REFRESH: "+err.Error())
		return
	}
	g, err := grants.VerifyGrant(req.Grant, time.Now())
	switch {
	case err != nil:
		s.endForGrant("calabi.err.auth.invalid_grant", "renewed grant refused: "+err.Error())
	case g.Node != node || g.Meshnet != meshnet:
		s.endForGrant("calabi.err.auth.invalid_grant", "renewed grant is for another device")
	default:
		// Not checked with the coordinator, which just signed it: a revocation
		// since then has its own way here (watchGrantExpiry).
		s.mu.Lock()
		if g.Expiry.After(s.grantExpiry) {
			s.grantExpiry, s.grantDomains = g.Expiry, g.DomainsRequired
		}
		s.mu.Unlock()
	}
}

// watchGrantExpiry ends the session when its grant runs out without a renewal,
// or the coordinator says its device may no longer publish. When only a name is
// not the device's any more, it ends that proxy. A no-op for a session that did
// not authenticate by grant.
func (s *Session) watchGrantExpiry(ctx context.Context, closeProxy func(p *Proxy, event, reason string)) {
	s.mu.Lock()
	grants := s.grants
	s.mu.Unlock()
	if grants == nil {
		return
	}
	// Taken before each recheck, so that a change during one is not missed.
	updates := grants.EndpointUpdates()
	for {
		s.mu.Lock()
		exp := s.grantExpiry
		s.mu.Unlock()
		wait := time.Until(exp)
		if wait <= 0 {
			s.endForGrant("calabi.err.auth.grant_expired", "the device's grant expired and was not renewed")
			return
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-s.closedCh:
			t.Stop()
			return
		case <-t.C:
			continue
		case <-updates:
			t.Stop()
		}
		updates = grants.EndpointUpdates()
		rctx, cancel := context.WithDeadline(ctx, exp)
		err := grants.RecheckEndpoint(rctx, s.endpointCheck())
		cancel()
		var lost *NamesLostError
		switch {
		case errors.As(err, &lost) && s.takesServerClose:
			s.closeLostNames(lost.Names, closeProxy)
		case errors.Is(err, ErrPublishDenied), errors.Is(err, ErrDomainReserved):
			// An older client would not notice that a proxy is gone. It signs in
			// again and gets the rest back.
			s.endForGrant("calabi.err.auth.invalid_grant", err.Error())
			return
		}
	}
}

// endForGrant tells the device why, and ends the session.
func (s *Session) endForGrant(key, why string) {
	s.logger.Info("ending session: its grant is no longer good", "reason", why, "client_id", s.ClientID)
	// Revocation must not depend on a peer draining its control stream.
	timer := time.AfterFunc(time.Second, func() { _ = s.Close() })
	defer timer.Stop()
	_ = s.sendError(proto.CodeAuthInvalidToken, key, why)
	_ = s.Close()
}

// closeLostNames ends the proxies on names, and tells the client.
func (s *Session) closeLostNames(names []string, closeProxy func(p *Proxy, event, reason string)) {
	for _, p := range s.Proxies() {
		if !slices.Contains(names, p.publicName()) || s.takeProxy(p.ID) == nil {
			continue
		}
		closeProxy(p, "name_lost", ErrDomainReserved.Error())
		// In the background: the client may not be reading, and what else it
		// loses must not wait for it.
		go func() {
			_ = s.SendControl(proto.FrameCloseProxy, &proto.CloseProxyRequest{ProxyID: p.ID, Reason: ErrDomainReserved.Error()})
		}()
	}
}

// publicName is what the proxy is reached by, in the form a coordinator is
// asked about it: a domain, or "tcp:7001" (GrantAuth adds the edge's host).
func (p *Proxy) publicName() string {
	if p.Domain != "" {
		return p.Domain
	}
	return portName(p.Type, p.RemotePort)
}

func portName(kind proto.ProxyKind, port uint32) string {
	return strings.ToLower(string(kind)) + ":" + strconv.FormatUint(uint64(port), 10)
}

// endpointCheck is the question a recheck asks about this session. It names the
// session's endpoints whatever the grant says: whether they matter may have
// changed since that was signed, and the coordinator knows.
func (s *Session) endpointCheck() meshproto.EndpointCheck {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := meshproto.EndpointCheck{Meshnet: s.grantMeshnet, Node: s.grantNode}
	for _, p := range s.proxies {
		q.Names = append(q.Names, meshproto.EndpointName{Name: p.publicName(), Auto: p.AutoName})
	}
	return q
}

// authorizeEndpoint decides whether this session may open one more endpoint,
// under name (Proxy.publicName); auto: the edge picked it. Platform sessions use
// their own control plane.
//
// While the coordinator enforces whose a name is — the grant says so, or the
// coordinator has since — it must be confirmed first, and one that cannot be is refused. Otherwise the grant is
// enough.
func (s *Session) authorizeEndpoint(ctx context.Context, name string, auto bool) error {
	s.mu.Lock()
	grants, exp, required := s.grants, s.grantExpiry, s.grantDomains
	q := meshproto.EndpointCheck{Meshnet: s.grantMeshnet, Node: s.grantNode, Claim: &meshproto.EndpointName{Name: name, Auto: auto}}
	s.mu.Unlock()
	if grants == nil {
		return nil
	}
	if !time.Now().Before(exp) {
		return fmt.Errorf("publishing grant expired")
	}
	if !required && !grants.NamesEnforced() {
		return nil
	}
	err := grants.CheckEndpoint(ctx, q)
	if err != nil && !errors.Is(err, ErrPublishDenied) && !errors.Is(err, ErrDomainReserved) {
		s.logger.Error("refusing an endpoint: this server enforces which device an address belongs to, and that could not be confirmed", "address", name, "err", err)
	}
	return err
}
