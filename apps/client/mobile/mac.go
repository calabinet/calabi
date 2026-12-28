package mobile

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/mesh"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// Local in-process capabilities only. No credentials cross Core.Call.
//
// The same tickets serve the phone's own video sessions to a Mac and to a Windows computer.
// A ticket belongs to the kind of
// computer it was prepared for and is verified against that kind only.
const (
	macRemotePort        = 17403
	winRemotePort        = 17404
	macVerifiedTicketTTL = 24 * time.Hour
)

// nativeKind is one kind of computer the phone can open a video session to.
type nativeKind struct {
	os    string // the peer's OS as the mesh reports it
	port  int
	wrong string // reason when the peer runs something else
}

var (
	macKind = nativeKind{os: "darwin", port: macRemotePort, wrong: "macos_required"}
	winKind = nativeKind{os: "windows", port: winRemotePort, wrong: "windows_required"}
)

type macTarget struct {
	Key       string `json:"device_key"`
	Name      string `json:"name"`
	Overlay   string `json:"overlay"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

type macTicket struct {
	kind         nativeKind
	engine       *engine
	sessionID    string
	context, key string
	local, peer  string
	expires      time.Time
}

func nativeReason(p mesh.Peer, kind nativeKind) string {
	if !p.SameOwner {
		return "same_owner_required"
	}
	if p.OS != kind.os {
		return kind.wrong
	}
	if !p.Overlay.Is4() || p.NodeKey == (meshproto.NodeKey{}) {
		return "identity_unavailable"
	}
	return ""
}

func (c *Core) resolveNative(key string, kind nativeKind) (macTicket, error) {
	e, sessionID, ctxKey, local, peers, err := c.rdpPeers()
	if err != nil {
		return macTicket{}, err
	}
	for _, p := range peers {
		if p.NodeKey.String() != key {
			continue
		}
		if reason := nativeReason(p, kind); reason != "" {
			return macTicket{}, errors.New(reason)
		}
		return macTicket{
			kind:      kind,
			engine:    e,
			sessionID: sessionID,
			context:   ctxKey,
			key:       key,
			local:     local,
			peer:      p.Overlay.String(),
		}, nil
	}
	return macTicket{}, errors.New("device_not_available")
}

func (c *Core) handleMacTargets(w http.ResponseWriter, _ *http.Request) {
	c.handleNativeTargets(w, macKind)
}

func (c *Core) handleWinTargets(w http.ResponseWriter, _ *http.Request) {
	c.handleNativeTargets(w, winKind)
}

func (c *Core) handleNativeTargets(w http.ResponseWriter, kind nativeKind) {
	_, _, _, _, peers, err := c.rdpPeers()
	items := []macTarget{}
	if err == nil {
		for _, p := range peers {
			if p.OS != kind.os {
				continue
			}
			reason := nativeReason(p, kind)
			items = append(items, macTarget{
				Key:       p.NodeKey.String(),
				Name:      p.Name,
				Overlay:   p.Overlay.String(),
				Available: reason == "",
				Reason:    reason,
			})
		}
	}
	writeJSON(w, 200, map[string]any{"available": err == nil, "items": items})
}

func (c *Core) handleMacPrepare(w http.ResponseWriter, r *http.Request) {
	c.handleNativePrepare(w, r, macKind)
}

func (c *Core) handleWinPrepare(w http.ResponseWriter, r *http.Request) {
	c.handleNativePrepare(w, r, winKind)
}

func (c *Core) handleNativePrepare(w http.ResponseWriter, r *http.Request, kind nativeKind) {
	var in struct {
		Key string `json:"device_key"`
	}
	if err := decodeRDP(r, &in); err != nil {
		writeError(w, 400, "invalid remote control request")
		return
	}
	ticket, err := c.resolveNative(in.Key, kind)
	if err != nil {
		writeError(w, 403, err.Error())
		return
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		writeError(w, 500, "could not prepare session")
		return
	}
	token := hex.EncodeToString(b)
	ticket.expires = time.Now().Add(2 * time.Minute)
	c.macMu.Lock()
	if c.macTickets == nil {
		c.macTickets = make(map[string]macTicket)
	}
	for k, t := range c.macTickets {
		if time.Now().After(t.expires) {
			delete(c.macTickets, k)
		}
	}
	if len(c.macTickets) >= 8 {
		c.macMu.Unlock()
		writeError(w, 409, "close the previous remote session")
		return
	}
	c.macTickets[token] = ticket
	c.macMu.Unlock()
	writeJSON(w, 200, map[string]any{
		"token": token,
		"host":  ticket.peer,
		"local": ticket.local,
		"port":  kind.port,
	})
}

func (c *Core) macVerifyRecovering(ticket macTicket, resolveErr error) bool {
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
	return errors.Is(resolveErr, errRDPMeshRecovering)
}

// Verify and close take only the token, so the two kinds share them.
func (c *Core) handleMacVerify(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if err := decodeRDP(r, &in); err != nil {
		writeError(w, 400, "invalid remote control verification")
		return
	}
	c.macMu.Lock()
	ticket, exists := c.macTickets[in.Token]
	c.macMu.Unlock()
	if !exists || time.Now().After(ticket.expires) {
		writeError(w, 403, "session_expired")
		return
	}
	current, err := c.resolveNative(ticket.key, ticket.kind)
	if c.macVerifyRecovering(ticket, err) {
		c.macMu.Lock()
		if _, ok := c.macTickets[in.Token]; ok {
			ticket.expires = time.Now().Add(macVerifiedTicketTTL)
			c.macTickets[in.Token] = ticket
		}
		c.macMu.Unlock()
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "mesh_reconnecting", "reason": "mesh_reconnecting"})
		return
	}
	valid := err == nil &&
		current.engine == ticket.engine &&
		current.sessionID == ticket.sessionID &&
		current.context == ticket.context &&
		current.local == ticket.local &&
		current.peer == ticket.peer
	if !valid {
		writeError(w, 403, "remote_identity_changed")
		return
	}
	c.macMu.Lock()
	if _, ok := c.macTickets[in.Token]; !ok {
		c.macMu.Unlock()
		writeError(w, 403, "session_closed")
		return
	}
	ticket.expires = time.Now().Add(macVerifiedTicketTTL)
	c.macTickets[in.Token] = ticket
	c.macMu.Unlock()
	writeJSON(w, 200, map[string]bool{"valid": true})
}

func (c *Core) handleMacClose(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if err := decodeRDP(r, &in); err != nil {
		writeError(w, 400, "invalid remote control close request")
		return
	}
	c.macMu.Lock()
	delete(c.macTickets, in.Token)
	c.macMu.Unlock()
	writeJSON(w, 200, map[string]bool{"closed": true})
}
