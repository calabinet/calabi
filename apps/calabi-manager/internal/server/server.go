package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/calabinet/calabi/apps/calabi-manager/internal/auth"
	"github.com/calabinet/calabi/apps/calabi-manager/internal/coordclient"
)

const sessionCookieName = "calabi_manager_session"

// CoordAPI is the allowlisted subset of coordinator operations Manager calls.
type CoordAPI interface {
	MeshnetID() int64
	ListNodes(ctx context.Context) ([]coordclient.Node, error)
	GetUsage(ctx context.Context) (coordclient.SeatUsage, error)
	GetSettings(ctx context.Context) (coordclient.MeshnetSettings, error)
	UpdateSettings(ctx context.Context, in coordclient.MeshnetSettings) (coordclient.MeshnetSettings, error)
	ApproveRoute(ctx context.Context, nodeID int64, route netip.Prefix) (*coordclient.Node, error)
	RevokeRoute(ctx context.Context, nodeID int64, route netip.Prefix) (*coordclient.Node, error)
	ApproveAliasHost(ctx context.Context, nodeID int64, host netip.Prefix) (*coordclient.Node, error)
	RevokeAliasHost(ctx context.Context, nodeID int64, host netip.Prefix) (*coordclient.Node, error)
	SetNodeApproved(ctx context.Context, nodeID int64, approved bool) (*coordclient.Node, error)
	SetNodeDisabled(ctx context.Context, nodeID int64, disabled bool) (*coordclient.Node, error)
	SetNodeMeshDisabled(ctx context.Context, nodeID int64, disabled bool) (*coordclient.Node, error)
	RenameNode(ctx context.Context, nodeID int64, name string) (*coordclient.Node, error)
	SetNodeTags(ctx context.Context, nodeID int64, tags []string) (*coordclient.Node, error)
	DeleteNode(ctx context.Context, nodeID int64) error
	RemoveNode(ctx context.Context, nodeID int64, releaseNames, revokeKey bool) error
	ListEndpointNames(ctx context.Context) (coordclient.EndpointNames, error)
	DecideEndpointName(ctx context.Context, in coordclient.EndpointNameAction) error
	SetServiceApproved(ctx context.Context, serviceID int64, approved bool) (*coordclient.Service, error)
	CreateService(ctx context.Context, req coordclient.CreateServiceRequest) (*coordclient.Service, error)
	DeleteService(ctx context.Context, serviceID int64) error
	ListAuthKeys(ctx context.Context) ([]coordclient.AuthKey, error)
	CreateAuthKey(ctx context.Context, req coordclient.CreateAuthKeyRequest) (*coordclient.AuthKey, error)
	RevokeAuthKey(ctx context.Context, keyID int64) error
	GetListenerTLS(ctx context.Context) (coordclient.ListenerTLS, error)
	ListTunnels(ctx context.Context) (coordclient.TunnelList, error)
	UpdateEndpointSettings(ctx context.Context, in coordclient.EndpointSettings) (coordclient.EndpointSettings, error)
	SetNodeEndpointsEnabled(ctx context.Context, nodeID int64, enabled bool) (coordclient.EndpointSettings, error)
	DeleteTunnel(ctx context.Context, nodeID int64, name string) error
	PurgeOfflineTunnels(ctx context.Context) (int, error)
	GetTrafficUsage(ctx context.Context, tz string, offsetMin string, days int) (coordclient.TrafficUsage, error)
}

// Config configures the Calabi Manager HTTP handler.
type Config struct {
	Auth           *auth.Store
	Coord          CoordAPI
	PublicAddr     string
	StaticFS       fs.FS
	AllowedOrigins []string
	CookieSecure   bool
	SessionTTL     time.Duration
	Logger         *slog.Logger
}

type handler struct {
	auth           *auth.Store
	coord          CoordAPI
	publicAddr     string
	staticFS       fs.FS
	allowedOrigins map[string]bool
	cookieSecure   bool
	sessionTTL     time.Duration
	logger         *slog.Logger
}

