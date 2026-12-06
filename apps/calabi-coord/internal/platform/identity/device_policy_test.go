package identity

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"google.golang.org/grpc"

	"github.com/calabinet/calabi/apps/calabi-coord/internal/core"
	pb "github.com/calabinet/calabi/pkg/hooks-proto/hookspb"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

type testDevicePolicyReader struct {
	response *pb.GetDeviceMeshPolicyResponse
	second   *pb.GetDeviceMeshPolicyResponse
	err      error
}

func (r *testDevicePolicyReader) GetDeviceMeshPolicy(_ context.Context, req *pb.GetDeviceMeshPolicyRequest, _ ...grpc.CallOption) (*pb.GetDeviceMeshPolicyResponse, error) {
	if req.GetAfterDeviceId() != 0 {
		return r.second, r.err
	}
	return r.response, r.err
}

func TestDeviceMeshPolicyUpdatesExistingSubscribers(t *testing.T) {
	first := &core.Node{Meshnet: 7, NodeKey: meshproto.NodeKey{1}, EnrolledBy: "apikey:99"}
	second := &core.Node{Meshnet: 7, NodeKey: meshproto.NodeKey{2}, EnrolledBy: "user:4"}
	legacy := &core.Node{Meshnet: 7, NodeKey: meshproto.NodeKey{3}, EnrolledBy: "user:4"}
	other := &core.Node{Meshnet: 8, NodeKey: first.NodeKey, EnrolledBy: first.EnrolledBy}
	r := &testDevicePolicyReader{response: &pb.GetDeviceMeshPolicyResponse{
		ProofRequiredOrgIds: []int64{7},
		Bindings:            []*pb.DeviceMeshBinding{{OrgId: 7, PublicKey: first.NodeKey.String()}},
		NextDeviceId:        123,
	}, second: &pb.GetDeviceMeshPolicyResponse{
		ProofRequiredOrgIds: []int64{7},
		Bindings:            []*pb.DeviceMeshBinding{{OrgId: 7, PublicKey: second.NodeKey.String(), UserId: 4}},
	}}
	p := &DevicePolicy{reader: r, logger: slog.Default()}
	ctx := context.Background()
	notifier := core.NewNotifier()
	if err := p.Refresh(ctx, notifier); err != nil {
		t.Fatal(err)
	}
	if !p.Allows(first) || !p.Allows(second) || p.Allows(legacy) || !p.Allows(other) {
		t.Fatal("initial policy failed to preserve the configured organization boundary")
	}
	signals, unsubscribe := notifier.Subscribe(7, 1)
	defer unsubscribe()
	r.response.Bindings[0].Suspended = true
	if err := p.Refresh(ctx, notifier); err != nil {
		t.Fatal(err)
	}
	select {
	case <-signals:
	default:
		t.Fatal("suspension did not invalidate existing netmaps")
	}
	if p.Allows(first) || !p.Allows(second) || !p.Allows(other) {
		t.Fatal("suspension affected the wrong device")
	}
	current := p.current.Load()
	p.current.Store(&deviceMeshPolicy{orgs: current.orgs, readAt: time.Now().Add(-time.Minute)})
	r.err = errors.New("identity unavailable")
	if err := p.Refresh(ctx, notifier); err == nil {
		t.Fatal("policy refresh unexpectedly succeeded")
	}
	if p.Allows(second) || !p.Allows(other) {
		t.Fatal("expired policy must close managed mesh access only")
	}
}
