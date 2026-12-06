package adminhttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/calabinet/calabi/apps/calabi-coord/internal/core"
)

// tunnelView is the admin JSON shape for one self-hosted endpoint reported by a
// mesh device.
type tunnelView struct {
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

// edgeAccessView reports one self-hosted edge address that devices dial to
// serve endpoints.
type edgeAccessView struct {
	Addr  string `json:"addr"`
	Pin   string `json:"pin,omitempty"`
	Trust string `json:"trust"` // "pinned" | "system"
}

type trafficDayView struct {
	Start string `json:"start"`
	Bytes int64  `json:"bytes"`
}

type trafficUsageView struct {
	Unavailable      string           `json:"unavailable,omitempty"`
	RelayNotRecorded bool             `json:"relay_not_recorded"`
	MonthFrom        string           `json:"month_from,omitempty"`
	MonthTo          string           `json:"month_to,omitempty"`
	MonthTunnel      int64            `json:"month_tunnel"`
	MonthRelay       int64            `json:"month_relay"`
	Days             []trafficDayView `json:"days"`
}

func (h *handler) listTunnels(w http.ResponseWriter, r *http.Request) {
	meshnet, ok := meshnetFromPath(w, r)
	if !ok {
		return
	}
	supported := h.coord.Tunnels != nil
	tunnels := make([]tunnelView, 0)
	if supported {
		rows, err := h.coord.MeshnetTunnels(r.Context(), meshnet, time.Now())
		if err != nil {
			http.Error(w, "list tunnels: "+err.Error(), http.StatusInternalServerError)
			return
		}
		tunnels = make([]tunnelView, 0, len(rows))
		for _, tn := range rows {
			v := tunnelView{
				ID:         tn.ID,
				NodeID:     tn.NodeID,
				NodeName:   tn.NodeName,
				NodeOnline: tn.NodeOnline,
				Name:       tn.Name,
				Type:       tn.Type,
				PublicAddr: tn.PublicAddr,
				LocalAddr:  tn.LocalAddr,
				Status:     tn.Status,
				Traffic30d: tn.Traffic30d,
			}
			if !tn.FirstSeen.IsZero() {
				v.FirstSeen = tn.FirstSeen.UTC().Format(time.RFC3339)
			}
			if !tn.ReportedAt.IsZero() {
				v.ReportedAt = tn.ReportedAt.UTC().Format(time.RFC3339)
			}
			tunnels = append(tunnels, v)
		}
	}
	edges := make([]edgeAccessView, 0)
	if h.coord.Edges != nil {
		for _, e := range h.coord.Edges.Edges() {
			trust := "system"
			if e.Pin != "" {
				trust = "pinned"
			}
			edges = append(edges, edgeAccessView{
				Addr:  e.Addr,
				Pin:   e.Pin,
				Trust: trust,
			})
		}
	}
	settings, err := h.coord.EndpointSettings(r.Context())
	if err != nil {
		http.Error(w, "endpoint settings: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"supported":     supported,
		"has_grant_key": h.coord.RelayGrantPublicKey() != nil,
		"edges":         edges,
		"tunnels":       tunnels,
		"settings":      settings,
	})
}

func (h *handler) putEndpointSettings(w http.ResponseWriter, r *http.Request) {
	if _, ok := meshnetFromPath(w, r); !ok {
		return
	}
	if h.coord.Tunnels == nil {
		http.Error(w, "self-hosted endpoints not enabled", http.StatusNotImplemented)
		return
	}
	var body core.EndpointSettings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&body); err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	saved, err := h.coord.SaveEndpointSettings(r.Context(), body)
	if err != nil {
		http.Error(w, "save endpoint settings: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (h *handler) setNodeEndpointsEnabled(enabled bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		meshnet, ok := meshnetFromPath(w, r)
		if !ok {
			return
		}
		if h.coord.Tunnels == nil {
			http.Error(w, "self-hosted endpoints not enabled", http.StatusNotImplemented)
			return
		}
		nodeID, err := strconv.ParseInt(r.PathValue("nodeID"), 10, 64)
		if err != nil || nodeID <= 0 {
			http.Error(w, "bad node id", http.StatusBadRequest)
			return
		}
		saved, err := h.coord.SetNodeEndpointsEnabled(r.Context(), meshnet, nodeID, enabled)
		if errors.Is(err, core.ErrNodeNotFound) {
			http.Error(w, "node not found", http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, "update device endpoints: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, saved)
	}
}

func (h *handler) deleteTunnel(w http.ResponseWriter, r *http.Request) {
	meshnet, ok := meshnetFromPath(w, r)
	if !ok {
		return
	}
	if h.coord.Tunnels == nil {
		http.Error(w, "self-hosted endpoints not enabled", http.StatusNotImplemented)
		return
	}
	var body struct {
		NodeID int64  `json:"node_id"`
		Name   string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024)).Decode(&body); err != nil || body.NodeID <= 0 || strings.TrimSpace(body.Name) == "" {
		http.Error(w, "node_id and name are required", http.StatusBadRequest)
		return
	}
	if err := h.coord.DeleteTunnel(r.Context(), meshnet, body.NodeID, body.Name); err != nil {
		http.Error(w, "delete tunnel: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *handler) purgeOfflineTunnels(w http.ResponseWriter, r *http.Request) {
	meshnet, ok := meshnetFromPath(w, r)
	if !ok {
		return
	}
	if h.coord.Tunnels == nil {
		http.Error(w, "self-hosted endpoints not enabled", http.StatusNotImplemented)
		return
	}
	removed, err := h.coord.PurgeOfflineTunnels(r.Context(), meshnet, time.Now())
	if err != nil {
		http.Error(w, "purge offline tunnels: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": removed})
}

func (h *handler) getTrafficUsage(w http.ResponseWriter, r *http.Request) {
	meshnet, ok := meshnetFromPath(w, r)
	if !ok {
		return
	}
	days := 30
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			days = n
		}
	}
	loc := resolveViewerLocation(r.URL.Query().Get("tz"), r.URL.Query().Get("offset_min"))
	u, err := h.coord.Usage(r.Context(), meshnet, loc, days, time.Now())
	if err != nil {
		http.Error(w, "traffic usage: "+err.Error(), http.StatusInternalServerError)
		return
	}
	out := trafficUsageView{
		Unavailable:      u.Unavailable,
		RelayNotRecorded: u.RelayNotRecorded,
		MonthTunnel:      u.MonthTunnel,
		MonthRelay:       u.MonthRelay,
		Days:             make([]trafficDayView, 0, len(u.Days)),
	}
	if !u.MonthFrom.IsZero() {
		out.MonthFrom = u.MonthFrom.Format(time.RFC3339)
	}
	if !u.MonthTo.IsZero() {
		out.MonthTo = u.MonthTo.Format(time.RFC3339)
	}
	for _, d := range u.Days {
		out.Days = append(out.Days, trafficDayView{
			Start: d.Start.Format(time.RFC3339),
			Bytes: d.Bytes,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func resolveViewerLocation(tz, offsetMin string) *time.Location {
	if tz = strings.TrimSpace(tz); tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	if offsetMin = strings.TrimSpace(offsetMin); offsetMin != "" {
		if mins, err := strconv.Atoi(offsetMin); err == nil && mins >= -14*60 && mins <= 14*60 {
			return time.FixedZone("UTC", mins*60)
		}
	}
	return time.UTC
}
