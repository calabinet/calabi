package mobile

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/mesh"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// Local in-process capabilities only. No Windows credentials cross Core.Call.
var errRDPMeshRecovering = errors.New("mesh_reconnecting")

// Verified tickets remain valid across phone background / Doze pauses; live
// engine, context, peer membership, overlay IP, port and certificate pin are
// still checked on every verify call, and disconnect/close revokes immediately.
const rdpVerifiedTicketTTL = 24 * time.Hour

type rdpTarget struct {
	Key       string   `json:"device_key"`
	Name      string   `json:"name"`
	Overlay   string   `json:"overlay"`
	Available bool     `json:"available"`
	Reason    string   `json:"reason,omitempty"`
	Ports     []uint16 `json:"login_ports,omitempty"`
}

type rdpTicket struct {
	engine                         *engine
	sessionID                      string
	context, key, local, peer, pin string
	expires                        time.Time
	port                           int
	ports                          []uint16
	copy                           *rdpCopyLease
}

func (t rdpTicket) permitsPort(port int) bool {
	return port > 0 && port <= 65535 && (len(t.ports) == 0 || slices.Contains(t.ports, uint16(port)))
}

func (c *Core) rdpPeers() (*engine, string, string, string, []mesh.Peer, error) {
	e := c.currentEngine()
	if e == nil {
		sessionID, ctxKey, local, peers, err := c.externalRDPPeers()
		return nil, sessionID, ctxKey, local, peers, err
	}
	if c.fileContext() == "" {
		return nil, "", "", "", nil, errors.New("connect to the mesh first")
	}
	e.mu.Lock()
	ctrl, dp, state := e.ctrl, e.dp, e.state
	e.mu.Unlock()
	if state != stateConnected || ctrl == nil || dp == nil || !ctrl.Registered() || !ctrl.MembershipReady() {
		if state == stateConnecting || state == stateRetrying || state == stateConnected {
			return nil, "", "", "", nil, errRDPMeshRecovering
		}
		return nil, "", "", "", nil, errors.New("mesh identity is unavailable")
	}
	local := dp.Snapshot().Overlay
	ip, err := netip.ParseAddr(local)
	if err != nil || !ip.Is4() {
		return nil, "", "", "", nil, errors.New("mesh address is unavailable")
	}
	return e, e.sessionID, c.fileContext(), local, ctrl.FileMembers(), nil
}

func rdpReason(p mesh.Peer) string {
	if !p.SameOwner && len(p.RemoteLoginToPeer) == 0 {
		return "same_owner_required"
	}
	if p.OS != "windows" {
		return "windows_required"
	}
	if !p.Overlay.Is4() || p.NodeKey == (meshproto.NodeKey{}) {
		return "identity_unavailable"
	}
	pin, err := hex.DecodeString(p.RDPPin)
	if err != nil || len(pin) != 32 {
		return "certificate_unavailable"
	}
	return ""
}

func (c *Core) resolveRDP(key string) (rdpTicket, error) {
	e, sessionID, ctxKey, local, peers, err := c.rdpPeers()
	if err != nil {
		return rdpTicket{}, err
	}
	for _, p := range peers {
		if p.NodeKey.String() != key {
			continue
		}
		if reason := rdpReason(p); reason != "" {
			return rdpTicket{}, errors.New(reason)
		}
		return rdpTicket{engine: e, sessionID: sessionID, context: ctxKey, key: key, local: local, peer: p.Overlay.String(), pin: strings.ToLower(p.RDPPin), ports: p.RemoteLoginToPeer}, nil
	}
	return rdpTicket{}, errors.New("device_not_available")
}

func (c *Core) handleRDPTargets(w http.ResponseWriter, r *http.Request) {
	_, _, _, _, peers, err := c.rdpPeers()
	items := []rdpTarget{}
	if err == nil {
		for _, p := range peers {
			if p.OS != "windows" {
				continue
			}
			reason := rdpReason(p)
			items = append(items, rdpTarget{p.NodeKey.String(), p.Name, p.Overlay.String(), reason == "", reason, p.RemoteLoginToPeer})
		}
	}
	writeJSON(w, 200, map[string]any{"available": err == nil, "items": items})
}

