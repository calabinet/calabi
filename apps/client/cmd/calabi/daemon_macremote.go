package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"runtime"
	"strings"

	"github.com/calabinet/calabi/apps/client/internal/creds"
	"github.com/calabinet/calabi/apps/client/internal/macremote/session"
)

// macRemote is the Mac's unattended remote-control service.
// It exists only on macOS, only in the platform daemon, and stays off until the owner allows it.
type macRemote struct {
	m *session.Manager
}

// meshRunnerOf returns the running mesh of the daemon, if there is one.
func meshRunnerOf(source any) *meshRunner {
	switch s := source.(type) {
	case *localMesh:
		return s.runner()
	case *platformMeshController:
		s.mu.Lock()
		defer s.mu.Unlock()
		if l, ok := s.lease.(fileRunnerSource); ok {
			return l.fileRunner()
		}
	}
	return nil
}

func newMacRemote(logger *slog.Logger, source any) *macRemote {
	if runtime.GOOS != "darwin" || daemonSocketPath() != "" {
		return nil
	}
	p := session.NewPlatform(logger)
	if p.NewGuard == nil {
		return nil
	}
	return &macRemote{m: session.NewManager(session.Deps{
		Store:             &session.Store{Path: session.SettingsPath()},
		NewGuard:          p.NewGuard,
		Capture:           p.Capture,
		Locker:            p.Locker,
		Readiness:         p.Readiness,
		OpenPane:          p.OpenPane,
		Confirm:           p.Confirm,
		Display:           p.Display,
		Blackout:          p.Blackout,
		LoginLayout:       p.LoginLayout,
		ConsoleUID:        p.ConsoleUID,
		Verify:            p.Verify,
		ConfirmLogin:      p.ConfirmLogin,
		DialScreenSharing: p.DialScreenSharing,
		LoginWatcher:      p.LoginWatcher,
		WarmAgents:        p.WarmAgents,
		Logger:            logger,
		OverlayAddr: func() (netip.Addr, bool) {
			r := meshRunnerOf(source)
			if r == nil {
				return netip.Addr{}, false
			}
			st := r.MeshStatus()
			if !st.Up {
				return netip.Addr{}, false
			}
			a, err := netip.ParseAddr(st.Overlay)
			return a, err == nil
		},
		// Only devices of the same account may connect. The mesh filter already enforces it
		// (pkg/mesh-proto/remotelogin.go,-1); checking again here keeps a filter mistake
		// from becoming remote control of this Mac.
		IsOwnDevice: func(a netip.Addr) bool {
			r := meshRunnerOf(source)
			if r == nil {
				return false
			}
			r.mu.Lock()
			ctrl := r.ctrl
			r.mu.Unlock()
			if ctrl == nil {
				return false
			}
			for _, p := range ctrl.FileMembers() {
				if p.SameOwner && p.Overlay == a {
					return true
				}
			}
			return false
		},
	})}
}

// register adds the local status and switch endpoints. Reads are open on loopback like the
// rest of the console; switching on or off needs the local token.
func (a *macRemote) register(mux *http.ServeMux) {
	if a == nil {
		return
	}
	mux.HandleFunc("/v1/mac-remote", func(w http.ResponseWriter, r *http.Request) {
		writeMacRemoteJSON(w, http.StatusOK, a.m.Status())
	})
	mux.HandleFunc("/v1/mac-remote/enable", func(w http.ResponseWriter, r *http.Request) {
		if !macRemoteWrite(w, r) {
			return
		}
		if err := a.m.Enable(r.Context()); err != nil {
			writeMacRemoteEnableError(w, err)
			return
		}
		writeMacRemoteJSON(w, http.StatusOK, a.m.Status())
	})
	mux.HandleFunc("/v1/mac-remote/enable-login", func(w http.ResponseWriter, r *http.Request) {
		if !macRemoteWrite(w, r) {
			return
		}
		if err := a.m.EnableLogin(r.Context()); err != nil {
			writeMacRemoteEnableError(w, err)
			return
		}
		writeMacRemoteJSON(w, http.StatusOK, a.m.Status())
	})
	mux.HandleFunc("/v1/mac-remote/disable-login", func(w http.ResponseWriter, r *http.Request) {
		if !macRemoteWrite(w, r) {
			return
		}
		if err := a.m.DisableLogin(); err != nil {
			writeMacRemoteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeMacRemoteJSON(w, http.StatusOK, a.m.Status())
	})
	// Permissions: a plain check is a read; asking the system or opening Settings is a write.
	mux.HandleFunc("/v1/mac-remote/permissions", func(w http.ResponseWriter, r *http.Request) {
		p, err := a.m.CheckPermissions(r.Context(), false)
		if err != nil {
			writeMacRemoteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
		writeMacRemoteJSON(w, http.StatusOK, p)
	})
	mux.HandleFunc("/v1/mac-remote/permissions/request", func(w http.ResponseWriter, r *http.Request) {
		if !macRemoteWrite(w, r) {
			return
		}
		p, err := a.m.CheckPermissions(r.Context(), true)
		if err != nil {
			writeMacRemoteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
		writeMacRemoteJSON(w, http.StatusOK, p)
	})
	mux.HandleFunc("/v1/mac-remote/permissions/open", func(w http.ResponseWriter, r *http.Request) {
		if !macRemoteWrite(w, r) {
			return
		}
		if err := a.m.OpenSettings(r.Context(), r.URL.Query().Get("pane")); err != nil {
			writeMacRemoteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeMacRemoteJSON(w, http.StatusOK, map[string]string{"status": "opened"})
	})
	mux.HandleFunc("/v1/mac-remote/disable", func(w http.ResponseWriter, r *http.Request) {
		if !macRemoteWrite(w, r) {
			return
		}
		if err := a.m.Disable(); err != nil {
			writeMacRemoteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeMacRemoteJSON(w, http.StatusOK, a.m.Status())
	})
}

func macRemoteWrite(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		writeMacRemoteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return false
	}
	if !creds.CompareLocalToken(r.Header.Get("X-Local-Token")) {
		writeMacRemoteJSON(w, http.StatusUnauthorized, map[string]string{"error": "local-token mismatch (fetch /v1/local-token)"})
		return false
	}
	return true
}

func writeMacRemoteEnableError(w http.ResponseWriter, err error) {
	body := map[string]any{"error": err.Error()}
	var nr *session.NotReadyError
	if errors.As(err, &nr) {
		body["code"] = nr.Code
		if len(nr.Missing) > 0 {
			body["missing"] = nr.Missing
		}
	} else if strings.Contains(err.Error(), "not allowed on this Mac") {
		body["code"] = "cancelled"
	}
	writeMacRemoteJSON(w, http.StatusConflict, body)
}

func writeMacRemoteJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// run keeps the listener in step until ctx ends.
func (a *macRemote) run(ctx context.Context) {
	if a != nil {
		a.m.Run(ctx)
	}
}
