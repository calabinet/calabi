package coordclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// APIError is returned when the coordinator answers with a non-2xx HTTP status.
type APIError struct {
	StatusCode int
	Body       string
}

func (e *APIError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("coordinator admin API returned %d", e.StatusCode)
	}
	return fmt.Sprintf("coordinator admin API returned %d: %s", e.StatusCode, e.Body)
}

// RouteAlias is one real -> alias prefix mapping returned by the coordinator.
type RouteAlias struct {
	Real  string `json:"real"`
	Alias string `json:"alias"`
	Host  bool   `json:"host,omitempty"`
}

// Service is one declared service on a device.
type Service struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Proto         string `json:"proto"`
	Port          int    `json:"port"`
	Target        string `json:"target"`
	Note          string `json:"note"`
	HealthChecked bool   `json:"health_checked"`
	TargetOK      bool   `json:"target_ok"`
	MeshOK        bool   `json:"mesh_ok"`
	Approved      bool   `json:"approved"`
	Source        string `json:"source"`
}

// Node is the coordinator's node view fields used by Calabi Manager.
type Node struct {
	ID                       int64        `json:"id"`
	Meshnet                  int64        `json:"meshnet"`
	Name                     string       `json:"name"`
	HostName                 string       `json:"host_name"`
	NamePinned               bool         `json:"name_pinned,omitempty"`
	TagsPinned               bool         `json:"tags_pinned,omitempty"`
	OS                       string       `json:"os,omitempty"`
	ClientType               string       `json:"client_type,omitempty"`
	AppVersion               string       `json:"app_version,omitempty"`
	CoreVersion              string       `json:"core_version,omitempty"`
	EndpointRecentlyReported bool         `json:"endpoint_recently_reported,omitempty"`
	Overlay                  string       `json:"overlay"`
	DERPHome                 string       `json:"derp_home,omitempty"`
	Online                   bool         `json:"online"`
	Approved                 bool         `json:"approved"`
	Disabled                 bool         `json:"disabled"`
	MeshDisabled             bool         `json:"mesh_disabled,omitempty"`
	Tags                     []string     `json:"tags"`
	AdvertisedRoutes         []string     `json:"advertised_routes"`
	ApprovedRoutes           []string     `json:"approved_routes"`
	HostAliasRequests        []string     `json:"host_alias_requests,omitempty"`
	ApprovedAliasHosts       []string     `json:"approved_alias_hosts,omitempty"`
	RouteAliases             []RouteAlias `json:"route_aliases,omitempty"`
	AliasAddrs               int          `json:"alias_addrs,omitempty"`
	RoutesReviewed           bool         `json:"routes_reviewed"`
	Services                 []Service    `json:"services"`
	LastSeen                 string       `json:"last_seen"`
	CreatedAt                string       `json:"created_at,omitempty"`
}

// SeatUsage reports device seat and alias pool accounting for the meshnet.
type SeatUsage struct {
	Meshnet          int64 `json:"meshnet"`
	SeatsUsed        int   `json:"seats_used"`
	SeatsDisabled    int   `json:"seats_disabled"`
	NodesTotal       int   `json:"nodes_total"`
	SeatsLimit       int   `json:"seats_limit"`
	AliasUsedAddrs   int   `json:"alias_used_addrs"`
	AliasBudgetAddrs int   `json:"alias_budget_addrs"`
}

// CreateServiceRequest defines an admin-authored service on a device.
type CreateServiceRequest struct {
	NodeID int64  `json:"node_id"`
	Name   string `json:"name"`
	Proto  string `json:"proto"`
	Port   int    `json:"port"`
	Target string `json:"target"`
	Note   string `json:"note"`
}

// MeshnetSettings mirrors the coordinator's persisted meshnet switches.
type MeshnetSettings struct {
	RequireDeviceApproval bool `json:"require_device_approval"`
	ConnRecordsDisabled   bool `json:"conn_records_disabled"`
	AutoApproveRoutes     bool `json:"auto_approve_routes"`
	AliasAddrBudget       int  `json:"alias_addr_budget"`
}

