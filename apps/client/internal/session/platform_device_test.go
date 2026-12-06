package session

import (
	"context"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/mesh"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
	proto "github.com/calabinet/calabi/pkg/protocol"
)

func TestHandshakeProvesRegisteredPlatformDevice(t *testing.T) {
	mux, server := newYamuxMuxPair(t)
	if err := server.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	ctrl := newFrameStream(server)
	key, err := mesh.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	client := New(slog.Default(), mux, "test-token", "test-device")
	client.SetPlatformDeviceKey(PlatformDeviceKey{NodeKey: key.Public(), NodePriv: key})
	done := make(chan error, 1)
	go func() { done <- client.Handshake(context.Background()) }()

	frame, err := ctrl.Read()
	var hello proto.HelloRequest
	if err != nil || frame.Type != proto.FrameHello || proto.Unmarshal(frame.Payload, &hello) != nil {
		t.Fatalf("expected HELLO: %v", err)
	}
	if !slices.Contains(hello.Features, proto.FeaturePlatformDeviceProof) {
		t.Fatal("client did not request device proof")
	}
	challenge, private, err := meshproto.NewEdgeChallenge()
	if err != nil {
		t.Fatal(err)
	}
	if err := ctrl.WritePayload(proto.FrameHelloAck, &proto.HelloAck{
		Features: []string{proto.FeaturePlatformDeviceProof}, AuthChallenge: challenge.Encode(),
	}); err != nil {
		t.Fatal(err)
	}
	frame, err = ctrl.Read()
	var auth proto.AuthRequest
	if err != nil || frame.Type != proto.FrameAuth || proto.Unmarshal(frame.Payload, &auth) != nil {
		t.Fatalf("expected AUTH: %v", err)
	}
	if auth.Token != "test-token" || auth.DevicePublicKey != key.Public().String() || len(auth.Grant) != 0 {
		t.Fatal("client did not use its platform credentials")
	}
	if err := meshproto.OpenEdgeProof(challenge, private, key.Public(), auth.Proof); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.WritePayload(proto.FrameAuthResp, &proto.AuthResponse{}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
