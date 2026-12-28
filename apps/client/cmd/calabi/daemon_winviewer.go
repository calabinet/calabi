package main

import (
	"errors"
	"log/slog"
	"net/http"
	"net/netip"

	"github.com/calabinet/calabi/apps/client/internal/creds"
	"github.com/calabinet/calabi/apps/client/internal/macremote/relay"
	"github.com/calabinet/calabi/apps/client/internal/mesh"
	winsession "github.com/calabinet/calabi/apps/client/internal/winremote/session"
)

// winViewer is the controller side of native Windows remote control: a page in the desktop client
// opens a WebSocket here and the daemon connects to the remote Windows host's port 17404 over the
// mesh. Runs in every daemon that has a mesh.
type winViewer struct {
	svc *relay.Service
}

func newWinViewer(logger *slog.Logger, source any) *winViewer {
	return &winViewer{svc: relay.New(relay.Config{
		Token:           creds.CompareLocalToken,
		Logger:          logger,
		Port:            winsession.Port,
		ProtocolVersion: winsession.ProtocolVersion,
		ControllerLimit: winsession.ControllerLimit,
		TargetLabel:     "Windows",
		Resolve: func(peer string) (netip.Addr, error) {
			r := meshRunnerOf(source)
			if r == nil {
				return netip.Addr{}, errors.New("mesh is not running")
			}
			r.mu.Lock()
			ctrl := r.ctrl
			r.mu.Unlock()
			if ctrl == nil {
				return netip.Addr{}, errors.New("mesh is not ready")
			}
			return ownWindows(ctrl.FileMembers(), peer)
		},
	})}
}

// ownWindows finds the device the page named (by its mesh address) among the mesh peers and
// accepts it only if it is a Windows device of the same account. The Windows host checks again on
// its side (both TUN filter and session admission).
func ownWindows(peers []mesh.Peer, peer string) (netip.Addr, error) {
	addr, err := netip.ParseAddr(peer)
	if err != nil {
		return netip.Addr{}, relay.ErrNotOwnDevice
	}
	for _, p := range peers {
		if p.Overlay == addr && p.SameOwner && p.OS == "windows" {
			return addr, nil
		}
	}
	return netip.Addr{}, relay.ErrNotOwnDevice
}

// register adds the WebSocket endpoint for native Windows remote control.
func (v *winViewer) register(mux *http.ServeMux) {
	if v == nil {
		return
	}
	mux.Handle("/v1/win-remote/connect", v.svc.Handler())
}
