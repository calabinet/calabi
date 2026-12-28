package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"github.com/calabinet/calabi/apps/calabi-manager/internal/auth"
	"github.com/calabinet/calabi/apps/calabi-manager/internal/coordclient"
)

func (h *handler) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	if !h.checkOrigin(r) {
		writeAPIError(w, http.StatusForbidden, "origin_rejected", "cross-origin write request rejected")
		return
	}
	sess, _, ok := h.requireSession(w, r)
	if !ok {
		return
	}
	if !checkCSRF(r, sess) {
		writeAPIError(w, http.StatusForbidden, "invalid_csrf", "missing or invalid CSRF token")
		return
	}
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "invalid password payload")
		return
	}
	rawToken, newSess, err := h.auth.ChangePassword(body.CurrentPassword, body.NewPassword)
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrInvalidCredentials):
			writeAPIError(w, http.StatusForbidden, "invalid_password", "current password is incorrect")
		case errors.Is(err, auth.ErrPasswordTooShort):
			writeAPIError(w, http.StatusBadRequest, "password_too_short", err.Error())
		default:
			h.logger.Error("change password failed", "err", err)
			writeAPIError(w, http.StatusInternalServerError, "password_change_failed", "failed to update password")
		}
		return
	}
	http.SetCookie(w, h.sessionCookie(r, rawToken, int(h.sessionTTL.Seconds())))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"csrf_token": newSess.CSRFToken,
	})
}

func (h *handler) handleRevokeOtherSessions(w http.ResponseWriter, r *http.Request) {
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
	revoked, err := h.auth.RevokeOtherSessions(rawToken)
	if err != nil {
		h.logger.Error("revoke other sessions failed", "err", err)
		writeAPIError(w, http.StatusInternalServerError, "revoke_sessions_failed", "failed to revoke other sessions")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"revoked":         revoked,
		"active_sessions": 1,
	})
}

func (h *handler) handleSetAliasHostApproval(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.requireWrite(w, r) {
			return
		}
		var body struct {
			NodeID int64  `json:"node_id"`
			Host   string `json:"host"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, "bad_request", "invalid JSON payload")
			return
		}
		if body.NodeID <= 0 {
			writeAPIError(w, http.StatusBadRequest, "bad_request", "node_id must be a positive integer")
			return
		}
		pfx, ok := parseHostPrefix(body.Host)
		if !ok {
			writeAPIError(w, http.StatusBadRequest, "invalid_host", "host must be an IPv4 address or /32 CIDR")
			return
		}
		var (
			updated *coordclient.Node
			err     error
		)
		if approve {
			updated, err = h.coord.ApproveAliasHost(r.Context(), body.NodeID, pfx)
		} else {
			updated, err = h.coord.RevokeAliasHost(r.Context(), body.NodeID, pfx)
		}
		if err != nil {
			h.writeCoordError(w, "set alias host approval", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                   true,
			"node_id":              updated.ID,
			"approved_alias_hosts": updated.ApprovedAliasHosts,
			"route_aliases":        updated.RouteAliases,
		})
	}
}

func (h *handler) handleRenameDevice(w http.ResponseWriter, r *http.Request) {
	if !h.requireWrite(w, r) {
		return
	}
	var body struct {
		NodeID int64  `json:"node_id"`
		Name   string `json:"name"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.NodeID <= 0 || strings.TrimSpace(body.Name) == "" {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "node_id and name are required")
		return
	}
	updated, err := h.coord.RenameNode(r.Context(), body.NodeID, body.Name)
	if err != nil {
		h.writeCoordError(w, "rename device", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"node_id": updated.ID,
		"name":    updated.Name,
	})
}

