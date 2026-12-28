package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/calabinet/calabi/apps/calabi-coord/internal/adminhttp"
	"github.com/calabinet/calabi/apps/calabi-coord/internal/core"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// registryHandler serves the edge's endpoint channel next to the admin API, for
// edges holding the credential in path (CALABI_COORD_EDGE_TOKEN_FILE).
//
// Nothing that goes wrong here stops the coordinator: without the channel an
// edge goes by the signed grants alone, and a revoked device stays published
// until its grant runs out — while a coordinator that will not start takes the
// mesh, device management and every renewal down with it.
func registryHandler(admin, edge http.Handler) http.Handler {
	if edge == nil {
		return admin
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == meshproto.EndpointCheckPath && r.Method == http.MethodPost {
			edge.ServeHTTP(w, r)
			return
		}
		admin.ServeHTTP(w, r)
	})
}

// edgeChannel is the endpoint channel alone, nil when it cannot be served.
func edgeChannel(c *core.Coordinator, adminToken, path string, logger *slog.Logger) http.Handler {
	if !c.SelfHosted() || path == "" {
		return nil
	}
	token, err := edgeToken(path, adminToken)
	if err != nil {
		logger.Error("edges cannot ask this coordinator about devices: a device you disable or delete keeps its endpoints until its grant runs out",
			"edge_token_file", path, "within", core.PublishGrantTTL.String(), "err", err)
		return nil
	}
	serve := adminhttp.EdgeAuthorization(c, logger)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != meshproto.EndpointCheckPath || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		given, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		ok := subtle.ConstantTimeCompare([]byte(given), []byte(token)) == 1
		if !ok && len(given) >= minEdgeToken && given != adminToken {
			ok = namedEdgeToken(path, given)
		}
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		serve.ServeHTTP(w, r)
	})
}

const minEdgeToken = 32

// namedEdgeToken accepts a credential an administrator made for one edge, kept
// next to the shared one as "<file>.<any name>". Read each time, so that
// deleting the file is all it takes to shut that edge out.
func namedEdgeToken(path, given string) bool {
	dir, base := filepath.Split(path)
	entries, err := os.ReadDir(filepath.Clean(dir + "."))
	if err != nil {
		return false
	}
	ok := false
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), base+".") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err == nil && subtle.ConstantTimeCompare(bytes.TrimSpace(raw), []byte(given)) == 1 {
			ok = true
		}
	}
	return ok
}

// serveEdgeListener serves the endpoint channel, and nothing else, over TLS with
// the coordinator's own certificate, for edges on other machines
// (CALABI_COORD_EDGE_CHECK_ADDR). Without it they need a TLS proxy in front of
// the admin listener. Failing costs those edges the channel, not the server.
func serveEdgeListener(ctx context.Context, addr string, edge http.Handler, t coordTLS, logger *slog.Logger) {
	if addr == "" {
		return
	}
	if edge == nil || t.cert == nil {
		logger.Error("CALABI_COORD_EDGE_CHECK_ADDR has no effect: it needs CALABI_COORD_EDGE_TOKEN_FILE, the mesh admin listener with a token, and TLS (not CALABI_COORD_TLS=off)")
		return
	}
	srv := &http.Server{Addr: addr, Handler: edge, ReadHeaderTimeout: 10 * time.Second,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{*t.cert}, MinVersion: tls.VersionTLS12}}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	logger.Info("edges on other machines can ask about devices here (TLS)", "addr", addr, "fingerprint", t.pin())
	if err := srv.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("edges on other machines cannot ask about devices", "addr", addr, "err", err)
	}
}

// edgeToken reads the edge credential, making it on first start. Only the
// coordinator writes it; the volume it is shared through must be private, and
// read-only at the edge.
func edgeToken(path, adminToken string) (string, error) {
	if adminToken == "" {
		return "", errors.New("needs the mesh admin listener with a token (CALABI_COORD_MESH_ADMIN_TOKEN)")
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		raw, err = writeEdgeToken(path)
	}
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(raw))
	switch {
	case len(token) < minEdgeToken:
		return "", errors.New("the credential in the file is too short; delete the file and restart to make a new one")
	case token == adminToken:
		return "", errors.New("the credential must differ from the admin token")
	}
	return token, nil
}

// writeEdgeToken makes a credential and puts it in place whole: a crash half
// way must not leave a truncated one behind for every later start to refuse.
func writeEdgeToken(path string) ([]byte, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	token := []byte(hex.EncodeToString(b[:]))
	f, err := os.CreateTemp(filepath.Dir(path), ".edge-token-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name()) // gone already once renamed
	_, err = f.Write(token)
	// The edge reads it through the directory's group.
	err = errors.Join(err, f.Chmod(0o640), f.Sync(), f.Close())
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		return nil, fmt.Errorf("write edge credential: %w", err)
	}
	return token, nil
}

// logNameEnforcement says whether endpoint addresses are enforced: a database
// restored from before it was turned on must not go unnoticed.
func logNameEnforcement(ctx context.Context, c *core.Coordinator, logger *slog.Logger) {
	required, err := c.DomainsRequired(ctx)
	if err != nil {
		logger.Error("could not read whether endpoint addresses are enforced", "err", err)
		return
	}
	logger.Info("endpoint addresses belong to devices", "enforced", required)
}
