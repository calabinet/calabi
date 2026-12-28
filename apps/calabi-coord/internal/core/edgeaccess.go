package core

import (
	"context"
	"crypto/ed25519"
	"time"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// Edges a self-hosted coordinator's nodes serve tunnels through.
//
// On a self-hosted server the coordinator is the one identity a device has. The
// edge accepts a dedicated short-lived publishing grant. The network map
// carries only relay credentials.

// PublishGrantTTL is how long a publishing grant is good for. While the
// coordinator is up a revocation reaches the edge at once, whatever this is. It
// bounds how long an unreachable coordinator can keep a revoked device
// published, against how long an outage may last before healthy ones are cut: a
// client renewing with a third left (2.14.0 and older) rides out about 3
// minutes, one renewing at half about 4 and a half.
const PublishGrantTTL = 10 * time.Minute

// Edge is one edge as a node dials it.
type Edge struct {
	// Addr is host:port of the edge's control listener, as devices reach it.
	Addr string
	// Pin is meshproto.CertPin of the certificate the edge presents. Empty means
	// the certificate is checked against the system's roots and the host name.
	Pin string
}

// EdgeDirectory lists the edges. Its answer may change at any time — an edge
// presenting a new certificate — so nodes ask again periodically and whenever
// an edge turns them away.
type EdgeDirectory interface {
	Edges() []Edge
}

// EdgeAccess returns the edges node may serve tunnels through and the grant it
// presents to them. The grant is nil when this coordinator signs none or when
// endpoints are disabled globally or for this device. An error means the
// coordinator could not find out, which is not a refusal.
func (c *Coordinator) EdgeAccess(ctx context.Context, node *Node) ([]Edge, []byte, error) {
	if node == nil || !node.Approved || node.Disabled || node.SignedOut || !c.SelfHosted() {
		return nil, nil, nil
	}
	if refused, err := c.EndpointRefusal(ctx, node.ID); err != nil || refused != "" {
		return nil, nil, err
	}
	required, err := c.DomainsRequired(ctx)
	if err != nil {
		return nil, nil, err
	}
	var edges []Edge
	if c.Edges != nil {
		edges = c.Edges.Edges()
	}
	issuer, ok := c.RelayGrants.(*SigningRelayGrantIssuer)
	if !ok || issuer == nil {
		return edges, nil, nil
	}
	grant, err := meshproto.SignPublishGrant(issuer.Key, meshproto.RelayGrant{
		Node: node.NodeKey, Meshnet: int64(node.Meshnet),
		Expiry: issuer.now().Add(PublishGrantTTL), DomainsRequired: required,
	})
	if err != nil {
		return nil, nil, err
	}
	return edges, grant, nil
}

// PublicKey is the half of the signing key edges and relays are configured
// with.
func (s *SigningRelayGrantIssuer) PublicKey() ed25519.PublicKey {
	if s == nil || len(s.Key) != ed25519.PrivateKeySize {
		return nil
	}
	return s.Key.Public().(ed25519.PublicKey)
}