func (h *handler) handleSetDeviceTags(w http.ResponseWriter, r *http.Request) {
	if !h.requireWrite(w, r) {
		return
	}
	var body struct {
		NodeID int64    `json:"node_id"`
		Tags   []string `json:"tags"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.NodeID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "node_id must be a positive integer")
		return
	}
	clean := make([]string, 0, len(body.Tags))
	for _, tag := range body.Tags {
		tag = strings.TrimSpace(tag)
		if tag != "" {
			clean = append(clean, tag)
		}
	}
	updated, err := h.coord.SetNodeTags(r.Context(), body.NodeID, clean)
	if err != nil {
		h.writeCoordError(w, "set device tags", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"node_id": updated.ID,
		"tags":    updated.Tags,
	})
}

func (h *handler) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	if !h.requireWrite(w, r) {
		return
	}
	var body struct {
		NodeID       int64 `json:"node_id"`
		ReleaseNames bool  `json:"release_names"`
		RevokeKey    bool  `json:"revoke_key"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.NodeID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "node_id must be a positive integer")
		return
	}
	var err error
	if body.ReleaseNames || body.RevokeKey {
		err = h.coord.RemoveNode(r.Context(), body.NodeID, body.ReleaseNames, body.RevokeKey)
	} else {
		err = h.coord.DeleteNode(r.Context(), body.NodeID)
	}
	if err != nil {
		h.writeCoordError(w, "delete device", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"node_id": body.NodeID,
	})
}

// handleListEndpointNames is which device each public address belongs to.
// supported is false when the coordinator cannot say: it is older, or has no
// database.
func (h *handler) handleListEndpointNames(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireSession(w, r); !ok {
		return
	}
	list, err := h.coord.ListEndpointNames(r.Context())
	var apiErr *coordclient.APIError
	if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusNotFound || apiErr.StatusCode == http.StatusNotImplemented) {
		writeJSON(w, http.StatusOK, map[string]any{"supported": false, "names": []any{}})
		return
	}
	if err != nil {
		h.writeCoordError(w, "list endpoint addresses", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"supported": true, "enforced": list.Enforced, "enforced_by": list.EnforcedBy, "names": list.Names})
}