func decodeRDP(r *http.Request, out any) error {
	d := json.NewDecoder(io.LimitReader(r.Body, 4096))
	d.DisallowUnknownFields() // Windows passwords, arbitrary hosts and trust overrides are forbidden.
	if err := d.Decode(out); err != nil {
		return err
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return errors.New("unexpected request data")
	}
	return nil
}

// Only the user-selected Office target is queried. Listing devices, looking
// up credentials and verifying existing sessions never contact the peer.
func (c *Core) handleRDPSwitch(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Key  string `json:"device_key"`
		Port uint16 `json:"port"`
	}
	if decodeRDP(r, &in) != nil || in.Key == "" || in.Port == 0 {
		writeError(w, 400, "invalid RDP request")
		return
	}
	disabled := false
	e, _, scope, _, peers, err := c.rdpPeers()
	if err == nil && e != nil {
		for _, p := range peers {
			if p.NodeKey.String() != in.Key {
				continue
			}
			reason := rdpReason(p)
			if reason != "" && reason != "certificate_unavailable" {
				break
			}
			if !p.SameOwner && !slices.Contains(p.RemoteLoginToPeer, in.Port) {
				break
			}
			e.mu.Lock()
			ctrl := e.ctrl
			e.mu.Unlock()
			if ctrl != nil && c.currentEngine() == e && c.fileContext() == scope {
				disabled = ctrl.RDPDisabled(r.Context(), p.NodeKey, in.Port)
			}
			break
		}
	}
	writeJSON(w, 200, map[string]bool{"disabled": disabled})
}

func (c *Core) handleRDPPrepare(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Key       string `json:"device_key"`
		Port      *int   `json:"port"`
		CopyFiles bool   `json:"copy_files"`
	}
	if err := decodeRDP(r, &in); err != nil {
		writeError(w, 400, "invalid RDP request")
		return
	}
	port := 3389
	if in.Port != nil {
		port = *in.Port
	}
	if port < 1 || port > 65535 {
		writeError(w, 400, "invalid RDP port")
		return
	}
	ticket, err := c.resolveRDP(in.Key)
	if err != nil {
		writeError(w, 403, err.Error())
		return
	}
	if in.Port == nil && len(ticket.ports) > 0 {
		port = int(ticket.ports[0])
	}
	if !ticket.permitsPort(port) {
		writeError(w, 403, "remote_identity_changed")
		return
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		writeError(w, 500, "could not prepare session")
		return
	}
	token := hex.EncodeToString(b)
	if in.CopyFiles && c.cfg.FileTransferV1 {
		ticket.copy, err = newRDPCopyLease()
		if err != nil {
			writeError(w, 500, "could not prepare file copy")
			return
		}
	}
	ticket.port = port
	ticket.expires = time.Now().Add(2 * time.Minute)
	c.rdpMu.Lock()
	if c.rdpTickets == nil {
		c.rdpTickets = make(map[string]rdpTicket)
	}
	for k, t := range c.rdpTickets {
		if time.Now().After(t.expires) {
			delete(c.rdpTickets, k)
			t.copy.close()
		}
	}
	if len(c.rdpTickets) >= 8 {
		c.rdpMu.Unlock()
		ticket.copy.close()
		writeError(w, 409, "close the previous remote session")
		return
	}
	c.rdpTickets[token] = ticket
	c.rdpMu.Unlock()
	result := map[string]any{"token": token, "host": ticket.peer, "local": ticket.local, "port": ticket.port, "certificate_sha256": ticket.pin}
	if ticket.copy != nil {
		result["copy_binding"] = ticket.copy.key
	}
	writeJSON(w, 200, result)
}