// AuthKey is one self-hosted invite key returned by the coordinator.
type AuthKey struct {
	ID          int64    `json:"id"`
	Prefix      string   `json:"prefix"`
	Tags        []string `json:"tags"`
	MaxUses     int      `json:"max_uses"`
	Uses        int      `json:"uses"`
	ExpiresAtMS int64    `json:"expires_at_ms,omitempty"`
	RevokedAtMS int64    `json:"revoked_at_ms,omitempty"`
	CreatedAtMS int64    `json:"created_at_ms"`
	Note        string   `json:"note,omitempty"`
	Key         string   `json:"key,omitempty"`
}

// CreateAuthKeyRequest describes a new invite key to mint.
type CreateAuthKeyRequest struct {
	MaxUses          *int     `json:"max_uses,omitempty"`
	Reusable         bool     `json:"reusable,omitempty"`
	ExpiresInSeconds *int64   `json:"expires_in_seconds,omitempty"`
	NoExpiry         bool     `json:"no_expiry,omitempty"`
	Tags             []string `json:"tags,omitempty"`
	Note             string   `json:"note,omitempty"`
}

// ListenerTLS reports the coordinator's gRPC TLS mode and pin for invite links.
type ListenerTLS struct {
	Mode string `json:"mode"`
	Pin  string `json:"pin"`
}

// Client talks to a single coordinator's private mesh-admin HTTP surface,
// pinned to one meshnet ID and restricted to allowlisted operations.
type Client struct {
	baseURL   string
	token     string
	meshnetID int64
	hc        *http.Client
}

// New constructs a Client pinned to one meshnet.
func New(addr, token string, meshnetID int64) (*Client, error) {
	base := normalizeBaseURL(addr)
	if base == "" {
		return nil, errors.New("coordinator admin address is required")
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New("coordinator admin token is required")
	}
	if meshnetID <= 0 {
		return nil, fmt.Errorf("meshnet id must be positive, got %d", meshnetID)
	}
	return &Client{
		baseURL:   base,
		token:     token,
		meshnetID: meshnetID,
		hc:        &http.Client{Timeout: 15 * time.Second},
	}, nil
}

// MeshnetID returns the single meshnet this client is pinned to.
func (c *Client) MeshnetID() int64 { return c.meshnetID }

func (c *Client) meshnetPrefix() string {
	return "/admin/meshnets/" + strconv.FormatInt(c.meshnetID, 10)
}

// ListNodes returns every node registered in the pinned meshnet.
func (c *Client) ListNodes(ctx context.Context) ([]Node, error) {
	var nodes []Node
	if err := c.do(ctx, http.MethodGet, c.meshnetPrefix()+"/nodes?endpoint_activity=1", nil, &nodes); err != nil {
		return nil, err
	}
	if nodes == nil {
		nodes = []Node{}
	}
	return nodes, nil
}

// GetSettings returns the persisted approval settings of the pinned meshnet.
func (c *Client) GetSettings(ctx context.Context) (MeshnetSettings, error) {
	var out MeshnetSettings
	if err := c.do(ctx, http.MethodGet, c.meshnetPrefix()+"/settings", nil, &out); err != nil {
		return MeshnetSettings{}, err
	}
	return out, nil
}

// UpdateSettings persists the pinned meshnet's approval settings.
func (c *Client) UpdateSettings(ctx context.Context, in MeshnetSettings) (MeshnetSettings, error) {
	var out MeshnetSettings
	if err := c.do(ctx, http.MethodPut, c.meshnetPrefix()+"/settings", in, &out); err != nil {
		return MeshnetSettings{}, err
	}
	return out, nil
}

// ApproveRoute atomically approves one advertised route on a node in the pinned meshnet.
func (c *Client) ApproveRoute(ctx context.Context, nodeID int64, route netip.Prefix) (*Node, error) {
	return c.setRouteApproval(ctx, nodeID, route, "approve")
}

// RevokeRoute atomically revokes one route on a node in the pinned meshnet.
func (c *Client) RevokeRoute(ctx context.Context, nodeID int64, route netip.Prefix) (*Node, error) {
	return c.setRouteApproval(ctx, nodeID, route, "revoke")
}

