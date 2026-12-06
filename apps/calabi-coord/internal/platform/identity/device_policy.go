package identity

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/calabinet/calabi/apps/calabi-coord/internal/core"
	pb "github.com/calabinet/calabi/pkg/hooks-proto/hookspb"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

const devicePolicyInterval = 10 * time.Second
const devicePolicyExpiry = 45 * time.Second

type devicePolicyReader interface {
	GetDeviceMeshPolicy(context.Context, *pb.GetDeviceMeshPolicyRequest, ...grpc.CallOption) (*pb.GetDeviceMeshPolicyResponse, error)
}

type deviceBinding struct {
	user int64
	key  meshproto.NodeKey
}

type orgDevicePolicy struct {
	requireProof bool
	bindings     map[deviceBinding]bool // true = suspended
}

type deviceMeshPolicy struct {
	orgs    map[core.MeshnetID]orgDevicePolicy
	readAt  time.Time
	expired bool
}

// DevicePolicy applies the same device authorization to existing peer maps as
// the identity service applies to new registrations.
type DevicePolicy struct {
	reader  devicePolicyReader
	logger  *slog.Logger
	current atomic.Pointer[deviceMeshPolicy]
}

func (a *Authenticator) DevicePolicy() *DevicePolicy {
	reader, ok := a.client.(devicePolicyReader)
	if !ok {
		return nil
	}
	return &DevicePolicy{reader: reader, logger: a.logger}
}

func (p *DevicePolicy) Allows(n *core.Node) bool {
	current := p.current.Load()
	if current == nil {
		return false
	}
	org := current.orgs[n.Meshnet]
	kind, id, _ := strings.Cut(n.EnrolledBy, ":")
	user := int64(0)
	switch kind {
	case "user":
		user, _ = strconv.ParseInt(id, 10, 64)
		if user <= 0 {
			return !org.requireProof
		}
	case "apikey":
		// Agent registrations are organization-owned.
	default:
		return !org.requireProof
	}
	suspended, bound := org.bindings[deviceBinding{user: user, key: n.NodeKey}]
	return !suspended && (!org.requireProof || (bound && !current.expired))
}

func (p *DevicePolicy) Refresh(ctx context.Context, notif *core.Notifier) error {
	ctx, cancel := context.WithTimeout(ctx, devicePolicyInterval)
	defer cancel()
	next, err := p.load(ctx)
	if status.Code(err) == codes.Unimplemented && p.current.Load() == nil {
		// This IdentityHooks implementation supports only legacy access.
		p.current.Store(&deviceMeshPolicy{})
		return nil
	}
	if err != nil {
		old := p.current.Load()
		if old != nil && !old.expired && time.Since(old.readAt) >= devicePolicyExpiry {
			p.current.Store(&deviceMeshPolicy{orgs: old.orgs, readAt: old.readAt, expired: true})
			for id, org := range old.orgs {
				if org.requireProof {
					notif.Bump(id)
				}
			}
		}
		return err
	}
	old := p.current.Swap(next)
	if old == nil {
		return nil
	}
	for id, org := range old.orgs {
		n := next.orgs[id]
		if org.requireProof != n.requireProof || !maps.Equal(org.bindings, n.bindings) || (old.expired && n.requireProof) {
			notif.Bump(id)
		}
	}
	for id := range next.orgs {
		if _, existed := old.orgs[id]; !existed {
			notif.Bump(id)
		}
	}
	return nil
}

func (p *DevicePolicy) load(ctx context.Context) (*deviceMeshPolicy, error) {
	policy := &deviceMeshPolicy{orgs: make(map[core.MeshnetID]orgDevicePolicy), readAt: time.Now()}
	var requiredOrgs []int64
	var cursor int64
	for {
		page, err := p.reader.GetDeviceMeshPolicy(ctx, &pb.GetDeviceMeshPolicyRequest{AfterDeviceId: cursor})
		if err != nil {
			return nil, err
		}
		if cursor == 0 {
			requiredOrgs = page.GetProofRequiredOrgIds()
			for _, id := range requiredOrgs {
				policy.orgs[core.MeshnetID(id)] = orgDevicePolicy{requireProof: true}
			}
		} else if !slices.Equal(page.GetProofRequiredOrgIds(), requiredOrgs) {
			return nil, status.Error(codes.Aborted, "device proof policy changed while reading pages")
		}
		for _, row := range page.GetBindings() {
			key, err := meshproto.ParseNodeKey(row.GetPublicKey())
			if err != nil || key.IsZero() {
				return nil, status.Error(codes.Internal, "invalid device mesh policy key")
			}
			id := core.MeshnetID(row.GetOrgId())
			org := policy.orgs[id]
			if org.bindings == nil {
				org.bindings = make(map[deviceBinding]bool)
			}
			org.bindings[deviceBinding{user: row.GetUserId(), key: key}] = row.GetSuspended()
			policy.orgs[id] = org
		}
		next := page.GetNextDeviceId()
		if next == 0 {
			return policy, nil
		}
		if next <= cursor {
			return nil, status.Error(codes.Internal, "device mesh policy cursor did not advance")
		}
		cursor = next
	}
}

func (p *DevicePolicy) Run(ctx context.Context, notif *core.Notifier) {
	ticker := time.NewTicker(devicePolicyInterval)
	defer ticker.Stop()
	for {
		if err := p.Refresh(ctx, notif); err != nil && status.Code(err) != codes.Unimplemented {
			p.logger.Warn("could not refresh device mesh policy", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
