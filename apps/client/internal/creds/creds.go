// Package creds reads + writes the calabi CLI's local credentials file.
//
//	$XDG_CONFIG_HOME/calabi/config.json   on Linux/macOS
//	%LOCALAPPDATA%\calabi\config.json     on Windows
//
// Schema is intentionally JSON (not protobuf) so a user can hand-edit
// when needed without pulling protoc.
package creds

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// MeshServiceDecl is one locally declared mesh service. A DECLARATION only:
// the coordinator records it as pending and an admin authorizes it in the web
// console before any ACL "svc:" rule matches.
type MeshServiceDecl struct {
	Name  string `json:"name"`
	Proto string `json:"proto"` // tcp | udp
	Port  int    `json:"port"`
	// Target is what THIS machine dials to reach the application, e.g.
	// "127.0.0.1:5432" or a box on its LAN. Empty means 127.0.0.1:<port>.
	// Opening Port in the packet filter does nothing if the app is bound to
	// loopback only, which is why the two are separate.
	Target string `json:"target,omitempty"`
	Note   string `json:"note,omitempty"`
}

// Config is the on-disk credential store.
type Config struct {
	// Changes only at explicit auth/organization boundaries, not token refresh.
	FileReceiveEpoch int64 `json:"file_receive_epoch,omitempty"`
	// Server is the default calabi-edge control endpoint.
	Server string `json:"server,omitempty"`
	// AccessToken is the most recent login session token. Format
	// matches identity-svc's ValidateToken accepted shapes after the
	// cutover: JWT (issued by Login) or "tk_..." (API key).
	// Old creds files written by an early CLI may still carry "usr_..." here;
	// the server now rejects those with an "invalid token" response,
	// which makes the CLI re-prompt for credentials.
	AccessToken string `json:"access_token,omitempty"`
	// RefreshToken is the long-lived refresh credential.
	RefreshToken string `json:"refresh_token,omitempty"`
	// User identifies the currently-logged-in user (display only).
	User struct {
		ID    int64  `json:"id"`
		Email string `json:"email"`
	} `json:"user,omitempty"`
	// APIKey is the per-machine API key (preferred over AccessToken
	// for non-interactive tools / scripts).
	APIKey string `json:"api_key,omitempty"`
	// Fingerprint is a stable 32-hex per-install device id.
	// Generated lazily by Fingerprint() on first call and persisted, so
	// `calabi clients list` shows one row per machine rather than per
	// session.
	Fingerprint string `json:"fingerprint,omitempty"`
	// DeviceID is the int64 clients.id returned by identity-svc on the
	// most recent RegisterClient. Sent in the AUTH frame so the edge can
	// track live presence per device. Refreshed on every EnsureClientRegistered.
	DeviceID int64 `json:"device_id,omitempty"`
	// DeviceAccessPublicKey is the public key registered for DeviceID.
	DeviceAccessPublicKey string `json:"device_access_public_key,omitempty"`
	// ActiveOrgID mirrors the org_id claim of the saved AccessToken.
	// surfaced separately so `calabi org current` can display the
	// active Org without parsing the JWT, and so a stale token (refresh
	// expired) still shows the user where they were. Updated on login
	// and on `calabi org switch`. 0 = unknown / never switched.
	ActiveOrgID int64 `json:"active_org_id,omitempty"`
	// EdgeRegion is the daemon's preferred edge region. When set,
	// the daemon calls identity-svc.ListEdges(region) at boot and dials
	// the first healthy edge in that region instead of the CALABI_SERVER
	// default. Empty = no preference; daemon uses CALABI_SERVER /
	// defaultServer as before.
	//
	// Sticky once set — `calabi org switch` does NOT touch this. Use
	// `calabi --edge-region <region>` (or set CALABI_EDGE_REGION in env)
	// to override per-run.
	EdgeRegion string `json:"edge_region,omitempty"`
	// LastEdgeNodeID is the edge_node_id the daemon successfully dialed
	// on its previous run. Persisted so the next boot can reuse the same
	// edge instead of getting load-balanced to a different one — a
	// no-op-looking change that's actually load-bearing because tunnel
	// domains are bound to a specific edge per-edge wildcard
	// DNS. Without stickiness, two daemon boots
	// against a multi-edge region can land on different edges and the
	// user's previously-created tunnel URLs silently 404.
	//
	// 0 = unknown / first run. edgepicker treats this as a hint: the
	// edge must still be in /v1/edges healthy set or we fall back to the
	// normal active_clients-based selection and surface a switch alert
	// on the SPA so the user knows their old tunnels are temporarily
	// unreachable.
	LastEdgeNodeID int64 `json:"last_edge_node_id,omitempty"`

	// LastEdgeRegion is the region of the edge the daemon dialed on its
	// previous run. Used to classify a reconnect-time edge switch:
	// an INTRA-region switch is transparent (regional DNS keeps the tunnel
	// URL stable + the edge mesh forwards / re-homes the tunnel), so the
	// SPA suppresses the switch banner; only a CROSS-region switch (where
	// the URL's base_domain actually changes) raises it. Empty = unknown /
	// boot.
	LastEdgeRegion string `json:"last_edge_region,omitempty"`

	// PreferPlatformEdge, when true, makes the daemon dial a PLATFORM edge
	// even when the org has its own BYOI edge available. Default false: a
	// BYOI org's daemon defaults to its OWN edge (soft affinity) — and its
	// custom-domain tunnels naturally land there. The customer paid for the
	// plan, so they may always opt back onto the platform data plane.
	//
	// Toggled via `calabi --edge-affinity own|platform`; changing the value
	// clears LastEdgeNodeID/LastEdgeRegion so the next pick re-evaluates from
	// scratch (otherwise the stale region anchor would pin the old edge).
	PreferPlatformEdge bool `json:"prefer_platform_edge,omitempty"`
	// EdgeAffinitySelected marks a choice saved by the UI or an explicit CLI
	// flag. Old install-time environment defaults must not overwrite it at boot.
	EdgeAffinitySelected bool `json:"edge_affinity_selected,omitempty"`

	// Mode is the client's explicit operating mode, mirroring the edge's
	// top-level `mode`:
	//   "platform" (default; empty) — managed platform: login / daemon sync /
	//       edge discovery go through bff-console; tunnels land on platform edges.
	//   "standalone" — self-hosted: tunnel commands target your own edge
	//       (CALABI_SERVER + CALABI_TOKEN) and you don't expect bff-console. In
	//       this mode `calabi http --ip-deny …` etc. are taken at face value
	//       (no managed-platform warning), since the target edge is your own
	//       `mode: standalone` node.
	// Set via `calabi mode standalone|platform`; overridable per-shell with
	// CALABI_MODE.
	Mode string `json:"mode,omitempty"`

	// Mesh subnet-router / exit-node role for this node, set from the
	// :7400 console or the daemon flags (--advertise-routes etc.). Persisted so a
	// UI toggle survives a daemon restart. The platform mesh controller reads these
	// on (re)enroll; changing them from the console restarts the mesh session.
	// Forwarding is Linux-only — on Windows/macOS
	// these advertise but don't forward yet.
	MeshAdvertiseRoutes []string `json:"mesh_advertise_routes,omitempty"` // subnet-router CIDRs
	// MeshAliasRoutes is IGNORED — aliasing is applied to every advertised route
	// where the host supports it, not to a chosen subset. Kept so an existing
	// creds file still loads.
	MeshAliasRoutes       []string `json:"mesh_alias_routes,omitempty"`
	MeshAliasHosts        []string `json:"mesh_alias_hosts,omitempty"`
	MeshAdvertiseExitNode bool     `json:"mesh_advertise_exit_node,omitempty"` // advertise AS an exit node
	MeshExitNode          string   `json:"mesh_exit_node,omitempty"`           // route THIS node's default via this peer
	// MeshServices are services DECLARED from the local console (:7400). They
	// join whatever --mesh-service / the config file declares and are sent at
	// registration, where they land PENDING until an admin confirms them. Kept
	// here (not just in the flag) so a declaration made in the UI survives a
	// restart, exactly like the subnet-router role above.
	MeshServices []MeshServiceDecl `json:"mesh_services,omitempty"`
	// MeshNodeName is this machine's mesh label, minted once and kept. It is the
	// MagicDNS name peers resolve (<name>.mesh), so re-rolling it on every daemon
	// start — which is what happened before it was persisted — silently broke
	// every peer that had been using it, and gave the console a device whose name
	// changed on every restart.
	//
	// Deliberately NOT the hostname: on a BYOD fleet that publishes the owner's
	// machine name to the whole org. An operator who wants a meaningful name sets
	// --name (or renames it in the console, which pins it server-side).
	MeshNodeName string `json:"mesh_node_name,omitempty"`
	// MeshAcceptRoutes decides whether this node INSTALLS the subnet routes its
	// peers advertise. A POINTER on purpose: nil means "never decided", which is
	// what lets an upgrade tell an existing node (keep working) apart from a fresh
	// one (start safe). resolveAcceptRoutes seeds it once and it is never nil
	// again.
	MeshAcceptRoutes *bool `json:"mesh_accept_routes,omitempty"`
	// MeshBlockIncoming refuses every inbound CONNECTION to this machine on the
	// mesh, whatever the org's access rules allow. Replies to conversations this
	// machine started still come back, so outbound use is unaffected — the same
	// meaning as Tailscale's "Block incoming connections".
	//
	// Absent = off, and that is the right default: the machine joined a mesh in
	// order to be reachable. A POINTER only so a save from a console that
	// predates the field leaves it alone rather than clearing it (the same reason
	// MeshAcceptRoutes is one); there is no "never decided" state to seed here.
	MeshBlockIncoming *bool `json:"mesh_block_incoming,omitempty"`
	// MeshMagicDNS opts this node into MagicDNS, which rewrites the system
	// resolver config so mesh names resolve. Default OFF (absent = off): it is
	// Linux-only, it was withdrawn from all customer-facing documentation on
	// 2026-09-07, and its failure mode is the host losing DNS entirely rather
	// than merely losing name resolution for the mesh. Set it deliberately.
	MeshMagicDNS bool `json:"mesh_magic_dns,omitempty"`
	// MeshRouteExcludes are prefixes to refuse even while accepting routes — the
	// surgical case, where one advertised prefix collides with this machine's own
	// traffic and the rest are wanted.
	MeshRouteExcludes []string `json:"mesh_route_excludes,omitempty"`
}