func (c *Client) setRouteApproval(ctx context.Context, nodeID int64, route netip.Prefix, action string) (*Node, error) {
	if nodeID <= 0 {
		return nil, errors.New("node id must be positive")
	}
	if !route.IsValid() {
		return nil, errors.New("route prefix is invalid")
	}
	path := c.meshnetPrefix() + "/nodes/" + strconv.FormatInt(nodeID, 10) + "/routes/" + action
	body := struct {
		Route string `json:"route"`
	}{Route: route.Masked().String()}
	var updated Node
	if err := c.do(ctx, http.MethodPost, path, body, &updated); err != nil {
		return nil, err
	}
	return &updated, nil
}

// SetNodeApproved approves or unapproves a device in the pinned meshnet.
func (c *Client) SetNodeApproved(ctx context.Context, nodeID int64, approved bool) (*Node, error) {
	if nodeID <= 0 {
		return nil, errors.New("node id must be positive")
	}
	action := "approve"
	if !approved {
		action = "unapprove"
	}
	path := c.meshnetPrefix() + "/nodes/" + strconv.FormatInt(nodeID, 10) + "/" + action
	var updated Node
	if err := c.do(ctx, http.MethodPost, path, nil, &updated); err != nil {
		return nil, err
	}
	return &updated, nil
}

// SetNodeDisabled disables or enables a device in the pinned meshnet.
func (c *Client) SetNodeDisabled(ctx context.Context, nodeID int64, disabled bool) (*Node, error) {
	return c.setNodeDisabled(ctx, nodeID, "/", disabled)
}

// SetNodeMeshDisabled changes mesh participation without changing endpoint authorization.
func (c *Client) SetNodeMeshDisabled(ctx context.Context, nodeID int64, disabled bool) (*Node, error) {
	return c.setNodeDisabled(ctx, nodeID, "/mesh/", disabled)
}

func (c *Client) setNodeDisabled(ctx context.Context, nodeID int64, actionPrefix string, disabled bool) (*Node, error) {
	if nodeID <= 0 {
		return nil, errors.New("node id must be positive")
	}
	action := "disable"
	if !disabled {
		action = "enable"
	}
	path := c.meshnetPrefix() + "/nodes/" + strconv.FormatInt(nodeID, 10) + actionPrefix + action
	var updated Node
	if err := c.do(ctx, http.MethodPost, path, nil, &updated); err != nil {
		return nil, err
	}
	return &updated, nil
}

// SetServiceApproved confirms or unconfirms a declared service in the pinned meshnet.
func (c *Client) SetServiceApproved(ctx context.Context, serviceID int64, approved bool) (*Service, error) {
	if serviceID <= 0 {
		return nil, errors.New("service id must be positive")
	}
	action := "approve"
	if !approved {
		action = "unapprove"
	}
	path := c.meshnetPrefix() + "/services/" + strconv.FormatInt(serviceID, 10) + "/" + action
	var updated Service
	if err := c.do(ctx, http.MethodPost, path, nil, &updated); err != nil {
		return nil, err
	}
	return &updated, nil
}

// ListAuthKeys returns all self-hosted auth keys (invites) for the pinned meshnet.
func (c *Client) ListAuthKeys(ctx context.Context) ([]AuthKey, error) {
	var out struct {
		Items []AuthKey `json:"items"`
	}
	if err := c.do(ctx, http.MethodGet, c.meshnetPrefix()+"/authkeys", nil, &out); err != nil {
		return nil, err
	}
	if out.Items == nil {
		out.Items = []AuthKey{}
	}
	return out.Items, nil
}