// New builds the HTTP handler serving Calabi Manager's API and embedded UI.
func New(cfg Config) http.Handler {
	allowed := make(map[string]bool, len(cfg.AllowedOrigins))
	for _, raw := range cfg.AllowedOrigins {
		if norm, ok := normalizeOrigin(raw); ok {
			allowed[norm] = true
		}
	}
	ttl := cfg.SessionTTL
	if ttl <= 0 {
		ttl = auth.DefaultSessionTTL
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	h := &handler{
		auth:           cfg.Auth,
		coord:          cfg.Coord,
		publicAddr:     strings.TrimSpace(cfg.PublicAddr),
		staticFS:       cfg.StaticFS,
		allowedOrigins: allowed,
		cookieSecure:   cfg.CookieSecure,
		sessionTTL:     ttl,
		logger:         logger,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", h.handleHealthz)
	mux.HandleFunc("GET /api/auth/me", h.handleAuthMe)
	mux.HandleFunc("POST /api/auth/login", h.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", h.handleLogout)
	mux.HandleFunc("POST /api/auth/password", h.handleChangePassword)
	mux.HandleFunc("POST /api/auth/sessions/revoke-others", h.handleRevokeOtherSessions)

	// Read endpoints
	mux.HandleFunc("GET /api/overview", h.handleOverview)
	mux.HandleFunc("GET /api/routes", h.handleListRoutes)
	mux.HandleFunc("GET /api/invites", h.handleListInvites)
	mux.HandleFunc("GET /api/tunnels", h.handleListTunnels)
	mux.HandleFunc("GET /api/traffic", h.handleTrafficUsage)
	mux.HandleFunc("GET /api/endpoint-names", h.handleListEndpointNames)

	// Self-hosted endpoint settings & cleanup
	mux.HandleFunc("PUT /api/tunnels/settings", h.handleUpdateEndpointSettings)
	mux.HandleFunc("POST /api/tunnels/device/enable", h.handleSetDeviceEndpointsEnabled(true))
	mux.HandleFunc("POST /api/tunnels/device/disable", h.handleSetDeviceEndpointsEnabled(false))
	mux.HandleFunc("POST /api/tunnels/delete", h.handleDeleteTunnel)
	mux.HandleFunc("POST /api/tunnels/purge-offline", h.handlePurgeOfflineTunnels)
	mux.HandleFunc("POST /api/endpoint-names", h.handleEndpointNameAction)

	// Atomic single-route & host alias approvals
	mux.HandleFunc("POST /api/routes/approve", h.handleSetRouteApproval(true))
	mux.HandleFunc("POST /api/routes/revoke", h.handleSetRouteApproval(false))
	mux.HandleFunc("POST /api/aliases/approve", h.handleSetAliasHostApproval(true))
	mux.HandleFunc("POST /api/aliases/revoke", h.handleSetAliasHostApproval(false))

	// Device approval, disable/enable, rename, tags, delete
	mux.HandleFunc("POST /api/devices/approve", h.handleSetDeviceApproved(true))
	mux.HandleFunc("POST /api/devices/unapprove", h.handleSetDeviceApproved(false))
	mux.HandleFunc("POST /api/devices/disable", h.handleSetDeviceDisabled(true, false))
	mux.HandleFunc("POST /api/devices/enable", h.handleSetDeviceDisabled(false, false))
	mux.HandleFunc("POST /api/devices/mesh/disable", h.handleSetDeviceDisabled(true, true))
	mux.HandleFunc("POST /api/devices/mesh/enable", h.handleSetDeviceDisabled(false, true))
	mux.HandleFunc("POST /api/devices/rename", h.handleRenameDevice)
	mux.HandleFunc("POST /api/devices/tags", h.handleSetDeviceTags)
	mux.HandleFunc("POST /api/devices/delete", h.handleDeleteDevice)

	// Declared & admin-authored services
	mux.HandleFunc("POST /api/services/approve", h.handleSetServiceApproved(true))
	mux.HandleFunc("POST /api/services/unapprove", h.handleSetServiceApproved(false))
	mux.HandleFunc("POST /api/services/create", h.handleCreateService)
	mux.HandleFunc("POST /api/services/delete", h.handleDeleteService)

	// Self-hosted invites (auth keys)
	mux.HandleFunc("POST /api/invites", h.handleCreateInvite)
	mux.HandleFunc("POST /api/invites/revoke", h.handleRevokeInvite)

	// Meshnet approval policy settings
	mux.HandleFunc("PUT /api/settings", h.handleUpdateSettings)

	// Reject any unknown /api/* route with JSON 404 rather than serving index.html.
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeAPIError(w, http.StatusNotFound, "not_found", "API endpoint not found")
	})

	if h.staticFS != nil {
		fileServer := http.FileServer(http.FS(h.staticFS))
		mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			p := strings.TrimPrefix(r.URL.Path, "/")
			if p != "" {
				if f, err := h.staticFS.Open(p); err == nil {
					_ = f.Close()
					fileServer.ServeHTTP(w, r)
					return
				}
			}
			indexBytes, err := fs.ReadFile(h.staticFS, "index.html")
			if err != nil {
				http.Error(w, "UI assets unavailable", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write(indexBytes)
			}
		}))
	}

	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; object-src 'none'; frame-ancestors 'none'; base-uri 'self'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func (h *handler) handleHealthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *handler) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	initialized, err := h.auth.Initialized()
	if err != nil {
		h.logger.Error("check admin initialization failed", "err", err)
		writeAPIError(w, http.StatusInternalServerError, "auth_store_error", "failed to read administrator state")
		return
	}
	resp := map[string]any{
		"initialized":   initialized,
		"authenticated": false,
		"meshnet_id":    h.coord.MeshnetID(),
	}
	if !initialized {
		writeJSON(w, http.StatusOK, resp)
		return
	}
	sess, ok := h.currentSession(r)
	if !ok {
		writeJSON(w, http.StatusOK, resp)
		return
	}
	resp["authenticated"] = true
	resp["username"] = sess.Username
	resp["csrf_token"] = sess.CSRFToken
	resp["expires_at"] = sess.ExpiresAt.UTC().Format(time.RFC3339)
	writeJSON(w, http.StatusOK, resp)
}