// Path returns the resolved credentials file path. Honors $CALABI_CONFIG
// for tests + power users.
func Path() (string, error) {
	if p := os.Getenv("CALABI_CONFIG"); p != "" {
		return p, nil
	}
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

// dataDirOverride, when non-empty, replaces the default per-user data dir for
// every calabi data file (creds, local-token, the daemon pidfile). It is set
// once at startup — see SetDataDir, called when the daemon runs as an OS service
// so its files sit next to the executable instead of in the SYSTEM account's
// hard-to-find %LOCALAPPDATA% (…\config\systemprofile\AppData\Local\calabi).
var dataDirOverride string

// SetDataDir overrides the data directory for the rest of this process. Pass ""
// to clear (tests). Must be called before any DataDir/Path consumer.
func SetDataDir(dir string) { dataDirOverride = dir }

// secureServiceDir protects dir at the OS level when it is the SERVICE data
// directory — which is exactly when a data dir has been set explicitly, since
// that is what the daemon does when it runs as an OS service (see SetDataDir).
//
// The per-user default is deliberately left alone: locking it to
// SYSTEM+Administrators would lock the interactive user out of their own
// credentials. See secure_windows.go for what this does and why;
// it is a no-op off Windows, where the 0o600/0o700 modes already hold.
//
// Callers on the write path treat failure as best-effort — a machine that
// refuses the ACL must not become a machine that cannot log in. SecureDataDir
// is the variant for the install/start path, which has somewhere to report it.
func secureServiceDir(dir string) error {
	if dataDirOverride == "" {
		return nil
	}
	return secureDataDir(dir)
}

// SecureDataDir re-applies the service data directory's protection and reports
// failure. Call it from the service install/start path, where the result can be
// logged; existing installs are otherwise only re-secured on the next write.
func SecureDataDir() error {
	dir, err := DataDir()
	if err != nil {
		return err
	}
	return secureServiceDir(dir)
}

// DataDir returns the directory holding calabi's per-machine data files
// (config.json, local-token, calabi.pid). Defaults to <config-dir>/calabi
// (e.g. %LOCALAPPDATA%\calabi); an override set via SetDataDir wins.
func DataDir() (string, error) {
	if dataDirOverride != "" {
		return dataDirOverride, nil
	}
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "calabi"), nil
}