func (c *Core) rdpVerifyRecovering(ticket rdpTicket, port int, resolveErr error) bool {
	if ticket.engine != nil {
		if c.currentEngine() != ticket.engine || c.fileContext() != ticket.context {
			return false
		}
	} else {
		snap := c.extAuth.get(time.Now())
		if snap == nil || snap.SessionID != ticket.sessionID || snap.Context != ticket.context {
			return false
		}
	}
	if errors.Is(resolveErr, errRDPMeshRecovering) {
		return true
	}
	if resolveErr == nil || resolveErr.Error() != "certificate_unavailable" {
		return false
	}
	e, sessionID, _, local, peers, err := c.rdpPeers()
	if err != nil || e != ticket.engine || sessionID != ticket.sessionID || local != ticket.local {
		return false
	}
	for _, p := range peers {
		if p.NodeKey.String() != ticket.key {
			continue
		}
		if p.OS != "windows" || (!p.SameOwner && len(p.RemoteLoginToPeer) == 0) || p.Overlay.String() != ticket.peer {
			return false
		}
		if len(p.RemoteLoginToPeer) > 0 && !slices.Contains(p.RemoteLoginToPeer, uint16(port)) {
			return false
		}
		// Peer is still an authorized Windows member at the same overlay IP,
		// and its live RDP pin is temporarily absent while the desktop service restarts.
		return p.RDPPin == ""
	}
	return false
}

func (c *Core) handleRDPVerify(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
		Pin   string `json:"certificate_sha256"`
		Port  *int   `json:"port"`
	}
	if err := decodeRDP(r, &in); err != nil {
		writeError(w, 400, "invalid RDP verification")
		return
	}
	c.rdpMu.Lock()
	ticket, exists := c.rdpTickets[in.Token]
	c.rdpMu.Unlock()
	if !exists || time.Now().After(ticket.expires) {
		writeError(w, 403, "session_expired")
		return
	}
	port := 3389
	if in.Port != nil {
		port = *in.Port
	}
	if port != ticket.port {
		writeError(w, 403, "remote_identity_changed")
		return
	}
	// A temporary coordinator reconnect or peer service restart is not a new authority.
	// Retain the ticket for a paused client, but never authorize a socket until full verification passes.
	current, err := c.resolveRDP(ticket.key)
	if c.rdpVerifyRecovering(ticket, port, err) &&
		subtle.ConstantTimeCompare([]byte(strings.ToLower(in.Pin)), []byte(ticket.pin)) == 1 {
		c.rdpMu.Lock()
		if _, ok := c.rdpTickets[in.Token]; ok {
			ticket.expires = time.Now().Add(rdpVerifiedTicketTTL)
			c.rdpTickets[in.Token] = ticket
		}
		c.rdpMu.Unlock()
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "mesh_reconnecting", "reason": "mesh_reconnecting"})
		return
	}
	valid := err == nil && current.permitsPort(port) && current.engine == ticket.engine && current.sessionID == ticket.sessionID && current.context == ticket.context &&
		current.local == ticket.local && current.peer == ticket.peer && current.pin == ticket.pin &&
		subtle.ConstantTimeCompare([]byte(strings.ToLower(in.Pin)), []byte(ticket.pin)) == 1
	if !valid {
		writeError(w, 403, "remote_identity_changed")
		return
	}
	c.rdpMu.Lock()
	if _, ok := c.rdpTickets[in.Token]; !ok {
		c.rdpMu.Unlock()
		writeError(w, 403, "session_closed")
		return
	}
	ticket.expires = time.Now().Add(rdpVerifiedTicketTTL)
	c.rdpTickets[in.Token] = ticket
	if ticket.copy != nil {
		ticket.copy.verified.Store(true)
	}
	c.rdpMu.Unlock()
	writeJSON(w, 200, map[string]bool{"valid": true})
}

func (c *Core) handleRDPClose(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if err := decodeRDP(r, &in); err != nil {
		writeError(w, 400, "invalid RDP close request")
		return
	}
	c.rdpMu.Lock()
	ticket := c.rdpTickets[in.Token]
	delete(c.rdpTickets, in.Token)
	c.rdpMu.Unlock()
	ticket.copy.close()
	writeJSON(w, 200, map[string]bool{"closed": true})
}
