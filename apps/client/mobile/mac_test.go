package mobile

import (
	"encoding/json"
	"fmt"
	"testing"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
	meshpb "github.com/calabinet/calabi/pkg/mesh-proto/meshpb"
)

func TestMacPreparationUsesAuthenticatedOwnMacIdentity(t *testing.T) {
	useMemoryTUNs(t)
	ownMacKey, err := meshproto.ParseNodeKey(testNodeKey(2))
	if err != nil {
		t.Fatal(err)
	}
	otherMacKey, _ := meshproto.ParseNodeKey(testNodeKey(3))
	winKey, _ := meshproto.ParseNodeKey(testNodeKey(4))
	_, address := startFakeCoord(t, &meshpb.NetMap{
		Self: &meshpb.Peer{NodeId: 11, OverlayAddr: "100.64.0.7"},
		Peers: []*meshpb.Peer{
			{NodeId: 12, NodeKey: ownMacKey.String(), OverlayAddr: "100.64.0.38", AllowedIps: []string{"100.64.0.38/32"}, Name: "studio-mac", Os: "darwin", SameOwner: true},
			{NodeId: 13, NodeKey: otherMacKey.String(), OverlayAddr: "100.64.0.39", AllowedIps: []string{"100.64.0.39/32"}, Name: "other-mac", Os: "darwin", SameOwner: false},
			{NodeId: 14, NodeKey: winKey.String(), OverlayAddr: "100.64.0.40", AllowedIps: []string{"100.64.0.40/32"}, Name: "workstation", Os: "windows", SameOwner: true},
		},
	})
	c := newTestCore(t, &fakeBFF{enrollment: fmt.Sprintf(`{"enabled":true,"coord_addr":%q,"relay_addr":"127.0.0.1:1","org_id":7}`, address)}, &fakePlatform{})
	c.cfg.RemoteDesktopP0 = true
	c.api = c.routes()
	post := func(path string, value map[string]any) (int, map[string]any) {
		b, _ := json.Marshal(value)
		return call(t, c, "POST", "/v1/remote/mac/"+path, string(b))
	}

	if code, _ := post("prepare", map[string]any{"device_key": ownMacKey.String()}); code != 403 {
		t.Fatalf("disconnected prepare = %d", code)
	}
	signIn(t, c)
	if err := c.Connect(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "Mac identity", func() bool { _, err := c.resolveNative(ownMacKey.String(), macKind); return err == nil })

	// Targets lists only darwin peers, marking only same-owner peers as available.
	code, targets := call(t, c, "GET", "/v1/remote/mac/targets", "")
	if code != 200 || targets["available"] != true {
		t.Fatalf("targets = %d %v", code, targets)
	}
	items, _ := targets["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("expected 2 darwin targets, got %d: %v", len(items), items)
	}

	for _, forbidden := range []string{otherMacKey.String(), winKey.String(), "100.64.0.38", "unregistered"} {
		if code, _ := post("prepare", map[string]any{"device_key": forbidden}); code != 403 {
			t.Errorf("forbidden target %q = %d", forbidden, code)
		}
	}
	for _, field := range []string{"host", "port", "account", "password"} {
		if code, _ := post("prepare", map[string]any{"device_key": ownMacKey.String(), field: "forbidden"}); code != 400 {
			t.Errorf("unexpected %s accepted: %d", field, code)
		}
	}

	// The Windows computer takes the same kind of ticket on its own routes and port, and neither
	// kind can be prepared for the other.
	win := func(path, body string) (int, map[string]any) {
		return call(t, c, "POST", "/v1/remote/win-native/"+path, body)
	}
	if code, targets := call(t, c, "GET", "/v1/remote/win-native/targets", ""); code != 200 || len(targets["items"].([]any)) != 1 {
		t.Fatalf("windows targets = %d %v", code, targets)
	}
	if code, _ := win("prepare", `{"device_key":"`+ownMacKey.String()+`"}`); code != 403 {
		t.Errorf("Mac prepared as a Windows computer = %d", code)
	}
	code, prepared := win("prepare", `{"device_key":"`+winKey.String()+`"}`)
	if code != 200 || prepared["host"] != "100.64.0.40" || prepared["port"] != float64(17404) {
		t.Fatalf("windows prepared = %d %v", code, prepared)
	}
	winToken, _ := prepared["token"].(string)
	if code, got := win("verify", `{"token":"`+winToken+`"}`); code != 200 {
		t.Fatalf("windows verify = %d %v", code, got)
	}
	if code, _ := win("close", `{"token":"`+winToken+`"}`); code != 200 {
		t.Fatalf("windows close = %d", code)
	}

	code, prepared = post("prepare", map[string]any{"device_key": ownMacKey.String()})
	if code != 200 || prepared["host"] != "100.64.0.38" || prepared["local"] != "100.64.0.7" || prepared["port"] != float64(17403) {
		t.Fatalf("prepared = %d %v", code, prepared)
	}
	token, _ := prepared["token"].(string)
	if len(token) != 64 {
		t.Fatalf("unexpected token length %d", len(token))
	}

	if code, _ := post("verify", map[string]any{"token": token}); code != 200 {
		t.Fatalf("verify valid token = %d", code)
	}
	if code, _ := post("verify", map[string]any{"token": "unknown"}); code != 403 {
		t.Fatalf("verify unknown token = %d", code)
	}

	// Temporary mesh reconnect returns 503 mesh_reconnecting and keeps the ticket alive.
	e := c.currentEngine()
	e.mu.Lock()
	previousState := e.state
	e.state = stateConnecting
	e.mu.Unlock()
	if code, body := post("verify", map[string]any{"token": token}); code != 503 || body["reason"] != "mesh_reconnecting" {
		t.Fatalf("temporary mesh reconnect must pause, got %d %v", code, body)
	}
	e.mu.Lock()
	e.state = stateDisabled
	e.mu.Unlock()
	if code, _ := post("verify", map[string]any{"token": token}); code != 403 {
		t.Fatalf("disabled identity must not recover, got %d", code)
	}
	e.mu.Lock()
	e.state = previousState
	e.mu.Unlock()

	if code, _ := post("verify", map[string]any{"token": token}); code != 200 {
		t.Fatalf("verify after recovery = %d", code)
	}
	if code, _ := post("close", map[string]any{"token": token}); code != 200 {
		t.Fatalf("close = %d", code)
	}
	if code, _ := post("verify", map[string]any{"token": token}); code != 403 {
		t.Fatalf("closed token still accepted: %d", code)
	}
}