func (h *handler) handleEndpointNameAction(w http.ResponseWriter, r *http.Request) {
	if !h.requireWrite(w, r) {
		return
	}
	var body coordclient.EndpointNameAction
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.Action == "" {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "action is required")
		return
	}
	if err := h.coord.DecideEndpointName(r.Context(), body); err != nil {
		var apiErr *coordclient.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict {
			switch {
			case strings.Contains(apiErr.Body, "has changed since"):
				writeAPIError(w, http.StatusConflict, "name_changed", apiErr.Body)
				return
			case strings.Contains(apiErr.Body, "no edge is asking"):
				writeAPIError(w, http.StatusConflict, "no_edge_asks", apiErr.Body)
				return
			}
		}
		h.writeCoordError(w, "decide endpoint address", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *handler) handleCreateService(w http.ResponseWriter, r *http.Request) {
	if !h.requireWrite(w, r) {
		return
	}
	var body coordclient.CreateServiceRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.NodeID <= 0 || strings.TrimSpace(body.Name) == "" || body.Port <= 0 || body.Port > 65535 {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "node_id, name, proto, and valid port are required")
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	body.Proto = strings.ToLower(strings.TrimSpace(body.Proto))
	body.Target = strings.TrimSpace(body.Target)
	body.Note = strings.TrimSpace(body.Note)
	created, err := h.coord.CreateService(r.Context(), body)
	if err != nil {
		h.writeCoordError(w, "create service", err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (h *handler) handleDeleteService(w http.ResponseWriter, r *http.Request) {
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
	if err := h.coord.DeleteService(r.Context(), body.ServiceID); err != nil {
		h.writeCoordError(w, "delete service", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "service_id": body.ServiceID})
}

func (h *handler) handleListTunnels(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireSession(w, r); !ok {
		return
	}
	list, err := h.coord.ListTunnels(r.Context())
	if err != nil {
		var apiErr *coordclient.APIError
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusNotFound || apiErr.StatusCode == http.StatusNotImplemented) {
			writeJSON(w, http.StatusOK, map[string]any{
				"supported":     false,
				"has_grant_key": false,
				"edges":         []coordclient.EdgeEndpoint{},
				"tunnels":       []coordclient.TunnelItem{},
				"settings": coordclient.EndpointSettings{
					Enabled:         true,
					DisabledNodeIDs: []int64{},
				},
			})
			return
		}
		h.writeCoordError(w, "list tunnels", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (h *handler) handleUpdateEndpointSettings(w http.ResponseWriter, r *http.Request) {
	if !h.requireWrite(w, r) {
		return
	}
	var body coordclient.EndpointSettings
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "invalid endpoint settings payload")
		return
	}
	if body.MaxTunnelsPerNode < 0 || body.MaxTunnelsPerNode > 256 {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "max_tunnels_per_node must be between 0 and 256")
		return
	}
	saved, err := h.coord.UpdateEndpointSettings(r.Context(), body)
	if err != nil {
		h.writeCoordError(w, "update endpoint settings", err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (h *handler) handleSetDeviceEndpointsEnabled(enabled bool) http.HandlerFunc {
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
		saved, err := h.coord.SetNodeEndpointsEnabled(r.Context(), body.NodeID, enabled)
		if err != nil {
			h.writeCoordError(w, "set device endpoints enabled", err)
			return
		}
		writeJSON(w, http.StatusOK, saved)
	}
}

func (h *handler) handleDeleteTunnel(w http.ResponseWriter, r *http.Request) {
	if !h.requireWrite(w, r) {
		return
	}
	var body struct {
		NodeID int64  `json:"node_id"`
		Name   string `json:"name"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.NodeID <= 0 || strings.TrimSpace(body.Name) == "" {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "node_id and name are required")
		return
	}
	if err := h.coord.DeleteTunnel(r.Context(), body.NodeID, body.Name); err != nil {
		h.writeCoordError(w, "delete tunnel", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *handler) handlePurgeOfflineTunnels(w http.ResponseWriter, r *http.Request) {
	if !h.requireWrite(w, r) {
		return
	}
	removed, err := h.coord.PurgeOfflineTunnels(r.Context())
	if err != nil {
		h.writeCoordError(w, "purge offline tunnels", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": removed})
}

func (h *handler) handleTrafficUsage(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireSession(w, r); !ok {
		return
	}
	days := 30
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 31 {
			days = n
		}
	}
	tz := strings.TrimSpace(r.URL.Query().Get("tz"))
	offsetMin := strings.TrimSpace(r.URL.Query().Get("offset_min"))
	usage, err := h.coord.GetTrafficUsage(r.Context(), tz, offsetMin, days)
	if err != nil {
		var apiErr *coordclient.APIError
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusNotFound || apiErr.StatusCode == http.StatusNotImplemented) {
			writeJSON(w, http.StatusOK, coordclient.TrafficUsage{
				Unavailable: "unsupported",
				Days:        []coordclient.TrafficDay{},
			})
			return
		}
		h.writeCoordError(w, "read traffic usage", err)
		return
	}
	writeJSON(w, http.StatusOK, usage)
}

func parseHostPrefix(raw string) (netip.Prefix, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return netip.Prefix{}, false
	}
	if strings.Contains(raw, "/") {
		p, err := netip.ParsePrefix(raw)
		if err != nil || !p.IsValid() || !p.Addr().Is4() || p.Bits() != 32 {
			return netip.Prefix{}, false
		}
		return p.Masked(), true
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil || !addr.Is4() {
		return netip.Prefix{}, false
	}
	return netip.PrefixFrom(addr, 32), true
}

func hostCoveredByApprovedSubnets(host netip.Prefix, approvedSubnets []netip.Prefix) bool {
	if !host.IsValid() || !host.Addr().Is4() || host.Bits() != 32 {
		return false
	}
	for _, sub := range approvedSubnets {
		if sub.Addr().Is4() && sub.Bits() > 0 && sub.Contains(host.Addr()) {
			return true
		}
	}
	return false
}
