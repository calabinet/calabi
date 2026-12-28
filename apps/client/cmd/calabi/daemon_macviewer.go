package main

import (
	"errors"
	"log/slog"
	"net/http"
	"net/netip"

	"github.com/calabinet/calabi/apps/client/internal/creds"
	"github.com/calabinet/calabi/apps/client/internal/macremote/relay"
	"github.com/calabinet/calabi/apps/client/internal/mesh"
)

// macViewer is the controller side of Mac remote control: a page in the desktop client opens a
// WebSocket here and the daemon connects to the Mac over the mesh.
// It runs in every daemon that has a mesh, on any system.
type macViewer struct {
	svc *relay.Service
}

func newMacViewer(logger *slog.Logger, source any) *macViewer {
	return &macViewer{svc: relay.New(relay.Config{
		Token:  creds.CompareLocalToken,
		Logger: logger,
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
			return ownMac(ctrl.FileMembers(), peer)
		},
	})}
}

// ownMac finds the device the page named (by its mesh address) among the mesh peers and accepts
// it only if it is a Mac of the same account. The Mac checks again on its side.
func ownMac(peers []mesh.Peer, peer string) (netip.Addr, error) {
	addr, err := netip.ParseAddr(peer)
	if err != nil {
		return netip.Addr{}, relay.ErrNotOwnDevice
	}
	for _, p := range peers {
		if p.Overlay == addr && p.SameOwner && p.OS == "darwin" {
			return addr, nil
		}
	}
	return netip.Addr{}, relay.ErrNotOwnDevice
}

// register adds the WebSocket endpoint. The page proves itself with the local token in its first
// message, and only the daemon's own loopback origin is let in.
func (v *macViewer) register(mux *http.ServeMux) {
	if v == nil {
		return
	}
	mux.Handle("/v1/mac-remote/connect", v.svc.Handler())
}
