package mobile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

func TestExternalMeshAuthoritySupportsDualProcessRDP(t *testing.T) {
	appCore := newTestCoreAt(t, "http://127.0.0.1:1", &fakePlatform{})
	appCore.cfg.RemoteDesktopP0 = true
	appCore.api = appCore.routes()

	// Without an authority snapshot and with engine == nil, RDP targets are unavailable.
	code, body := call(t, appCore, http.MethodGet, "/v1/remote/rdp/targets", "")
	if code != 200 || body["available"] != false {
		t.Fatalf("expected unavailable before snapshot, got %d %v", code, body)
	}

	var peerKey meshproto.NodeKey
	for i := range peerKey {
		peerKey[i] = byte(i + 1)
	}
	pinSum := sha256.Sum256([]byte("windows-rdp-cert"))
	pinHex := hex.EncodeToString(pinSum[:])

	snap := meshAuthoritySnapshot{
		SessionID:    "ext-session-1",
		Context:      "platform/org-1",
		State:        stateConnected,
		Registered:   true,
		MembershipOK: true,
		Overlay:      "100.64.0.11",
		Peers: []meshAuthorityPeer{
			{
				NodeKey:   peerKey.String(),
				Name:      "office-win",
				OS:        "windows",
				Overlay:   "100.64.0.22",
				SameOwner: true,
				RDPPin:    pinHex,
			},
		},
	}
	rawSnap, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if code, body := call(t, appCore, http.MethodPut, "/v1/mesh/authority", string(rawSnap)); code != 200 {
		t.Fatalf("PUT /v1/mesh/authority = %d %v", code, body)
	}

	// Main app lists Windows peer from extension snapshot without running engine locally.
	code, body = call(t, appCore, http.MethodGet, "/v1/remote/rdp/targets", "")
	items, _ := body["items"].([]any)
	if code != 200 || body["available"] != true || len(items) != 1 {
		t.Fatalf("targets with snapshot = %d %v", code, body)
	}

	// Prepare + Verify ticket succeeds.
	prepReq, _ := json.Marshal(map[string]any{"device_key": peerKey.String()})
	code, body = call(t, appCore, http.MethodPost, "/v1/remote/rdp/prepare", string(prepReq))
	if code != 200 {
		t.Fatalf("prepare = %d %v", code, body)
	}
	token, _ := body["token"].(string)
	if body["host"] != "100.64.0.22" || body["local"] != "100.64.0.11" || body["certificate_sha256"] != pinHex || token == "" {
		t.Fatalf("unexpected prepare response: %v", body)
	}

	verifyReq, _ := json.Marshal(map[string]any{"token": token, "certificate_sha256": pinHex})
	if code, body := call(t, appCore, http.MethodPost, "/v1/remote/rdp/verify", string(verifyReq)); code != 200 {
		t.Fatalf("verify = %d %v", code, body)
	}

	// Extension reconnect rotates session_id -> old ticket must be rejected.
	snap.SessionID = "ext-session-2"
	rawSnap, _ = json.Marshal(snap)
	if code, _ := call(t, appCore, http.MethodPut, "/v1/mesh/authority", string(rawSnap)); code != 200 {
		t.Fatalf("PUT rotated snapshot = %d", code)
	}
	if code, body := call(t, appCore, http.MethodPost, "/v1/remote/rdp/verify", string(verifyReq)); code != 403 {
		t.Fatalf("expected 403 after session rotation, got %d %v", code, body)
	}

	// Stopped snapshot clears authority.
	stoppedSnap, _ := json.Marshal(meshAuthoritySnapshot{State: stateStopped})
	_, _ = call(t, appCore, http.MethodPut, "/v1/mesh/authority", string(stoppedSnap))
	if got := appCore.extAuth.get(time.Now()); got != nil {
		t.Fatalf("expected nil authority after stop, got %+v", got)
	}
}

func TestExtensionCoreRejectsPutMeshAuthority(t *testing.T) {
	extCore := newTestCoreAt(t, "http://127.0.0.1:1", &fakePlatform{})
	extCore.cfg.ExtensionOnly = true
	code, _ := call(t, extCore, http.MethodPut, "/v1/mesh/authority", `{"session_id":"x","state":"connected"}`)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 on extension PUT /v1/mesh/authority, got %d", code)
	}
}
