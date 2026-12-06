package clientreg

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/calabinet/calabi/apps/client/internal/creds"
	"github.com/calabinet/calabi/apps/client/internal/mesh"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

func TestEnsureAutoBindsDeviceKey(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CALABI_CONFIG", filepath.Join(dir, "creds.json"))
	keyPath := filepath.Join(dir, "mesh.key")
	origKeyPath := DeviceKeyPath
	DeviceKeyPath = func() string { return keyPath }
	t.Cleanup(func() { DeviceKeyPath = origKeyPath })

	ch, ephPriv, err := meshproto.NewClientAccessChallenge()
	if err != nil {
		t.Fatal(err)
	}
	var challengeCalls, registerCalls int
	var boundKey string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/clients/register/challenge":
			challengeCalls++
			_ = json.NewEncoder(w).Encode(challengeResponse{
				ChallengeID: "ch-1",
				Challenge:   base64.StdEncoding.EncodeToString(ch.Encode()),
			})
		case "/v1/clients/register":
			registerCalls++
			var req registerRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode register: %v", err)
			}
			if req.ChallengeID != "ch-1" || req.AccessPublicKey == "" || req.AccessKeyProof == "" {
				t.Fatalf("missing proof fields in register request: %+v", req)
			}
			pub, err := meshproto.ParseNodeKey(req.AccessPublicKey)
			if err != nil {
				t.Fatalf("parse pubkey: %v", err)
			}
			proof, err := base64.StdEncoding.DecodeString(req.AccessKeyProof)
			if err != nil {
				t.Fatalf("decode proof: %v", err)
			}
			if err := meshproto.OpenClientAccessProof(ch, ephPriv, pub, proof); err != nil {
				t.Fatalf("invalid proof: %v", err)
			}
			boundKey = pub.String()
			_ = json.NewEncoder(w).Encode(registerResponse{
				DeviceID:        101,
				AccessPublicKey: boundKey,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := &creds.Config{
		AccessToken: "tok-user",
	}
	cfg.User.ID = 7
	if err := Ensure(cfg, srv.URL, "2.11.0"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if challengeCalls != 1 || registerCalls != 1 {
		t.Fatalf("calls = (challenge=%d, register=%d), want (1, 1)", challengeCalls, registerCalls)
	}
	if cfg.DeviceID != 101 || cfg.DeviceAccessPublicKey != boundKey {
		t.Fatalf("saved cfg = (id=%d, key=%q), want (101, %q)", cfg.DeviceID, cfg.DeviceAccessPublicKey, boundKey)
	}
	priv, err := mesh.LoadKey(keyPath)
	if err != nil {
		t.Fatalf("expected mesh.key to be created: %v", err)
	}
	if priv.Public().String() != boundKey {
		t.Fatalf("persisted key %s != bound key %s", priv.Public().String(), boundKey)
	}
}

func TestEnsureFallsBackWhenServerLacksChallengeEndpoint(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CALABI_CONFIG", filepath.Join(dir, "creds.json"))
	origKeyPath := DeviceKeyPath
	DeviceKeyPath = func() string { return filepath.Join(dir, "mesh.key") }
	t.Cleanup(func() { DeviceKeyPath = origKeyPath })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/clients/register/challenge" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/v1/clients/register" {
			var req registerRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.ChallengeID != "" || req.AccessPublicKey != "" || req.AccessKeyProof != "" {
				t.Fatalf("expected empty proof fields on fallback, got %+v", req)
			}
			_ = json.NewEncoder(w).Encode(registerResponse{DeviceID: 55})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	cfg := &creds.Config{
		AccessToken: "tok-user",
	}
	cfg.User.ID = 7
	if err := Ensure(cfg, srv.URL, "2.11.0"); err != nil {
		t.Fatalf("Ensure fallback failed: %v", err)
	}
	if cfg.DeviceID != 55 {
		t.Fatalf("DeviceID = %d, want 55", cfg.DeviceID)
	}
}
