package mobile

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/mesh"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

const externalAuthorityTTL = 30 * time.Second

// meshAuthoritySnapshot is a compact, process-boundary projection of the live
// mesh engine's peer authorization state. On iOS, the PacketTunnel extension
// exports it via GET /v1/mesh/authority and the main app imports it via
// PUT /v1/mesh/authority so heavy features (RDP, file transfer) stay in the
// main app process without exceeding the extension's ~50 MiB memory limit.
type meshAuthoritySnapshot struct {
	SessionID      string              `json:"session_id"`
	Context        string              `json:"context"`
	State          string              `json:"state"`
	Registered     bool                `json:"registered"`
	MembershipOK   bool                `json:"membership_ready"`
	Overlay        string              `json:"overlay"`
	FileRelayLimit uint32              `json:"file_relay_limit,omitempty"`
	Peers          []meshAuthorityPeer `json:"peers"`
}

type meshAuthorityPeer struct {
	NodeKey               string   `json:"node_key"`
	Name                  string   `json:"name"`
	OS                    string   `json:"os"`
	Overlay               string   `json:"overlay"`
	SameOwner             bool     `json:"same_owner"`
	RDPPin                string   `json:"rdp_pin,omitempty"`
	RemoteLoginToPeer     []uint16 `json:"remote_login_to_peer,omitempty"`
	Path                  string   `json:"path,omitempty"`
	FileTransferPort      uint16   `json:"file_transfer_port,omitempty"`
	FileTransferReceiving bool     `json:"file_transfer_receiving,omitempty"`
}

type externalAuthorityStore struct {
	mu        sync.Mutex
	snap      *meshAuthoritySnapshot
	updatedAt time.Time
}

func (s *externalAuthorityStore) set(snap *meshAuthoritySnapshot, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if snap == nil || snap.State == stateStopped || snap.SessionID == "" {
		s.snap = nil
		s.updatedAt = time.Time{}
		return
	}
	cp := *snap
	cp.Peers = append([]meshAuthorityPeer(nil), snap.Peers...)
	s.snap = &cp
	s.updatedAt = now
}

func (s *externalAuthorityStore) get(now time.Time) *meshAuthoritySnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.snap == nil || now.Sub(s.updatedAt) > externalAuthorityTTL {
		return nil
	}
	cp := *s.snap
	cp.Peers = append([]meshAuthorityPeer(nil), s.snap.Peers...)
	return &cp
}

func (c *Core) exportMeshAuthority() meshAuthoritySnapshot {
	e := c.currentEngine()
	if e == nil {
		return meshAuthoritySnapshot{State: stateStopped, Peers: []meshAuthorityPeer{}}
	}
	e.mu.Lock()
	ctrl, dp, st := e.ctrl, e.dp, e.state
	e.mu.Unlock()

	out := meshAuthoritySnapshot{
		SessionID: e.sessionID,
		Context:   c.fileContext(),
		State:     st,
		Peers:     []meshAuthorityPeer{},
	}
	if dp != nil {
		snap := dp.Snapshot()
		out.Overlay = snap.Overlay
		pathByKey := make(map[string]string, len(snap.Peers))
		for _, p := range snap.Peers {
			pathByKey[p.PublicKey] = p.Path
		}
		if ctrl != nil {
			out.Registered = ctrl.Registered()
			out.MembershipOK = ctrl.MembershipReady()
			out.FileRelayLimit = ctrl.FileRelayLimit()
			for _, p := range ctrl.FileMembers() {
				out.Peers = append(out.Peers, meshAuthorityPeer{
					NodeKey:               p.NodeKey.String(),
					Name:                  p.Name,
					OS:                    p.OS,
					Overlay:               p.Overlay.String(),
					SameOwner:             p.SameOwner,
					RDPPin:                p.RDPPin,
					RemoteLoginToPeer:     append([]uint16(nil), p.RemoteLoginToPeer...),
					Path:                  pathByKey[p.NodeKey.String()],
					FileTransferPort:      uint16(p.FileTransfer.Port),
					FileTransferReceiving: p.FileTransfer.Receiving,
				})
			}
		}
	}
	return out
}

func (c *Core) handleGetMeshAuthority(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, c.exportMeshAuthority())
}

func (c *Core) handlePutMeshAuthority(w http.ResponseWriter, r *http.Request) {
	if c.cfg.ExtensionOnly {
		writeError(w, http.StatusForbidden, "extension owns the live engine")
		return
	}
	var snap meshAuthoritySnapshot
	if err := json.NewDecoder(io.LimitReader(r.Body, 512*1024)).Decode(&snap); err != nil {
		writeError(w, http.StatusBadRequest, "invalid authority snapshot")
		return
	}
	c.extAuth.set(&snap, time.Now())
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *meshAuthoritySnapshot) toMeshPeers() []mesh.Peer {
	out := make([]mesh.Peer, 0, len(s.Peers))
	for _, p := range s.Peers {
		nk, err := meshproto.ParseNodeKey(p.NodeKey)
		if err != nil {
			continue
		}
		ip, err := netip.ParseAddr(p.Overlay)
		if err != nil {
			continue
		}
		out = append(out, mesh.Peer{
			NodeKey:           nk,
			Name:              p.Name,
			OS:                p.OS,
			Overlay:           ip,
			SameOwner:         p.SameOwner,
			RDPPin:            p.RDPPin,
			RemoteLoginToPeer: append([]uint16(nil), p.RemoteLoginToPeer...),
		})
	}
	return out
}

func (c *Core) externalRDPPeers() (string, string, string, []mesh.Peer, error) {
	snap := c.extAuth.get(time.Now())
	if snap == nil || snap.Context == "" {
		return "", "", "", nil, errors.New("connect to the mesh first")
	}
	if snap.State != stateConnected || !snap.Registered || !snap.MembershipOK {
		if snap.State == stateConnecting || snap.State == stateRetrying || snap.State == stateConnected {
			return "", "", "", nil, errRDPMeshRecovering
		}
		return "", "", "", nil, errors.New("mesh identity is unavailable")
	}
	ip, err := netip.ParseAddr(snap.Overlay)
	if err != nil || !ip.Is4() {
		return "", "", "", nil, errors.New("mesh address is unavailable")
	}
	return snap.SessionID, snap.Context, snap.Overlay, snap.toMeshPeers(), nil
}