func (h *handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !h.checkOrigin(r) {
		writeAPIError(w, http.StatusForbidden, "origin_rejected", "cross-origin write request rejected")
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "invalid login payload")
		return
	}
	token, sess, err := h.auth.Authenticate(clientKey(r), body.Username, body.Password)
	switch {
	case errors.Is(err, auth.ErrNotInitialized):
		writeAPIError(w, http.StatusServiceUnavailable, "not_initialized", "administrator password is not initialized on this server")
		return
	case errors.Is(err, auth.ErrRateLimited):
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "too many failed login attempts; wait and try again")
		return
	case errors.Is(err, auth.ErrInvalidCredentials):
		writeAPIError(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
		return
	case err != nil:
		h.logger.Error("login failed", "err", err)
		writeAPIError(w, http.StatusInternalServerError, "auth_error", "authentication failed")
		return
	}

	http.SetCookie(w, h.sessionCookie(r, token, int(h.sessionTTL.Seconds())))
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"username":      sess.Username,
		"csrf_token":    sess.CSRFToken,
		"expires_at":    sess.ExpiresAt.UTC().Format(time.RFC3339),
		"meshnet_id":    h.coord.MeshnetID(),
	})
}

func (h *handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if !h.checkOrigin(r) {
		writeAPIError(w, http.StatusForbidden, "origin_rejected", "cross-origin write request rejected")
		return
	}
	sess, rawToken, ok := h.requireSession(w, r)
	if !ok {
		return
	}
	if !checkCSRF(r, sess) {
		writeAPIError(w, http.StatusForbidden, "invalid_csrf", "missing or invalid CSRF token")
		return
	}
	if err := h.auth.RevokeSession(rawToken); err != nil {
		h.logger.Error("revoke session failed", "err", err)
		writeAPIError(w, http.StatusInternalServerError, "logout_failed", "failed to clear session")
		return
	}
	http.SetCookie(w, h.sessionCookie(r, "", -1))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type routeItem struct {
	NodeID       int64  `json:"node_id"`
	NodeName     string `json:"node_name"`
	HostName     string `json:"host_name"`
	Overlay      string `json:"overlay"`
	OS           string `json:"os,omitempty"`
	Online       bool   `json:"online"`
	Disabled     bool   `json:"disabled"`
	NodeApproved bool   `json:"node_approved"`
	Route        string `json:"route"`
	Status       string `json:"status"` // "pending" | "approved"
	IsExit       bool   `json:"is_exit"`
	Alias        string `json:"alias,omitempty"`
}

type serviceItem struct {
	ID            int64  `json:"id"`
	NodeID        int64  `json:"node_id"`
	NodeName      string `json:"node_name"`
	Overlay       string `json:"overlay"`
	NodeOnline    bool   `json:"node_online"`
	NodeDisabled  bool   `json:"node_disabled"`
	NodeApproved  bool   `json:"node_approved"`
	Name          string `json:"name"`
	Proto         string `json:"proto"`
	Port          int    `json:"port"`
	Target        string `json:"target,omitempty"`
	Note          string `json:"note,omitempty"`
	HealthChecked bool   `json:"health_checked"`
	TargetOK      bool   `json:"target_ok"`
	MeshOK        bool   `json:"mesh_ok"`
	Approved      bool   `json:"approved"`
	Source        string `json:"source"`
}

type deviceItem struct {
	ID                       int64                    `json:"id"`
	Name                     string                   `json:"name"`
	HostName                 string                   `json:"host_name"`
	Overlay                  string                   `json:"overlay"`
	OS                       string                   `json:"os,omitempty"`
	ClientType               string                   `json:"client_type,omitempty"`
	AppVersion               string                   `json:"app_version,omitempty"`
	CoreVersion              string                   `json:"core_version,omitempty"`
	EndpointRecentlyReported bool                     `json:"endpoint_recently_reported,omitempty"`
	DERPHome                 string                   `json:"derp_home,omitempty"`
	Online                   bool                     `json:"online"`
	Disabled                 bool                     `json:"disabled"`
	MeshDisabled             bool                     `json:"mesh_disabled,omitempty"`
	Approved                 bool                     `json:"approved"`
	Tags                     []string                 `json:"tags"`
	AdvertisedRoutes         []string                 `json:"advertised_routes"`
	ApprovedRoutes           []string                 `json:"approved_routes"`
	HostAliasRequests        []string                 `json:"host_alias_requests,omitempty"`
	ApprovedAliasHosts       []string                 `json:"approved_alias_hosts,omitempty"`
	RouteAliases             []coordclient.RouteAlias `json:"route_aliases,omitempty"`
	ServiceNames             []string                 `json:"service_names"`
	AdvertisedCount          int                      `json:"advertised_count"`
	ApprovedCount            int                      `json:"approved_count"`
	LastSeen                 string                   `json:"last_seen"`
	CreatedAt                string                   `json:"created_at,omitempty"`
}

type inviteItem struct {
	ID          int64    `json:"id"`
	Prefix      string   `json:"prefix"`
	Tags        []string `json:"tags"`
	MaxUses     int      `json:"max_uses"`
	Uses        int      `json:"uses"`
	ExpiresAtMS int64    `json:"expires_at_ms,omitempty"`
	RevokedAtMS int64    `json:"revoked_at_ms,omitempty"`
	CreatedAtMS int64    `json:"created_at_ms"`
	Note        string   `json:"note,omitempty"`
	State       string   `json:"state"` // "usable" | "used_up" | "expired" | "revoked"
}

type aliasItem struct {
	NodeID         int64  `json:"node_id"`
	NodeName       string `json:"node_name"`
	HostName       string `json:"host_name"`
	Overlay        string `json:"overlay"`
	Online         bool   `json:"online"`
	Disabled       bool   `json:"disabled"`
	Host           string `json:"host"`
	Alias          string `json:"alias,omitempty"`
	Status         string `json:"status"` // "pending" | "approved"
	SubnetApproved bool   `json:"subnet_approved"`
}

type overviewSummary struct {
	TotalDevices     int `json:"total_devices"`
	OnlineDevices    int `json:"online_devices"`
	PendingDevices   int `json:"pending_devices"`
	DisabledDevices  int `json:"disabled_devices"`
	PendingSubnets   int `json:"pending_subnets"`
	ApprovedSubnets  int `json:"approved_subnets"`
	PendingExits     int `json:"pending_exits"`
	ApprovedExits    int `json:"approved_exits"`
	PendingAliases   int `json:"pending_aliases"`
	ApprovedAliases  int `json:"approved_aliases"`
	PendingServices  int `json:"pending_services"`
	ApprovedServices int `json:"approved_services"`
	ActiveInvites    int `json:"active_invites"`
}

type overviewResponse struct {
	MeshnetID        int64                       `json:"meshnet_id"`
	PublicAddr       string                      `json:"public_addr,omitempty"`
	Settings         coordclient.MeshnetSettings `json:"settings"`
	Usage            coordclient.SeatUsage       `json:"usage"`
	ActiveSessions   int                         `json:"active_sessions"`
	Summary          overviewSummary             `json:"summary"`
	Subnets          []routeItem                 `json:"subnets"`
	Exits            []routeItem                 `json:"exits"`
	Aliases          []aliasItem                 `json:"aliases"`
	Devices          []deviceItem                `json:"devices"`
	Nodes            []deviceItem                `json:"nodes"` // backward-compatible alias for /api/routes consumers
	Services         []serviceItem               `json:"services"`
	InvitesSupported bool                        `json:"invites_supported"`
	Invites          []inviteItem                `json:"invites"`
}

func (h *handler) buildOverview(ctx context.Context, includeInvites bool) (*overviewResponse, error) {
	nodes, err := h.coord.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	settings, err := h.coord.GetSettings(ctx)
	if err != nil {
		return nil, err
	}

	resp := &overviewResponse{
		MeshnetID:  h.coord.MeshnetID(),
		PublicAddr: h.publicAddr,
		Settings:   settings,
		Subnets:    []routeItem{},
		Exits:      []routeItem{},
		Aliases:    []aliasItem{},
		Devices:    make([]deviceItem, 0, len(nodes)),
		Services:   []serviceItem{},
		Invites:    []inviteItem{},
	}
	if u, uerr := h.coord.GetUsage(ctx); uerr == nil {
		resp.Usage = u
	}
	if cnt, serr := h.auth.ActiveSessionCount(); serr == nil {
		resp.ActiveSessions = cnt
	}
	resp.Summary.TotalDevices = len(nodes)

	for _, n := range nodes {
		if n.Online {
			resp.Summary.OnlineDevices++
		}
		if n.Disabled {
			resp.Summary.DisabledDevices++
		} else if !n.Approved {
			resp.Summary.PendingDevices++
		}

		approvedSet := make(map[string]bool, len(n.ApprovedRoutes))
		approvedList := make([]string, 0, len(n.ApprovedRoutes))
		approvedSubnetPrefixes := make([]netip.Prefix, 0, len(n.ApprovedRoutes))
		for _, rt := range n.ApprovedRoutes {
			c := canonicalRoute(rt)
			if c != "" && !approvedSet[c] {
				approvedSet[c] = true
				approvedList = append(approvedList, c)
				if p, err := netip.ParsePrefix(c); err == nil && p.Bits() > 0 {
					approvedSubnetPrefixes = append(approvedSubnetPrefixes, p.Masked())
				}
			}
		}
		aliasByReal := make(map[string]string, len(n.RouteAliases))
		hostAliasByReal := make(map[string]string, len(n.RouteAliases))
		for _, ra := range n.RouteAliases {
			if ra.Host {
				hostAliasByReal[canonicalRoute(ra.Real)] = ra.Alias
			} else {
				aliasByReal[canonicalRoute(ra.Real)] = ra.Alias
			}
		}
		approvedHostSet := make(map[string]bool, len(n.ApprovedAliasHosts))
		for _, hraw := range n.ApprovedAliasHosts {
			if p, ok := parseHostPrefix(hraw); ok {
				approvedHostSet[p.String()] = true
			}
		}
		seenAlias := make(map[string]bool, len(n.HostAliasRequests))
		for _, hraw := range n.HostAliasRequests {
			p, ok := parseHostPrefix(hraw)
			if !ok {
				continue
			}
			key := p.String()
			if seenAlias[key] {
				continue
			}
			seenAlias[key] = true
			status := "pending"
			if approvedHostSet[key] {
				status = "approved"
				resp.Summary.ApprovedAliases++
			} else {
				resp.Summary.PendingAliases++
			}
			resp.Aliases = append(resp.Aliases, aliasItem{
				NodeID:         n.ID,
				NodeName:       n.Name,
				HostName:       n.HostName,
				Overlay:        n.Overlay,
				Online:         n.Online,
				Disabled:       n.Disabled,
				Host:           key,
				Alias:          hostAliasByReal[key],
				Status:         status,
				SubnetApproved: hostCoveredByApprovedSubnets(p, approvedSubnetPrefixes),
			})
		}

		seen := make(map[string]bool, len(n.AdvertisedRoutes))
		advertisedList := make([]string, 0, len(n.AdvertisedRoutes))
		for _, raw := range n.AdvertisedRoutes {
			cidr := canonicalRoute(raw)
			if cidr == "" || seen[cidr] {
				continue
			}
			seen[cidr] = true
			advertisedList = append(advertisedList, cidr)
			status := "pending"
			if approvedSet[cidr] {
				status = "approved"
			}
			exit := isExitCIDR(cidr)
			item := routeItem{
				NodeID:       n.ID,
				NodeName:     n.Name,
				HostName:     n.HostName,
				Overlay:      n.Overlay,
				OS:           n.OS,
				Online:       n.Online,
				Disabled:     n.Disabled,
				NodeApproved: n.Approved,
				Route:        cidr,
				Status:       status,
				IsExit:       exit,
				Alias:        aliasByReal[cidr],
			}
			if exit {
				resp.Exits = append(resp.Exits, item)
				if status == "approved" {
					resp.Summary.ApprovedExits++
				} else {
					resp.Summary.PendingExits++
				}
			} else {
				resp.Subnets = append(resp.Subnets, item)
				if status == "approved" {
					resp.Summary.ApprovedSubnets++
				} else {
					resp.Summary.PendingSubnets++
				}
			}
		}

		svcNames := make([]string, 0, len(n.Services))
		for _, svc := range n.Services {
			if svc.Approved {
				resp.Summary.ApprovedServices++
				svcNames = append(svcNames, svc.Name)
			} else {
				resp.Summary.PendingServices++
			}
			resp.Services = append(resp.Services, serviceItem{
				ID:            svc.ID,
				NodeID:        n.ID,
				NodeName:      n.Name,
				Overlay:       n.Overlay,
				NodeOnline:    n.Online,
				NodeDisabled:  n.Disabled,
				NodeApproved:  n.Approved,
				Name:          svc.Name,
				Proto:         svc.Proto,
				Port:          svc.Port,
				Target:        svc.Target,
				Note:          svc.Note,
				HealthChecked: svc.HealthChecked,
				TargetOK:      svc.TargetOK,
				MeshOK:        svc.MeshOK,
				Approved:      svc.Approved,
				Source:        svc.Source,
			})
		}

		tags := n.Tags
		if tags == nil {
			tags = []string{}
		}
		resp.Devices = append(resp.Devices, deviceItem{
			ID:                       n.ID,
			Name:                     n.Name,
			HostName:                 n.HostName,
			Overlay:                  n.Overlay,
			OS:                       n.OS,
			ClientType:               n.ClientType,
			AppVersion:               n.AppVersion,
			CoreVersion:              n.CoreVersion,
			EndpointRecentlyReported: n.EndpointRecentlyReported,
			DERPHome:                 n.DERPHome,
			Online:                   n.Online,
			Disabled:                 n.Disabled,
			MeshDisabled:             n.MeshDisabled,
			Approved:                 n.Approved,
			Tags:                     tags,
			AdvertisedRoutes:         advertisedList,
			ApprovedRoutes:           approvedList,
			HostAliasRequests:        n.HostAliasRequests,
			ApprovedAliasHosts:       n.ApprovedAliasHosts,
			RouteAliases:             n.RouteAliases,
			ServiceNames:             svcNames,
			AdvertisedCount:          len(advertisedList),
			ApprovedCount:            len(approvedList),
			LastSeen:                 n.LastSeen,
			CreatedAt:                n.CreatedAt,
		})
	}

	sortRoutes := func(items []routeItem) {
		sort.Slice(items, func(i, j int) bool {
			if items[i].Status != items[j].Status {
				return items[i].Status == "pending"
			}
			if items[i].NodeName != items[j].NodeName {
				return items[i].NodeName < items[j].NodeName
			}
			if items[i].NodeID != items[j].NodeID {
				return items[i].NodeID < items[j].NodeID
			}
			return items[i].Route < items[j].Route
		})
	}
	sortRoutes(resp.Subnets)
	sortRoutes(resp.Exits)
	sort.Slice(resp.Aliases, func(i, j int) bool {
		if resp.Aliases[i].Status != resp.Aliases[j].Status {
			return resp.Aliases[i].Status == "pending"
		}
		if resp.Aliases[i].NodeName != resp.Aliases[j].NodeName {
			return resp.Aliases[i].NodeName < resp.Aliases[j].NodeName
		}
		return resp.Aliases[i].Host < resp.Aliases[j].Host
	})

	sort.Slice(resp.Devices, func(i, j int) bool {
		// Pending devices first, then active, then disabled.
		rank := func(d deviceItem) int {
			if !d.Approved && !d.Disabled {
				return 0
			}
			if !d.Disabled {
				return 1
			}
			return 2
		}
		if rank(resp.Devices[i]) != rank(resp.Devices[j]) {
			return rank(resp.Devices[i]) < rank(resp.Devices[j])
		}
		if resp.Devices[i].Name != resp.Devices[j].Name {
			return resp.Devices[i].Name < resp.Devices[j].Name
		}
		return resp.Devices[i].ID < resp.Devices[j].ID
	})
	resp.Nodes = resp.Devices

	sort.Slice(resp.Services, func(i, j int) bool {
		if resp.Services[i].Approved != resp.Services[j].Approved {
			return !resp.Services[i].Approved
		}
		if resp.Services[i].NodeName != resp.Services[j].NodeName {
			return resp.Services[i].NodeName < resp.Services[j].NodeName
		}
		if resp.Services[i].Name != resp.Services[j].Name {
			return resp.Services[i].Name < resp.Services[j].Name
		}
		return resp.Services[i].ID < resp.Services[j].ID
	})

	if includeInvites {
		keys, kerr := h.coord.ListAuthKeys(ctx)
		if kerr != nil {
			var apiErr *coordclient.APIError
			if errors.As(kerr, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
				resp.InvitesSupported = false
			} else {
				return nil, kerr
			}
		} else {
			resp.InvitesSupported = true
			now := time.Now()
			for _, k := range keys {
				item := toInviteItem(k, now)
				if item.State == "usable" {
					resp.Summary.ActiveInvites++
				}
				resp.Invites = append(resp.Invites, item)
			}
			sort.Slice(resp.Invites, func(i, j int) bool {
				if (resp.Invites[i].State == "usable") != (resp.Invites[j].State == "usable") {
					return resp.Invites[i].State == "usable"
				}
				return resp.Invites[i].ID > resp.Invites[j].ID
			})
		}
	}

	return resp, nil
}

func toInviteItem(k coordclient.AuthKey, now time.Time) inviteItem {
	state := "usable"
	if k.ExpiresAtMS != 0 && !now.Before(time.UnixMilli(k.ExpiresAtMS)) {
		state = "expired"
	}
	if k.MaxUses > 0 && k.Uses >= k.MaxUses {
		state = "used_up"
	}
	if k.RevokedAtMS != 0 {
		state = "revoked"
	}
	tags := k.Tags
	if tags == nil {
		tags = []string{}
	}
	return inviteItem{
		ID:          k.ID,
		Prefix:      k.Prefix,
		Tags:        tags,
		MaxUses:     k.MaxUses,
		Uses:        k.Uses,
		ExpiresAtMS: k.ExpiresAtMS,
		RevokedAtMS: k.RevokedAtMS,
		CreatedAtMS: k.CreatedAtMS,
		Note:        k.Note,
		State:       state,
	}
}

func (h *handler) handleOverview(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireSession(w, r); !ok {
		return
	}
	resp, err := h.buildOverview(r.Context(), true)
	if err != nil {
		h.writeCoordError(w, "load overview", err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *handler) handleListRoutes(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireSession(w, r); !ok {
		return
	}
	resp, err := h.buildOverview(r.Context(), false)
	if err != nil {
		h.writeCoordError(w, "list routes", err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *handler) handleListInvites(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireSession(w, r); !ok {
		return
	}
	keys, err := h.coord.ListAuthKeys(r.Context())
	if err != nil {
		var apiErr *coordclient.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			writeJSON(w, http.StatusOK, map[string]any{"supported": false, "items": []inviteItem{}})
			return
		}
		h.writeCoordError(w, "list invites", err)
		return
	}
	now := time.Now()
	items := make([]inviteItem, 0, len(keys))
	for _, k := range keys {
		items = append(items, toInviteItem(k, now))
	}
	writeJSON(w, http.StatusOK, map[string]any{"supported": true, "items": items})
}

func (h *handler) requireWrite(w http.ResponseWriter, r *http.Request) bool {
	if !h.checkOrigin(r) {
		writeAPIError(w, http.StatusForbidden, "origin_rejected", "cross-origin write request rejected")
		return false
	}
	sess, _, ok := h.requireSession(w, r)
	if !ok {
		return false
	}
	if !checkCSRF(r, sess) {
		writeAPIError(w, http.StatusForbidden, "invalid_csrf", "missing or invalid CSRF token")
		return false
	}
	return true
}

func (h *handler) handleSetRouteApproval(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.requireWrite(w, r) {
			return
		}
		var body struct {
			NodeID int64  `json:"node_id"`
			Route  string `json:"route"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, "bad_request", "invalid route action payload")
			return
		}
		if body.NodeID <= 0 {
			writeAPIError(w, http.StatusBadRequest, "invalid_node_id", "node_id must be a positive integer")
			return
		}
		pfx, err := netip.ParsePrefix(strings.TrimSpace(body.Route))
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_route", "invalid CIDR prefix")
			return
		}
		pfx = pfx.Masked()

		var updated *coordclient.Node
		if approve {
			updated, err = h.coord.ApproveRoute(r.Context(), body.NodeID, pfx)
		} else {
			updated, err = h.coord.RevokeRoute(r.Context(), body.NodeID, pfx)
		}
		if err != nil {
			action := "approve route"
			if !approve {
				action = "revoke route"
			}
			h.writeCoordError(w, action, err)
			return
		}

		approved := false
		want := pfx.String()
		for _, rt := range updated.ApprovedRoutes {
			if canonicalRoute(rt) == want {
				approved = true
				break
			}
		}
		status := "pending"
		if approved {
			status = "approved"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"node_id":           updated.ID,
			"node_name":         updated.Name,
			"route":             want,
			"status":            status,
			"approved_routes":   updated.ApprovedRoutes,
			"advertised_routes": updated.AdvertisedRoutes,
		})
	}
}

func (h *handler) handleSetDeviceApproved(approved bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.requireWrite(w, r) {
			return
		}
		var body struct {
			NodeID int64 `json:"node_id"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil || body.NodeID <= 0 {
			writeAPIError(w, http.StatusBadRequest, "bad_request", "node_id must be a positive integer")
			return
		}
		updated, err := h.coord.SetNodeApproved(r.Context(), body.NodeID, approved)
		if err != nil {
			h.writeCoordError(w, "set device approval", err)
			return
		}
		writeJSON(w, http.StatusOK, updated)
	}
}

func (h *handler) handleSetDeviceDisabled(disabled, meshOnly bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.requireWrite(w, r) {
			return
		}
		var body struct {
			NodeID int64 `json:"node_id"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil || body.NodeID <= 0 {
			writeAPIError(w, http.StatusBadRequest, "bad_request", "node_id must be a positive integer")
			return
		}
		setDisabled := h.coord.SetNodeDisabled
		if meshOnly {
			setDisabled = h.coord.SetNodeMeshDisabled
		}
		updated, err := setDisabled(r.Context(), body.NodeID, disabled)
		if err != nil {
			h.writeCoordError(w, "set device disabled", err)
			return
		}
		writeJSON(w, http.StatusOK, updated)
	}
}

func (h *handler) handleSetServiceApproved(approved bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.requireWrite(w, r) {
			return
		}
		var body struct {
			ServiceID int64 `json:"service_id"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil || body.ServiceID <= 0 {
			writeAPIError(w, http.StatusBadRequest, "bad_request", "service_id must be a positive integer")
			return
		}
		updated, err := h.coord.SetServiceApproved(r.Context(), body.ServiceID, approved)
		if err != nil {
			h.writeCoordError(w, "set service approval", err)
			return
		}
		writeJSON(w, http.StatusOK, updated)
	}
}

func (h *handler) handleCreateInvite(w http.ResponseWriter, r *http.Request) {
	if !h.requireWrite(w, r) {
		return
	}
	var body coordclient.CreateAuthKeyRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "invalid invite payload")
		return
	}
	created, err := h.coord.CreateAuthKey(r.Context(), body)
	if err != nil {
		h.writeCoordError(w, "create invite", err)
		return
	}

	inviteURL := ""
	joinCmd := ""
	qrDataURL := ""
	if h.publicAddr != "" && created.Key != "" {
		if tlsInfo, terr := h.coord.GetListenerTLS(r.Context()); terr == nil {
			if u, ok := buildInviteURL(h.publicAddr, created.Key, tlsInfo); ok {
				inviteURL = u
				joinCmd = `calabi join "` + u + `"`
				if dataURL, qerr := encodeQRDataURL(u); qerr == nil {
					qrDataURL = dataURL
				} else {
					h.logger.Warn("generate invite QR failed", "err", qerr)
				}
			}
		}
	}

	item := toInviteItem(*created, time.Now())
	writeJSON(w, http.StatusCreated, map[string]any{
		"invite":      item,
		"key":         created.Key,
		"invite_url":  inviteURL,
		"join_cmd":    joinCmd,
		"qr_data_url": qrDataURL,
	})
}

func buildInviteURL(serverAddr, key string, tlsInfo coordclient.ListenerTLS) (string, bool) {
	serverAddr = strings.TrimSpace(serverAddr)
	if serverAddr == "" || key == "" {
		return "", false
	}
	// Never silently emit a plaintext join link carrying a secret key.
	if strings.EqualFold(tlsInfo.Mode, "off") {
		return "", false
	}
	q := url.Values{}
	q.Set("v", "1")
	q.Set("s", serverAddr)
	q.Set("k", key)
	if strings.EqualFold(tlsInfo.Mode, "self-signed") {
		if strings.TrimSpace(tlsInfo.Pin) == "" {
			return "", false
		}
		q.Set("fp", strings.TrimSpace(tlsInfo.Pin))
	}
	return "calabi://join?" + q.Encode(), true
}

func (h *handler) handleRevokeInvite(w http.ResponseWriter, r *http.Request) {
	if !h.requireWrite(w, r) {
		return
	}
	var body struct {
		KeyID int64 `json:"key_id"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.KeyID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "key_id must be a positive integer")
		return
	}
	if err := h.coord.RevokeAuthKey(r.Context(), body.KeyID); err != nil {
		h.writeCoordError(w, "revoke invite", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "key_id": body.KeyID})
}

func (h *handler) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	if !h.requireWrite(w, r) {
		return
	}
	var body struct {
		RequireDeviceApproval *bool `json:"require_device_approval"`
		AutoApproveRoutes     *bool `json:"auto_approve_routes"`
		ConnRecordsDisabled   *bool `json:"conn_records_disabled"`
		AliasAddrBudget       *int  `json:"alias_addr_budget"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "invalid settings payload")
		return
	}
	if body.RequireDeviceApproval == nil && body.AutoApproveRoutes == nil && body.ConnRecordsDisabled == nil && body.AliasAddrBudget == nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "at least one policy setting must be provided")
		return
	}
	if body.AliasAddrBudget != nil && (*body.AliasAddrBudget < 0 || *body.AliasAddrBudget > 1<<20) {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "alias_addr_budget out of range")
		return
	}
	current, err := h.coord.GetSettings(r.Context())
	if err != nil {
		h.writeCoordError(w, "read settings", err)
		return
	}
	if body.RequireDeviceApproval != nil {
		current.RequireDeviceApproval = *body.RequireDeviceApproval
	}
	if body.AutoApproveRoutes != nil {
		current.AutoApproveRoutes = *body.AutoApproveRoutes
	}
	if body.ConnRecordsDisabled != nil {
		current.ConnRecordsDisabled = *body.ConnRecordsDisabled
	}
	if body.AliasAddrBudget != nil {
		current.AliasAddrBudget = *body.AliasAddrBudget
	}
	updated, err := h.coord.UpdateSettings(r.Context(), current)
	if err != nil {
		h.writeCoordError(w, "update settings", err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (h *handler) writeCoordError(w http.ResponseWriter, op string, err error) {
	var apiErr *coordclient.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusBadRequest:
			code := "bad_request"
			if strings.Contains(strings.ToLower(apiErr.Body), "not advertised") {
				code = "route_not_advertised"
			}
			writeAPIError(w, http.StatusBadRequest, code, apiErr.Body)
			return
		case http.StatusNotFound:
			writeAPIError(w, http.StatusNotFound, "not_found", apiErr.Body)
			return
		case http.StatusConflict:
			writeAPIError(w, http.StatusConflict, "conflict", apiErr.Body)
			return
		case http.StatusNotImplemented:
			writeAPIError(w, http.StatusNotImplemented, "not_supported", apiErr.Body)
			return
		case http.StatusUnauthorized, http.StatusForbidden:
			// Never forward coordinator auth failures as HTTP 401 to the browser,
			// which would falsely sign the admin out of Calabi Manager.
			h.logger.Error("coordinator admin API rejected manager token", "op", op, "status", apiErr.StatusCode)
			writeAPIError(w, http.StatusBadGateway, "coord_auth_failed", "coordinator admin API authentication failed; verify manager token configuration")
			return
		default:
			h.logger.Error("coordinator admin API error", "op", op, "status", apiErr.StatusCode, "body", apiErr.Body)
			writeAPIError(w, http.StatusBadGateway, "coord_error", "coordinator admin API returned an error")
			return
		}
	}
	h.logger.Error("coordinator request failed", "op", op, "err", err)
	writeAPIError(w, http.StatusBadGateway, "coord_unavailable", "unable to reach coordinator admin API")
}

