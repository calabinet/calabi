package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"

	"github.com/calabinet/calabi/apps/client/internal/creds"
	winsession "github.com/calabinet/calabi/apps/client/internal/winremote/session"
)

// winRemote is the Windows native unattended remote-control host service.
// Active only on Windows and stays off until enabled.
type winRemote struct {
	m *winsession.Manager
}

func newWinRemote(logger *slog.Logger, source any, dataDir string) *winRemote {
	if runtime.GOOS != "windows" || daemonSocketPath() != "" {
		return nil
	}
	inSession0 := winsession.IsRunningInSession0()
	var agent winsession.AgentStarter
	var userHelper, focusHelper winsession.UserHelperStarter
	if self, err := os.Executable(); err == nil && runtime.GOOS == "windows" {
		focusHelper = &winsession.NamedPipeUserHelperStarter{
			ExePath:           self,
			UseConsoleSession: inSession0,
			Command:           []string{"winremote-focus"},
			Elevated:          true,
		}
	}
	if exe := winsession.DiscoverAgentExe(); exe != "" {
		agent = &winsession.NamedPipeAgentStarter{
			ExePath:           exe,
			UseConsoleSession: inSession0,
		}
		userHelper = &winsession.NamedPipeUserHelperStarter{
			ExePath:           exe,
			UseConsoleSession: inSession0,
		}
	}
	var sendSAS func() error
	if inSession0 {
		sendSAS = winsession.SendSAS
	}
	var store *winsession.Store
	if dataDir != "" {
		store = &winsession.Store{Path: filepath.Join(dataDir, "win-remote.json")}
		logger = winsession.Journal(logger, filepath.Join(dataDir, "win-remote-session.log"))
	}
	if exe := winsession.DiscoverAgentExe(); inSession0 && exe != "" {
		go winsession.FinishRestores(exe, logger)
	}
	return &winRemote{m: winsession.NewManager(winsession.Deps{
		Store:               store,
		Agent:               agent,
		UserHelper:          userHelper,
		FocusHelper:         focusHelper,
		Locker:              winsession.ConsoleSessionLocker{FromSession0: inSession0},
		SendSAS:             sendSAS,
		Verify:              winsession.VerifyLocalAccount,
		Firewall:            winsession.RemoteFirewall(),
		Logger:              logger,
		GammaRestartPending: winsession.GammaRestartPending,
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

func (a *winRemote) register(mux *http.ServeMux) {
	if a == nil {
		return
	}
	mux.HandleFunc("/v1/win-remote", func(w http.ResponseWriter, r *http.Request) {
		writeWinRemoteJSON(w, http.StatusOK, a.m.Status())
	})
	mux.HandleFunc("/v1/win-remote/enable", func(w http.ResponseWriter, r *http.Request) {
		if !winRemoteWrite(w, r) {
			return
		}
		if err := a.m.Enable(); err != nil {
			writeWinRemoteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		writeWinRemoteJSON(w, http.StatusOK, a.m.Status())
	})
	mux.HandleFunc("/v1/win-remote/disable", func(w http.ResponseWriter, r *http.Request) {
		if !winRemoteWrite(w, r) {
			return
		}
		if err := a.m.Disable(); err != nil {
			writeWinRemoteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeWinRemoteJSON(w, http.StatusOK, a.m.Status())
	})
}

func winRemoteWrite(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		writeWinRemoteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return false
	}
	if !creds.CompareLocalToken(r.Header.Get("X-Local-Token")) {
		writeWinRemoteJSON(w, http.StatusUnauthorized, map[string]string{"error": "local-token mismatch (fetch /v1/local-token)"})
		return false
	}
	return true
}

func writeWinRemoteJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (a *winRemote) run(ctx context.Context) {
	if a != nil {
		a.m.Run(ctx)
	}
}
