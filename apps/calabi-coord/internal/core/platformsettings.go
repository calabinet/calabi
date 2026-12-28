package core

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"sync"
)

// MemPlatformSettingStore is an in-memory PlatformSettingStore for
// coordinators running without a database.
type MemPlatformSettingStore struct {
	mu sync.RWMutex
	m  map[string]string
}

func NewMemPlatformSettingStore() *MemPlatformSettingStore {
	return &MemPlatformSettingStore{m: map[string]string{}}
}

func (s *MemPlatformSettingStore) GetSetting(_ context.Context, key string) (string, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.m[key]
	return v, ok, nil
}

func (s *MemPlatformSettingStore) SetSetting(_ context.Context, key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[key] = value
	return nil
}

// SettingSelfHostEndpointSettings stores JSON-encoded EndpointSettings for a
// self-hosted coordinator.
const SettingSelfHostEndpointSettings = "selfhost_endpoint_settings"

// EndpointSettings controls whether devices on a self-hosted coordinator may
// acquire Edge grants and serve reverse tunnel endpoints.
type EndpointSettings struct {
	Enabled           bool    `json:"enabled"`
	DisabledNodeIDs   []int64 `json:"disabled_node_ids"`
	MaxTunnelsPerNode int     `json:"max_tunnels_per_node"`
}

func defaultEndpointSettings() EndpointSettings {
	return EndpointSettings{
		Enabled:         true,
		DisabledNodeIDs: []int64{},
	}
}

func normalizeEndpointSettings(in EndpointSettings) EndpointSettings {
	seen := make(map[int64]bool, len(in.DisabledNodeIDs))
	ids := make([]int64, 0, len(in.DisabledNodeIDs))
	for _, id := range in.DisabledNodeIDs {
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	maxN := in.MaxTunnelsPerNode
	if maxN < 0 {
		maxN = 0
	}
	if maxN > maxTunnelsPerReport {
		maxN = maxTunnelsPerReport
	}
	return EndpointSettings{
		Enabled:           in.Enabled,
		DisabledNodeIDs:   ids,
		MaxTunnelsPerNode: maxN,
	}
}

// EndpointSettings returns the current self-hosted endpoint settings. Defaults
// to enabled with no per-device blocks and no custom per-node cap.
func (c *Coordinator) EndpointSettings(ctx context.Context) (EndpointSettings, error) {
	def := defaultEndpointSettings()
	if c.PlatformSettings == nil {
		return def, nil
	}
	raw, ok, err := c.PlatformSettings.GetSetting(ctx, SettingSelfHostEndpointSettings)
	if err != nil {
		return def, fmt.Errorf("core: read endpoint settings: %w", err)
	}
	if !ok {
		return def, nil
	}
	var out EndpointSettings
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return def, fmt.Errorf("invalid endpoint settings: %w", err)
	}
	return normalizeEndpointSettings(out), nil
}

// SaveEndpointSettings persists updated self-hosted endpoint settings.
func (c *Coordinator) SaveEndpointSettings(ctx context.Context, in EndpointSettings) (EndpointSettings, error) {
	if c.PlatformSettings == nil {
		return EndpointSettings{}, fmt.Errorf("core: this deployment keeps no settings store")
	}
	norm := normalizeEndpointSettings(in)
	raw, err := json.Marshal(norm)
	if err != nil {
		return EndpointSettings{}, fmt.Errorf("core: marshal endpoint settings: %w", err)
	}
	if err := c.PlatformSettings.SetSetting(ctx, SettingSelfHostEndpointSettings, string(raw)); err != nil {
		return EndpointSettings{}, fmt.Errorf("core: store endpoint settings: %w", err)
	}
	c.EndpointChanges.Notify()
	return norm, nil
}

// SetNodeEndpointsEnabled enables or disables endpoint publishing for one node
// within meshnet t.
func (c *Coordinator) SetNodeEndpointsEnabled(ctx context.Context, t MeshnetID, nodeID int64, enabled bool) (EndpointSettings, error) {
	n, err := c.Nodes.Get(ctx, nodeID)
	if err != nil {
		return EndpointSettings{}, err
	}
	if n.Meshnet != t {
		return EndpointSettings{}, ErrNodeNotFound
	}
	cur, err := c.EndpointSettings(ctx)
	if err != nil {
		return EndpointSettings{}, err
	}
	if enabled {
		cur.DisabledNodeIDs = slices.DeleteFunc(cur.DisabledNodeIDs, func(id int64) bool { return id == nodeID })
	} else if !slices.Contains(cur.DisabledNodeIDs, nodeID) {
		cur.DisabledNodeIDs = append(cur.DisabledNodeIDs, nodeID)
	}
	return c.SaveEndpointSettings(ctx, cur)
}