func (h *handler) currentSession(r *http.Request) (auth.Session, bool) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return auth.Session{}, false
	}
	sess, err := h.auth.LookupSession(c.Value)
	if err != nil {
		return auth.Session{}, false
	}
	return sess, true
}

func (h *handler) requireSession(w http.ResponseWriter, r *http.Request) (auth.Session, string, bool) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "sign in required")
		return auth.Session{}, "", false
	}
	sess, err := h.auth.LookupSession(c.Value)
	if err != nil {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "session expired or invalid")
		return auth.Session{}, "", false
	}
	return sess, c.Value, true
}

func (h *handler) sessionCookie(r *http.Request, value string, maxAge int) *http.Cookie {
	secure := h.cookieSecure || r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
	return &http.Cookie{
		Name:     sessionCookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	}
}

func (h *handler) checkOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		origin = strings.TrimSpace(r.Header.Get("Referer"))
	}
	norm, ok := normalizeOrigin(origin)
	if !ok {
		return false
	}
	if h.allowedOrigins[norm] {
		return true
	}
	u, err := url.Parse(norm)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, strings.TrimSpace(r.Host))
}

func normalizeOrigin(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "null") {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return "", false
	}
	return scheme + "://" + strings.ToLower(u.Host), true
}

func checkCSRF(r *http.Request, sess auth.Session) bool {
	got := strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
	if got == "" || sess.CSRFToken == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(sess.CSRFToken)) == 1
}

func clientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func canonicalRoute(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if p, err := netip.ParsePrefix(raw); err == nil {
		return p.Masked().String()
	}
	return raw
}

func isExitCIDR(raw string) bool {
	p, err := netip.ParsePrefix(raw)
	return err == nil && p.Bits() == 0
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeAPIError(w http.ResponseWriter, code int, errCode, message string) {
	writeJSON(w, code, map[string]any{
		"code":  errCode,
		"error": message,
	})
}