// CreateAuthKey mints a new invite key for the pinned meshnet.
func (c *Client) CreateAuthKey(ctx context.Context, req CreateAuthKeyRequest) (*AuthKey, error) {
	var out AuthKey
	if err := c.do(ctx, http.MethodPost, c.meshnetPrefix()+"/authkeys", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RevokeAuthKey revokes an invite key in the pinned meshnet.
func (c *Client) RevokeAuthKey(ctx context.Context, keyID int64) error {
	if keyID <= 0 {
		return errors.New("key id must be positive")
	}
	path := c.meshnetPrefix() + "/authkeys/" + strconv.FormatInt(keyID, 10)
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// GetListenerTLS reads the coordinator's listener TLS posture for invite links.
func (c *Client) GetListenerTLS(ctx context.Context) (ListenerTLS, error) {
	var out ListenerTLS
	if err := c.do(ctx, http.MethodGet, "/admin/tls", nil, &out); err != nil {
		return ListenerTLS{}, err
	}
	return out, nil
}

// ApproveAliasHost atomically approves one requested /32 host alias on a node.
func (c *Client) ApproveAliasHost(ctx context.Context, nodeID int64, host netip.Prefix) (*Node, error) {
	return c.setAliasHostApproval(ctx, nodeID, host, "approve")
}

// RevokeAliasHost atomically revokes one /32 host alias on a node.
func (c *Client) RevokeAliasHost(ctx context.Context, nodeID int64, host netip.Prefix) (*Node, error) {
	return c.setAliasHostApproval(ctx, nodeID, host, "revoke")
}

func (c *Client) setAliasHostApproval(ctx context.Context, nodeID int64, host netip.Prefix, action string) (*Node, error) {
	if nodeID <= 0 {
		return nil, errors.New("node id must be positive")
	}
	if !host.IsValid() || !host.Addr().Is4() || host.Bits() != 32 {
		return nil, errors.New("host alias target must be an IPv4 /32 prefix")
	}
	path := c.meshnetPrefix() + "/nodes/" + strconv.FormatInt(nodeID, 10) + "/aliases/" + action
	body := struct {
		Host string `json:"host"`
	}{Host: host.Masked().String()}
	var updated Node
	if err := c.do(ctx, http.MethodPost, path, body, &updated); err != nil {
		return nil, err
	}
	return &updated, nil
}

// RenameNode updates a node's MagicDNS name inside the pinned meshnet.
func (c *Client) RenameNode(ctx context.Context, nodeID int64, name string) (*Node, error) {
	if nodeID <= 0 {
		return nil, errors.New("node id must be positive")
	}
	path := c.meshnetPrefix() + "/nodes/" + strconv.FormatInt(nodeID, 10) + "/name"
	var updated Node
	if err := c.do(ctx, http.MethodPost, path, map[string]string{"name": strings.TrimSpace(name)}, &updated); err != nil {
		return nil, err
	}
	return &updated, nil
}

// SetNodeTags replaces a node's ACL tags inside the pinned meshnet.
func (c *Client) SetNodeTags(ctx context.Context, nodeID int64, tags []string) (*Node, error) {
	if nodeID <= 0 {
		return nil, errors.New("node id must be positive")
	}
	if tags == nil {
		tags = []string{}
	}
	path := c.meshnetPrefix() + "/nodes/" + strconv.FormatInt(nodeID, 10) + "/tags"
	var updated Node
	if err := c.do(ctx, http.MethodPost, path, map[string][]string{"tags": tags}, &updated); err != nil {
		return nil, err
	}
	return &updated, nil
}

// DeleteNode permanently deletes a node in the pinned meshnet.
func (c *Client) DeleteNode(ctx context.Context, nodeID int64) error {
	if nodeID <= 0 {
		return errors.New("node id must be positive")
	}
	path := c.meshnetPrefix() + "/nodes/" + strconv.FormatInt(nodeID, 10)
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// RemoveNode deletes a node and settles its addresses or its key. A coordinator
// older than this answers 404 and deletes nothing.
func (c *Client) RemoveNode(ctx context.Context, nodeID int64, releaseNames, revokeKey bool) error {
	if nodeID <= 0 {
		return errors.New("node id must be positive")
	}
	path := c.meshnetPrefix() + "/nodes/" + strconv.FormatInt(nodeID, 10) + "/remove"
	return c.do(ctx, http.MethodPost, path, map[string]bool{"release_names": releaseNames, "revoke_key": revokeKey}, nil)
}

// EndpointNames is which device each public address belongs to.
type EndpointNames struct {
	Enforced bool `json:"enforced"`
	// EnforcedBy is set while enforcement may not have reached every edge yet.
	EnforcedBy *time.Time     `json:"enforced_by,omitempty"`
	Names      []EndpointName `json:"names"`
}

type EndpointName struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Devices []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"devices"`
	Since    time.Time  `json:"since"`
	Until    *time.Time `json:"until,omitempty"`
	Expected string     `json:"expected"`
}

// EndpointNameAction is a decision about one address, or about all of them
// (confirm-all, enforce, stop-enforcing).
type EndpointNameAction struct {
	Action   string `json:"action"`
	Name     string `json:"name"`
	Expected string `json:"expected"`
	NodeID   int64  `json:"node_id"`
}

func (c *Client) ListEndpointNames(ctx context.Context) (EndpointNames, error) {
	var out EndpointNames
	err := c.do(ctx, http.MethodGet, "/admin/endpoint-names", nil, &out)
	if out.Names == nil {
		out.Names = []EndpointName{}
	}
	return out, err
}

func (c *Client) DecideEndpointName(ctx context.Context, in EndpointNameAction) error {
	return c.do(ctx, http.MethodPost, "/admin/endpoint-names", in, nil)
}

// GetUsage returns device seat and alias pool usage for the pinned meshnet.
func (c *Client) GetUsage(ctx context.Context) (SeatUsage, error) {
	var out SeatUsage
	if err := c.do(ctx, http.MethodGet, c.meshnetPrefix()+"/usage", nil, &out); err != nil {
		return SeatUsage{}, err
	}
	return out, nil
}

// CreateService creates an admin-authored (confirmed) service on a device.
func (c *Client) CreateService(ctx context.Context, req CreateServiceRequest) (*Service, error) {
	var out Service
	if err := c.do(ctx, http.MethodPost, c.meshnetPrefix()+"/services", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteService removes an admin-authored service in the pinned meshnet.
func (c *Client) DeleteService(ctx context.Context, serviceID int64) error {
	if serviceID <= 0 {
		return errors.New("service id must be positive")
	}
	path := c.meshnetPrefix() + "/services/" + strconv.FormatInt(serviceID, 10)
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// TunnelItem is one self-hosted reverse tunnel endpoint reported by a device.
type TunnelItem struct {
	ID         int64  `json:"id"`
	NodeID     int64  `json:"node_id"`
	NodeName   string `json:"node_name"`
	NodeOnline bool   `json:"node_online"`
	Name       string `json:"name"`
	Type       string `json:"type"`
	PublicAddr string `json:"public_addr"`
	LocalAddr  string `json:"local_addr"`
	Status     string `json:"status"`
	Traffic30d int64  `json:"traffic_30d"`
	FirstSeen  string `json:"first_seen,omitempty"`
	ReportedAt string `json:"reported_at,omitempty"`
}

// EdgeEndpoint is one self-hosted edge control address that devices dial.
type EdgeEndpoint struct {
	Addr  string `json:"addr"`
	Pin   string `json:"pin,omitempty"`
	Trust string `json:"trust"`
}

// EndpointSettings controls self-hosted endpoint publishing permissions.
type EndpointSettings struct {
	Enabled           bool    `json:"enabled"`
	DisabledNodeIDs   []int64 `json:"disabled_node_ids"`
	MaxTunnelsPerNode int     `json:"max_tunnels_per_node"`
}

// TunnelList holds the meshnet's reported endpoints, configured edges, and settings.
type TunnelList struct {
	Supported   bool             `json:"supported"`
	HasGrantKey bool             `json:"has_grant_key"`
	Edges       []EdgeEndpoint   `json:"edges"`
	Tunnels     []TunnelItem     `json:"tunnels"`
	Settings    EndpointSettings `json:"settings"`
}

// TrafficDay is one viewer-local day of combined tunnel + relay bytes.
type TrafficDay struct {
	Start string `json:"start"`
	Bytes int64  `json:"bytes"`
}

// TrafficUsage holds monthly and daily traffic figures from the coordinator.
type TrafficUsage struct {
	Unavailable      string       `json:"unavailable,omitempty"`
	RelayNotRecorded bool         `json:"relay_not_recorded"`
	MonthFrom        string       `json:"month_from,omitempty"`
	MonthTo          string       `json:"month_to,omitempty"`
	MonthTunnel      int64        `json:"month_tunnel"`
	MonthRelay       int64        `json:"month_relay"`
	Days             []TrafficDay `json:"days"`
}

// ListTunnels fetches self-hosted reverse tunnels, configured edges, and endpoint settings.
func (c *Client) ListTunnels(ctx context.Context) (TunnelList, error) {
	var out TunnelList
	out.Settings.Enabled = true
	if err := c.do(ctx, http.MethodGet, c.meshnetPrefix()+"/tunnels", nil, &out); err != nil {
		return TunnelList{}, err
	}
	if out.Edges == nil {
		out.Edges = []EdgeEndpoint{}
	}
	if out.Tunnels == nil {
		out.Tunnels = []TunnelItem{}
	}
	if out.Settings.DisabledNodeIDs == nil {
		out.Settings.DisabledNodeIDs = []int64{}
	}
	return out, nil
}

// UpdateEndpointSettings updates global self-hosted endpoint settings.
func (c *Client) UpdateEndpointSettings(ctx context.Context, in EndpointSettings) (EndpointSettings, error) {
	var out EndpointSettings
	if err := c.do(ctx, http.MethodPut, c.meshnetPrefix()+"/tunnels/settings", in, &out); err != nil {
		return EndpointSettings{}, err
	}
	if out.DisabledNodeIDs == nil {
		out.DisabledNodeIDs = []int64{}
	}
	return out, nil
}

// SetNodeEndpointsEnabled enables or disables endpoint publishing for one device.
func (c *Client) SetNodeEndpointsEnabled(ctx context.Context, nodeID int64, enabled bool) (EndpointSettings, error) {
	if nodeID <= 0 {
		return EndpointSettings{}, errors.New("node id must be positive")
	}
	action := "enable"
	if !enabled {
		action = "disable"
	}
	path := c.meshnetPrefix() + "/tunnels/nodes/" + strconv.FormatInt(nodeID, 10) + "/" + action
	var out EndpointSettings
	if err := c.do(ctx, http.MethodPost, path, nil, &out); err != nil {
		return EndpointSettings{}, err
	}
	if out.DisabledNodeIDs == nil {
		out.DisabledNodeIDs = []int64{}
	}
	return out, nil
}

// DeleteTunnel deletes one reported endpoint record.
func (c *Client) DeleteTunnel(ctx context.Context, nodeID int64, name string) error {
	if nodeID <= 0 || strings.TrimSpace(name) == "" {
		return errors.New("node id and name are required")
	}
	body := map[string]any{"node_id": nodeID, "name": strings.TrimSpace(name)}
	return c.do(ctx, http.MethodPost, c.meshnetPrefix()+"/tunnels/delete", body, nil)
}

// PurgeOfflineTunnels clears all offline/stale endpoint records and returns how many were removed.
func (c *Client) PurgeOfflineTunnels(ctx context.Context) (int, error) {
	var out struct {
		Removed int `json:"removed"`
	}
	if err := c.do(ctx, http.MethodPost, c.meshnetPrefix()+"/tunnels/purge-offline", nil, &out); err != nil {
		return 0, err
	}
	return out.Removed, nil
}

// GetTrafficUsage fetches monthly and daily traffic totals in the viewer's time zone.
func (c *Client) GetTrafficUsage(ctx context.Context, tz string, offsetMin string, days int) (TrafficUsage, error) {
	q := url.Values{}
	if strings.TrimSpace(tz) != "" {
		q.Set("tz", strings.TrimSpace(tz))
	}
	if strings.TrimSpace(offsetMin) != "" {
		q.Set("offset_min", strings.TrimSpace(offsetMin))
	}
	if days > 0 {
		q.Set("days", strconv.Itoa(days))
	}
	path := c.meshnetPrefix() + "/traffic"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out TrafficUsage
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return TrafficUsage{}, err
	}
	if out.Days == nil {
		out.Days = []TrafficDay{}
	}
	return out, nil
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	return c.doWithHeaders(ctx, method, path, body, nil, out)
}

func (c *Client) doWithHeaders(ctx context.Context, method, path string, body any, headers map[string]string, out any) error {
	var rd io.Reader
	if body != nil {
		if raw, ok := body.(json.RawMessage); ok {
			rd = bytes.NewReader(raw)
		} else {
			b, err := json.Marshal(body)
			if err != nil {
				return err
			}
			rd = bytes.NewReader(b)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("contact coordinator: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("read coordinator response: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		return &APIError{
			StatusCode: resp.StatusCode,
			Body:       strings.TrimSpace(string(raw)),
		}
	}
	if out != nil && len(raw) > 0 {
		if rawOut, ok := out.(*json.RawMessage); ok {
			*rawOut = append((*rawOut)[:0], raw...)
		} else if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode coordinator response: %w", err)
		}
	}
	return nil
}

func normalizeBaseURL(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	if strings.Contains(addr, "://") {
		return strings.TrimRight(addr, "/")
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://" + addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}