// Load reads the on-disk config; missing file returns an empty Config
// without error (the user is "logged out").
func Load() (*Config, error) {
	p, err := Path()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return &Config{}, nil
		}
		return nil, fmt.Errorf("read creds: %w", err)
	}
	c := &Config{}
	if err := json.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("parse creds (%s): %w", p, err)
	}
	return c, nil
}

// Save writes the config atomically. Creates the parent dir if missing
// and forces 0600 perms on Unix.
// ClearAuth wipes the auth-bearing fields (access_token, refresh_token,
// api_key, device_id, active_org_id) while keeping identity hints the
// SPA can pre-fill (user.email, fingerprint, server).
//
// Use this when the server has signalled a non-recoverable auth state
// for the current install — e.g. the user deleted this device from the
// web console (calabi.err.auth.device_deleted, code 4002). The
// reconnect loop continues to tick but, with no bearer present, every
// dial fails fast and the SPA's /v1/me returns 401 → AuthGate bounces
// the user to /login. They re-authenticate, fresh tokens land in
// creds, and the next tick brings the session back up cleanly with a
// brand-new device row.
//
// We deliberately keep User.Email + Fingerprint:
//   - Email pre-fills the login form so the user sees their context.
//   - Fingerprint is per-install, not auth-bearing; preserving it
//     keeps the "one row per machine" semantics across the re-login.
//   - identity-svc's RegisterClient self-heals any historical
//     soft-deleted row holding this fingerprint, so
//     the next register cycle gets a fresh client_id regardless.
//
// Save error is returned so the caller can decide whether to retry or
// just log + carry on (caller usually wants the latter — even an
// unwritten clear leaves the in-memory token gone for this process,
// which downgrades to a slow-clean on next restart).
func (c *Config) ClearAuth() {
	if c == nil {
		return
	}
	c.AccessToken = ""
	c.RefreshToken = ""
	c.APIKey = ""
	c.DeviceID = 0
	c.DeviceAccessPublicKey = ""
	c.ActiveOrgID = 0
}

