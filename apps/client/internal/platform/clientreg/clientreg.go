// Package clientreg keeps the "ensure this device is registered with
// identity-svc" logic in one place so both the daemon's reconnect loop
// (after a CLI `calabi login`) and the SPA's /v1/auth/login handler
// (in statusapi) can call it without duplicating the proto + dial
// dance.
//
// Why it exists: the wizard's "客户端 (设备)" dropdown relies on
// /v1/clients to pre-fill the active device. /v1/clients reads from
// identity-svc.ListClients(user_id), which is empty until a
// RegisterClient RPC has been made for the (user, fingerprint) pair.
// Without auto-registration the dropdown shows "device #N" or
// (worse) nothing, and freshly created tunnels can't be auto-claimed
// because client_id stays 0. We solve that by always calling
// RegisterClient after a successful login, using the OS hostname as
// the default device label.
//
// Registration is idempotent on (user_id, fingerprint) — calling
// repeatedly just refreshes display_name / os_info / last_seen.
//
// rewritten to go through bff-console REST instead of dialing
// identity-svc gRPC directly. Production now only exposes bff-console
// publicly; the daemon is no longer expected to reach identity-svc.
package clientreg

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/creds"
	"github.com/calabinet/calabi/apps/client/internal/mesh"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// registerRequest mirrors the JSON shape bff-console expects on
// POST /v1/clients/register. The user_id is NOT in the body — the
// bff-console handler reads it from the JWT principal.
type registerRequest struct {
	Fingerprint     string `json:"fingerprint"`
	DisplayName     string `json:"display_name,omitempty"`
	OsInfo          string `json:"os_info,omitempty"`
	ClientVersion   string `json:"client_version,omitempty"`
	ClientType      string `json:"client_type,omitempty"`
	AppVersion      string `json:"app_version,omitempty"`
	CoreVersion     string `json:"core_version,omitempty"`
	ChallengeID     string `json:"challenge_id,omitempty"`
	AccessPublicKey string `json:"access_public_key,omitempty"`
	AccessKeyProof  string `json:"access_key_proof,omitempty"`
}

// DesktopVersion is set by the desktop-bundled entry point. The standalone
// client and its core are released as a single binary with one version.
var DesktopVersion string

// DeviceKeyPath returns the path to this device's stable WireGuard private key.
// Overridable in tests; defaults to the same location as cmd/calabi's mesh key.
var DeviceKeyPath = defaultDeviceKeyPath

func defaultDeviceKeyPath() string {
	if os.Getenv("CALABI_SYSTEM_SERVICE") == "1" {
		return filepath.Join(creds.SystemDataDir(), "mesh.key")
	}
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		return "calabi-mesh.key"
	}
	return filepath.Join(dir, "calabi", "mesh.key")
}

// ProductMetadata identifies the installed package and its application version.
func ProductMetadata(coreVersion string) (kind, appVersion string) {
	// The OpenWrt init script reads this value from the installed calabi
	// package. The package revision can change independently of the core.
	if version := strings.TrimSpace(os.Getenv("CALABI_OPENWRT_VERSION")); version != "" {
		return "openwrt", version
	}
	if DesktopVersion != "" {
		return "desktop", DesktopVersion
	}
	return "cli", coreVersion
}

// registerResponse mirrors the JSON returned by bff-console.
type registerResponse struct {
	DeviceID        int64  `json:"device_id"`
	AccessPublicKey string `json:"access_public_key"`
}

type challengeResponse struct {
	ChallengeID string `json:"challenge_id"`
	Challenge   string `json:"challenge"`
}

func (r registerResponse) save(cfg *creds.Config) error {
	if r.DeviceID <= 0 {
		return nil
	}
	key := r.AccessPublicKey
	if key == "" && r.DeviceID == cfg.DeviceID {
		// A response from an older server must not downgrade a bound device.
		key = cfg.DeviceAccessPublicKey
	}
	if cfg.DeviceID == r.DeviceID && cfg.DeviceAccessPublicKey == key {
		return nil
	}
	cfg.DeviceID = r.DeviceID
	cfg.DeviceAccessPublicKey = key
	if err := creds.Save(cfg); err != nil {
		return fmt.Errorf("save device registration: %w", err)
	}
	return nil
}

// Ensure registers this device via bff-console.
//
//   - cfg            — loaded creds (must have UserID != 0 + a non-empty
//     AccessToken / APIKey; static-token callers without
//     either field should skip this call)
//   - bffConsoleURL  — HTTP base URL of bff-console (e.g.
//     "https://api.calabi.net" or "http://127.0.0.1:8002")
//   - version        — value sent as client_version for the catalog
//
// Errors are returned so the caller can log them but should not fail
// the surrounding operation (login still succeeds, tunnel still
// connects). Caller is expected to log + swallow.
func Ensure(cfg *creds.Config, bffConsoleURL, version string) error {
	if cfg == nil || cfg.User.ID == 0 {
		return fmt.Errorf("not logged in")
	}
	token := tokenFor(cfg)
	if token == "" {
		return fmt.Errorf("no access token in creds")
	}
	return ensureWithToken(cfg, bffConsoleURL, version, token, "register")
}

