package mobile

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"runtime"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/creds"
	"github.com/calabinet/calabi/apps/client/internal/mesh"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// Registration is best effort. A catalog outage must not prevent sign-in or
// mesh use. Retry on startup, sign-in, org switch and the next mesh enrollment.
func (c *Core) reportCatalog(ctx context.Context) {
	if err := c.registerCatalog(ctx); err != nil {
		c.logger.Warn("client catalog registration failed", "err", err)
	}
}

func (c *Core) registerCatalog(ctx context.Context) error {
	if c.selfHosted() != nil {
		return nil
	}
	cfg, err := creds.Load()
	if err != nil {
		return err
	}
	if cfg == nil || cfg.User.ID == 0 || cfg.AccessToken == "" {
		return nil
	}
	fp, err := cfg.EnsureFingerprint()
	if err != nil {
		return err
	}
	st := c.loadSettings()
	payload := map[string]string{
		"fingerprint": fp, "display_name": st.DeviceName,
		"os_info":     runtime.GOOS + "/" + runtime.GOARCH,
		"client_type": "mobile", "app_version": c.cfg.AppVersion,
		"core_version": CoreVersion, "client_version": CoreVersion,
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// Automatically prove possession of the device's stable mesh key so new or
	// previously unbound mobile devices bind without manual admin copy-paste.
	if cfg.DeviceAccessPublicKey == "" {
		c.attachCatalogKeyProof(ctx, cfg.AccessToken, payload)
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	status, response, err := c.bff(ctx, http.MethodPost, "/v1/clients/register", body, cfg.AccessToken)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("catalog HTTP %d", status)
	}
	var out struct {
		DeviceID        int64  `json:"device_id"`
		AccessPublicKey string `json:"access_public_key"`
	}
	if err := json.Unmarshal(response, &out); err != nil {
		return err
	}
	if out.DeviceID <= 0 {
		return fmt.Errorf("catalog returned no device_id")
	}
	// Do not replace refreshed credentials, a new login or a different org.
	fresh, err := creds.Load()
	if err != nil {
		return err
	}
	if fresh != nil && fresh.User.ID == cfg.User.ID && fresh.ActiveOrgID == cfg.ActiveOrgID &&
		fresh.Fingerprint == fp && fresh.AccessToken != "" {
		key := out.AccessPublicKey
		if key == "" && out.DeviceID == fresh.DeviceID {
			key = fresh.DeviceAccessPublicKey
		}
		if fresh.DeviceID != out.DeviceID || fresh.DeviceAccessPublicKey != key {
			fresh.DeviceID = out.DeviceID
			fresh.DeviceAccessPublicKey = key
			return creds.Save(fresh)
		}
	}
	return nil
}

func (c *Core) attachCatalogKeyProof(ctx context.Context, token string, payload map[string]string) {
	if c.cfg.StateDir == "" {
		return
	}
	priv, err := mesh.LoadOrCreateKey(filepath.Join(c.cfg.StateDir, "mesh.key"))
	if err != nil {
		return
	}
	pub := priv.Public()
	if pub.IsZero() {
		return
	}
	status, raw, err := c.bff(ctx, http.MethodPost, "/v1/clients/register/challenge", nil, token)
	if err != nil || status != http.StatusOK {
		return
	}
	var chResp struct {
		ChallengeID string `json:"challenge_id"`
		Challenge   string `json:"challenge"`
	}
	if err := json.Unmarshal(raw, &chResp); err != nil || chResp.ChallengeID == "" || chResp.Challenge == "" {
		return
	}
	chBytes, err := base64.StdEncoding.DecodeString(chResp.Challenge)
	if err != nil {
		return
	}
	ch, err := meshproto.ParseClientAccessChallenge(chBytes)
	if err != nil {
		return
	}
	proof := meshproto.SealClientAccessProof(ch, pub, [meshproto.KeyLen]byte(priv))
	payload["challenge_id"] = chResp.ChallengeID
	payload["access_public_key"] = pub.String()
	payload["access_key_proof"] = base64.StdEncoding.EncodeToString(proof)
}

func (c *Core) catalogFingerprint() string {
	if c.selfHosted() != nil {
		return ""
	}
	cfg, _ := creds.Load()
	if cfg == nil {
		return ""
	}
	return cfg.Fingerprint
}