func Save(c *Config) error {
	p, err := Path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return fmt.Errorf("mkdir creds: %w", err)
	}
	// Best-effort: Windows ignores the mode above, so the service's directory
	// needs an explicit DACL or every local user can read the tokens below.
	_ = secureServiceDir(filepath.Dir(p))
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	// Atomic write: tmp -> rename.
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// EnsureFingerprint returns the device's stable fingerprint, generating
// and persisting one if absent. Safe to call from concurrent CLI
// invocations on the same machine (the file write is atomic; the rare
// race might result in two different rows on the server but `calabi
// clients list` will show both rather than corrupt either).
//
// Format: "fp_" + 16 bytes of randomness, hex-encoded — 35 chars total.
// We intentionally don't derive from hostname / mac so privacy-conscious
// users can clear it just by deleting the creds file.
func (c *Config) EnsureFingerprint() (string, error) {
	if c.Fingerprint != "" {
		return c.Fingerprint, nil
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("mint fingerprint: %w", err)
	}
	c.Fingerprint = "fp_" + hex.EncodeToString(b[:])
	if err := Save(c); err != nil {
		return "", fmt.Errorf("save fingerprint: %w", err)
	}
	return c.Fingerprint, nil
}

func configDir() (string, error) {
	if runtime.GOOS == "windows" {
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return d, nil
		}
	}
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return d, nil
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".config"), nil
}

// SystemDataDir returns the machine-wide data directory for a privileged system
// service (root LaunchDaemon on macOS / LocalSystem on Windows / systemd system
// unit on Linux) — as opposed to the per-user DataDir. Used so a system service's
// config + login state is machine-scoped and root/SYSTEM-owned instead of tucked
// under a per-user profile.
func SystemDataDir() string {
	switch runtime.GOOS {
	case "windows":
		if d := os.Getenv("ProgramData"); d != "" {
			return filepath.Join(d, "Calabi")
		}
		return `C:\ProgramData\Calabi`
	case "darwin":
		return "/Library/Application Support/Calabi"
	default: // linux and other unixes
		return "/var/lib/calabi"
	}
}