// EnsureAgent registers this machine as an ORG-OWNED agent device via
// bff-console, authenticating with a long-lived API key (the service's
// CALABI_API_KEY) rather than a user login. bff-console infers the org from the
// key's principal and creates an agent row (user_id=0). The returned device_id
// is persisted to creds so the data-plane AUTH frame carries it (presence works)
// and the local :7400 console scopes its tunnel list to THIS agent.
//
//   - cfg           — loaded creds (for fingerprint + device_id persistence)
//   - bffConsoleURL — HTTP base of bff-console
//   - version       — sent as client_version
//   - apiKey        — the bearer to authenticate with (resolved API key; the
//     service's key lives in env, not creds)
//
// Errors are returned for the caller to log + swallow (registration failure
// must not break the data-plane session).
func EnsureAgent(cfg *creds.Config, bffConsoleURL, version, apiKey string) error {
	if cfg == nil {
		return fmt.Errorf("nil config")
	}
	if apiKey == "" {
		return fmt.Errorf("no api key")
	}
	return ensureWithToken(cfg, bffConsoleURL, version, apiKey, "register agent")
}

func ensureWithToken(cfg *creds.Config, bffConsoleURL, version, token, opName string) error {
	if bffConsoleURL == "" {
		return fmt.Errorf("bff-console URL not configured")
	}
	fp, err := cfg.EnsureFingerprint()
	if err != nil {
		return fmt.Errorf("fingerprint: %w", err)
	}
	label := ""
	if h, _ := os.Hostname(); h != "" {
		label = h
	}
	kind, appVersion := ProductMetadata(version)
	payload := registerRequest{
		Fingerprint:   fp,
		DisplayName:   label,
		OsInfo:        runtime.GOOS + "/" + runtime.GOARCH,
		ClientVersion: version,
		ClientType:    kind,
		AppVersion:    appVersion,
		CoreVersion:   version,
	}

	base := strings.TrimRight(bffConsoleURL, "/")
	client := &http.Client{Timeout: 6 * time.Second}

	// Attempt automatic public-key binding when we don't have a locally known
	// bound key yet. If the server is older (404/405/501 on challenge), fall
	// back transparently to plain registration.
	triedProof := false
	if cfg.DeviceAccessPublicKey == "" {
		triedProof = attachKeyProof(client, base, token, &payload)
	}

	out, err := postRegister(client, base, token, payload, opName)
	if err != nil {
		return err
	}
	// If the server returned a newly-created unbound device (e.g. an admin
	// deleted the previous record and this client re-registered), immediately
	// run one challenge-response pass to auto-bind the new row.
	if out.AccessPublicKey == "" && out.DeviceID > 0 && out.DeviceID != cfg.DeviceID && !triedProof {
		if attachKeyProof(client, base, token, &payload) {
			if retryOut, rerr := postRegister(client, base, token, payload, opName); rerr == nil {
				out = retryOut
			}
		}
	}
	return out.save(cfg)
}

func attachKeyProof(client *http.Client, base, token string, payload *registerRequest) bool {
	if DeviceKeyPath == nil {
		return false
	}
	keyPath := DeviceKeyPath()
	if keyPath == "" {
		return false
	}
	priv, err := mesh.LoadOrCreateKey(keyPath)
	if err != nil {
		return false
	}
	pub := priv.Public()
	if pub.IsZero() {
		return false
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/clients/register/challenge", http.NoBody)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return false
	}
	var chResp challengeResponse
	if err := json.NewDecoder(resp.Body).Decode(&chResp); err != nil {
		return false
	}
	rawCh, err := base64.StdEncoding.DecodeString(chResp.Challenge)
	if err != nil {
		return false
	}
	ch, err := meshproto.ParseClientAccessChallenge(rawCh)
	if err != nil {
		return false
	}
	proof := meshproto.SealClientAccessProof(ch, pub, [meshproto.KeyLen]byte(priv))
	payload.ChallengeID = chResp.ChallengeID
	payload.AccessPublicKey = pub.String()
	payload.AccessKeyProof = base64.StdEncoding.EncodeToString(proof)
	return true
}

func postRegister(client *http.Client, base, token string, payload registerRequest, opName string) (registerResponse, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return registerResponse{}, fmt.Errorf("marshal request: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/clients/register", bytes.NewReader(body))
	if err != nil {
		return registerResponse{}, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return registerResponse{}, fmt.Errorf("POST /v1/clients/register: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return registerResponse{}, fmt.Errorf("%s: HTTP %d: %s", opName, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out registerResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return registerResponse{}, fmt.Errorf("decode response: %w", err)
	}
	return out, nil
}

// tokenFor returns the bearer token to send. Prefers OAuth access token
// (rotates regularly) and falls back to the long-lived API key when set.
func tokenFor(cfg *creds.Config) string {
	if cfg.AccessToken != "" {
		return cfg.AccessToken
	}
	return cfg.APIKey
}
