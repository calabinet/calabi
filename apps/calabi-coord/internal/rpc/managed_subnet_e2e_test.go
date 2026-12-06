package rpc

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/calabinet/calabi/apps/calabi-coord/internal/adminhttp"
	"github.com/calabinet/calabi/apps/calabi-coord/internal/core"
	meshpb "github.com/calabinet/calabi/pkg/mesh-proto/meshpb"
)

// End-to-end gRPC + admin HTTP flow for managed subnet approval:
//  1. OpenWrt advertises 192.168.50.0/24 under managed policy (AutoApproveAllRoutes=false).
//  2. A consumer device's live PullNetMap stream does NOT receive 192.168.50.0/24 before approval.
//  3. Approving the single route via POST .../routes/approve immediately pushes it to the consumer.
//  4. Revoking the single route via POST .../routes/revoke immediately removes it from the consumer.
func TestManagedSubnetApproveAndRevokeLiveNetMap(t *testing.T) {
	coord := &core.Coordinator{
		Nodes:                core.NewMemNodeStore(),
		Policy:               core.AllowAllPolicy{},
		Settings:             core.NewMemSettingsStore(),
		IPAM:                 core.NewMemIPAM(),
		DERP:                 core.StaticDERP{Map: core.DERPMap{Regions: []core.DERPRegion{{Code: "lax"}}}},
		DefaultDERPHome:      "lax",
		Presence:             core.NewPresence(),
		AutoApproveAllRoutes: false, // managed mode
		Logger:               slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	auth := core.StaticAuth{Keys: map[string]core.Identity{
		"selfhost-key": {Meshnet: 1},
	}}
	notif := core.NewNotifier()
	lis := bufconn.Listen(1 << 20)
	gs := grpc.NewServer()
	meshpb.RegisterCoordinatorServer(gs, New(coord, auth, notif, slog.New(slog.NewTextHandler(io.Discard, nil))))
	go func() { _ = gs.Serve(lis) }()
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial bufconn: %v", err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
		gs.Stop()
		_ = lis.Close()
	})
	client := meshpb.NewCoordinatorClient(conn)
	adminHandler := adminhttp.New(coord, notif, slog.New(slog.NewTextHandler(io.Discard, nil)))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. OpenWrt joins and advertises its LAN subnet.
	owKey, owPriv := newKeyPair(t)
	owReg, err := enrollAs(ctx, client, "selfhost-key", "openwrt", owKey, owPriv, func(r *meshpb.RegisterNodeRequest) {
		r.AdvertisedRoutes = []string{"192.168.50.0/24"}
	})
	if err != nil {
		t.Fatalf("enroll openwrt: %v", err)
	}

	// 2. Consumer joins and opens a live PullNetMap stream.
	consumer := enroll(t, client, "selfhost-key", "laptop")
	stream, err := client.PullNetMap(ctx, &meshpb.PullNetMapRequest{
		NodeId:       consumer.id,
		SessionToken: consumer.token,
	})
	if err != nil {
		t.Fatalf("PullNetMap: %v", err)
	}

	hasSubnet := func(nm *meshpb.NetMap, cidr string) bool {
		for _, p := range nm.GetPeers() {
			if p.GetNodeId() != owReg.GetNodeId() {
				continue
			}
			for _, aip := range p.GetAllowedIps() {
				if aip == cidr {
					return true
				}
			}
		}
		return false
	}

	// Before approval: consumer receives OpenWrt peer, but NOT the unapproved subnet.
	nm1, err := stream.Recv()
	if err != nil {
		t.Fatalf("recv initial netmap: %v", err)
	}
	if hasSubnet(nm1, "192.168.50.0/24") {
		t.Fatalf("unapproved subnet leaked to consumer before approval: %+v", nm1.GetPeers())
	}

	// 3. Admin approves the single subnet route -> consumer receives updated NetMap with the subnet.
	approvePath := fmt.Sprintf("/admin/meshnets/1/nodes/%d/routes/approve", owReg.GetNodeId())
	rr := httptest.NewRecorder()
	adminHandler.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, approvePath, strings.NewReader(`{"route":"192.168.50.0/24"}`)))
	if rr.Code != http.StatusOK {
		t.Fatalf("approve route status = %d, body = %s", rr.Code, rr.Body.String())
	}
	nm2, err := stream.Recv()
	if err != nil {
		t.Fatalf("recv netmap after approve: %v", err)
	}
	if !hasSubnet(nm2, "192.168.50.0/24") {
		t.Fatalf("approved subnet missing from consumer netmap after approve: %+v", nm2.GetPeers())
	}

	// 4. Admin revokes the single subnet route -> subnet disappears from consumer NetMap.
	revokePath := fmt.Sprintf("/admin/meshnets/1/nodes/%d/routes/revoke", owReg.GetNodeId())
	rr = httptest.NewRecorder()
	adminHandler.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, revokePath, strings.NewReader(`{"route":"192.168.50.0/24"}`)))
	if rr.Code != http.StatusOK {
		t.Fatalf("revoke route status = %d, body = %s", rr.Code, rr.Body.String())
	}
	nm3, err := stream.Recv()
	if err != nil {
		t.Fatalf("recv netmap after revoke: %v", err)
	}
	if hasSubnet(nm3, "192.168.50.0/24") {
		t.Fatalf("revoked subnet remained in consumer netmap after revoke: %+v", nm3.GetPeers())
	}
}