// EndpointsAllowedFor reports whether nodeID is currently permitted to acquire
// an Edge grant for serving endpoints.
func (c *Coordinator) EndpointsAllowedFor(ctx context.Context, nodeID int64) (bool, string) {
	refused, err := c.EndpointRefusal(ctx, nodeID)
	if err != nil {
		return false, "endpoint settings unavailable"
	}
	return refused == "", refused
}

// EndpointRefusal is why nodeID may not serve endpoints, "" when it may. An
// error means the settings could not be read — nobody decided anything.
func (c *Coordinator) EndpointRefusal(ctx context.Context, nodeID int64) (string, error) {
	set, err := c.EndpointSettings(ctx)
	switch {
	case err != nil:
		return "", err
	case !set.Enabled:
		return "endpoints are disabled by administrator", nil
	case slices.Contains(set.DisabledNodeIDs, nodeID):
		return "endpoints are disabled for this device", nil
	}
	return "", nil
}

// Platform-wide operational values an operator sets from the admin console, as
// opposed to MeshnetSettings, which belong to the org that owns the meshnet.
//
// The store is key/value; every key gets a typed accessor here so the string
// never leaks past this file, and so the BOUNDS live in one place. A console
// input that only checks the range in the browser is a courtesy; this is the
// rule.

// PlatformSettingStore persists operator-set values. Nil = this deployment has
// no store (no DB), and every accessor then returns its default.
type PlatformSettingStore interface {
	GetSetting(ctx context.Context, key string) (string, bool, error)
	SetSetting(ctx context.Context, key, value string) error
}

// SettingConnRecordRetentionDays is how long the data-plane audit trail is kept.
const SettingConnRecordRetentionDays = "conn_record_retention_days"

// Retention bounds. The floor is 1 because "0 days" is not a retention setting,
// it is turning the feature off — and there is a separate switch for that, so
// letting 0 mean off here would give two ways to say one thing that a reader
// then has to reconcile.
//
// The ceiling is a product decision, not a technical one: an access trail is a
// record of who works with whom, and the longer it is kept the more it becomes
// a liability of its own. 180 days covers the audit questions anybody actually
// asks and stops "forever" from being reachable by typing a big number.
const (
	MinConnRecordRetentionDays = 1
	MaxConnRecordRetentionDays = 180
	// DefaultConnRecordRetentionDays is what a deployment keeps until somebody
	// decides otherwise. Long enough for the audit questions people actually
	// ask, short enough that "we never got round to it" is not "forever".
	DefaultConnRecordRetentionDays = 90
)

// ClampConnRecordRetentionDays brings a requested value inside the bounds and
// reports whether it had to. Callers use the bool to tell the operator what was
// actually stored — silently storing something other than what was typed is how
// a setting comes to mean the opposite of what the page shows.
func ClampConnRecordRetentionDays(n int) (int, bool) {
	switch {
	case n < MinConnRecordRetentionDays:
		return MinConnRecordRetentionDays, true
	case n > MaxConnRecordRetentionDays:
		return MaxConnRecordRetentionDays, true
	default:
		return n, false
	}
}

// ConnRecordRetentionDays returns the operator-set retention, or def when
// nothing is stored.
//
// A stored value that does not parse falls back to def rather than to "keep
// forever": the failure mode of a retention setting has to be keeping LESS than
// intended, never more.
func (c *Coordinator) ConnRecordRetentionDays(ctx context.Context) int {
	def := c.ConnRecordRetentionDefaultDays
	if def == 0 {
		def = DefaultConnRecordRetentionDays
	}
	def, _ = ClampConnRecordRetentionDays(def)
	if c.PlatformSettings == nil {
		return def
	}
	raw, ok, err := c.PlatformSettings.GetSetting(ctx, SettingConnRecordRetentionDays)
	if err != nil || !ok || raw == "" {
		return def
	}
	n, perr := strconv.Atoi(raw)
	if perr != nil {
		return def
	}
	out, _ := ClampConnRecordRetentionDays(n)
	return out
}

// SetConnRecordRetentionDays stores the retention, clamped. Returns what was
// actually stored.
func (c *Coordinator) SetConnRecordRetentionDays(ctx context.Context, n int) (int, error) {
	if c.PlatformSettings == nil {
		return 0, fmt.Errorf("core: this deployment keeps no platform settings")
	}
	out, _ := ClampConnRecordRetentionDays(n)
	if err := c.PlatformSettings.SetSetting(ctx, SettingConnRecordRetentionDays, strconv.Itoa(out)); err != nil {
		return 0, fmt.Errorf("core: store retention: %w", err)
	}
	return out, nil
}
