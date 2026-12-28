package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/calabi-edge/internal/session"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

func registryClient(t *testing.T, h http.HandlerFunc) coordGrants {
	t.Helper()
	token := strings.Repeat("a", 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != meshproto.EndpointCheckPath || r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(401)
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	reg, err := newEndpointRegistry(slog.New(slog.NewTextHandler(io.Discard, nil)), srv.URL, path, "")
	if err != nil {
		t.Fatal(err)
	}
	return coordGrants{registry: reg, host: "edge.example"}
}

func TestRegistryURL(t *testing.T) {
	for _, bad := range []string{"http://remote.example", "https://user@host", "http://127.0.0.1/path"} {
		if _, err := registryURL(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if u, err := registryURL(""); err != nil || u != "http://127.0.0.1:9500"+meshproto.EndpointCheckPath {
		t.Error(u, err)
	}
}

// An installation that updates its images and nothing else has no credential.
func TestEdgeStartsWithoutARegistryCredential(t *testing.T) {
	reg, err := newEndpointRegistry(slog.New(slog.NewTextHandler(io.Discard, nil)), "", "", "")
	if err != nil || reg != nil {
		t.Fatal(reg, err)
	}
	g := coordGrants{registry: reg}
	if g.EndpointUpdates() != nil {
		t.Fatal("updates from nowhere")
	}
	if err := g.CheckEndpoint(context.Background(), meshproto.EndpointCheck{}); !errors.Is(err, session.ErrRegistryUnavailable) {
		t.Fatal(err)
	}
}

// Only a verdict the coordinator gave is a refusal. A 403 from something in
// between, above all, is not one.
func TestOnlyAVerdictIsARefusal(t *testing.T) {
	answer := func(code int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code); _, _ = io.WriteString(w, body) }
	}
	for name, tc := range map[string]struct {
		h    http.HandlerFunc
		want error
	}{
		"allowed":         {answer(200, `{"Verdicts":["allowed"]}`), nil},
		"denied":          {answer(200, `{"Verdicts":["denied"]}`), session.ErrPublishDenied},
		"reserved":        {answer(200, `{"Verdicts":["domain_reserved"]}`), session.ErrDomainReserved},
		"database down":   {answer(200, `{"Verdicts":["unknown"]}`), session.ErrRegistryUnavailable},
		"a newer verdict": {answer(200, `{"Verdicts":["whatever"]}`), session.ErrRegistryUnavailable},
		"none":            {answer(200, `{"Verdicts":[]}`), session.ErrRegistryUnavailable},
		"a login page":    {answer(200, `<html>`), session.ErrRegistryUnavailable},
		"a proxy's 403":   {answer(403, `forbidden`), session.ErrRegistryUnavailable},
		"401":             {answer(401, ``), session.ErrRegistryUnavailable},
		"404":             {answer(404, ``), session.ErrRegistryUnavailable},
		"502":             {answer(502, ``), session.ErrRegistryUnavailable},
	} {
		g := registryClient(t, tc.h)
		for how, ask := range map[string]func(context.Context, meshproto.EndpointCheck) error{"check": g.CheckEndpoint, "recheck": g.RecheckEndpoint} {
			if err := ask(context.Background(), meshproto.EndpointCheck{}); !errors.Is(err, tc.want) {
				t.Errorf("%s, %s: %v, want %v", name, how, err, tc.want)
			}
		}
	}
	g := registryClient(t, answer(200, `{"Verdicts":["allowed"]}`))
	g.registry.tokenFile += "-missing"
	if err := g.CheckEndpoint(context.Background(), meshproto.EndpointCheck{}); !errors.Is(err, session.ErrRegistryUnavailable) {
		t.Error("no credential:", err)
	}
}

// One change wakes every session; they ask together, and each gets its own answer.
func TestRechecksShareRequests(t *testing.T) {
	var requests atomic.Int32
	g := registryClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var q meshproto.EndpointChecks
		_ = json.NewDecoder(r.Body).Decode(&q)
		if len(q.Checks) > meshproto.MaxEndpointChecks {
			w.WriteHeader(400)
			return
		}
		out := meshproto.EndpointVerdicts{}
		for _, c := range q.Checks {
			v := meshproto.EndpointAllowed
			if c.Meshnet == 7 {
				v = meshproto.EndpointDenied
			}
			out.Verdicts = append(out.Verdicts, v)
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	const n = 450
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := g.RecheckEndpoint(context.Background(), meshproto.EndpointCheck{Meshnet: int64(i)})
			if denied := errors.Is(err, session.ErrPublishDenied); denied != (i == 7) || !denied && err != nil {
				t.Errorf("session %d: %v", i, err)
			}
		}()
	}
	wg.Wait()
	if got := requests.Load(); got > 10 {
		t.Fatalf("%d requests for %d sessions", got, n)
	}
}

func TestRegistryFollowsChanges(t *testing.T) {
	change := make(chan struct{})
	var since atomic.Value
	g := registryClient(t, func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query().Get("since")
		since.Store(v)
		if v != "" {
			select {
			case <-change:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set(meshproto.EndpointVersionHeader, v+"x")
		w.WriteHeader(204)
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wait := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatal("not told")
		}
	}
	first := g.EndpointUpdates()
	go g.registry.run(ctx)
	wait(first)
	second := g.EndpointUpdates()
	change <- struct{}{}
	wait(second)
	if since.Load() == "" {
		t.Fatal("did not say which version it has")
	}
}

// What the coordinator enforces reaches every edge with its next answer. No
// answer, one that does not say, and one that was overtaken change nothing.
func TestEdgesLearnWhatIsEnforced(t *testing.T) {
	var body atomic.Value
	slow, release := make(chan struct{}), make(chan struct{})
	h := func(w http.ResponseWriter, r *http.Request) {
		var q meshproto.EndpointChecks
		_ = json.NewDecoder(r.Body).Decode(&q)
		b := body.Load().(string)
		if len(q.Checks) == 1 && q.Checks[0].Meshnet == 99 {
			close(slow)
			<-release
		}
		_, _ = io.WriteString(w, b)
	}
	edges := []coordGrants{registryClient(t, h), registryClient(t, h)}
	ask := func(meshnet int64) {
		for _, g := range edges {
			_ = g.RecheckEndpoint(context.Background(), meshproto.EndpointCheck{Meshnet: meshnet})
		}
	}
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`{"Verdicts":["allowed"]}`, false},
		{`{"Verdicts":["allowed"],"Enforced":true}`, true},
		{`{"Verdicts":["allowed"]}`, true},
		{`oops`, true},
		{`{"Verdicts":["allowed"],"Enforced":false}`, false},
	} {
		body.Store(tc.body)
		ask(1)
		for i, g := range edges {
			if g.NamesEnforced() != tc.want {
				t.Errorf("%s: edge %d: %v", tc.body, i, !tc.want)
			}
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = edges[0].CheckEndpoint(context.Background(), meshproto.EndpointCheck{Meshnet: 99})
	}()
	<-slow
	body.Store(`{"Verdicts":["allowed"],"Enforced":true}`)
	ask(1)
	close(release)
	<-done
	if !edges[0].NamesEnforced() {
		t.Error("an overtaken answer counted")
	}
}

// The coordinator knows a port by the edge's address; a session does not have it.
func TestPortNamesCarryTheEdgesHost(t *testing.T) {
	var got meshproto.EndpointCheck
	g := registryClient(t, func(w http.ResponseWriter, r *http.Request) {
		var q meshproto.EndpointChecks
		_ = json.NewDecoder(r.Body).Decode(&q)
		got = q.Checks[0]
		out := meshproto.EndpointVerdicts{Verdicts: []meshproto.EndpointVerdict{meshproto.EndpointDomainReserved}}
		if len(got.Names) > 0 {
			out.Lost = map[int][]string{0: {got.Names[0].Name, got.Names[1].Name}}
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	names := []meshproto.EndpointName{{Name: "tcp:7001", Auto: true}, {Name: "app.example"}, {Name: "udp:7001"}}
	err := g.RecheckEndpoint(context.Background(), meshproto.EndpointCheck{Names: names})
	var lost *session.NamesLostError
	if !errors.As(err, &lost) || len(lost.Names) != 2 || lost.Names[0] != "tcp:7001" || lost.Names[1] != "app.example" {
		t.Fatal(err)
	}
	if got.Names[0] != (meshproto.EndpointName{Name: "tcp://edge.example:7001", Auto: true}) || got.Names[1].Name != "app.example" || got.Names[2].Name != "udp://edge.example:7001" {
		t.Fatalf("%+v", got)
	}
	if err := g.CheckEndpoint(context.Background(), meshproto.EndpointCheck{Claim: &names[0]}); !errors.Is(err, session.ErrDomainReserved) || errors.As(err, &lost) && len(lost.Names) == 0 {
		t.Fatal(err)
	}
	if got.Claim.Name != "tcp://edge.example:7001" || names[0].Name != "tcp:7001" {
		t.Fatalf("%+v", got)
	}
}

// An edge on another machine goes by the coordinator's fingerprint, not a CA.
func TestRegistryPin(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"Verdicts":["allowed"]}`)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte(strings.Repeat("a", 64)), 0o600); err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	for pin, ok := range map[string]bool{
		meshproto.CertPin(srv.Certificate()): true,
		"sha256:" + strings.Repeat("0", 64):  false,
		"":                                   false, // no CA signed it
	} {
		reg, err := newEndpointRegistry(quiet, srv.URL, path, pin)
		if err != nil {
			t.Fatal(err)
		}
		err = coordGrants{registry: reg}.CheckEndpoint(context.Background(), meshproto.EndpointCheck{})
		if (err == nil) != ok {
			t.Errorf("pin %q: %v", pin, err)
		}
	}
	for _, bad := range [][2]string{{srv.URL, "nonsense"}, {"", meshproto.CertPin(srv.Certificate())}} {
		if _, err := newEndpointRegistry(quiet, bad[0], path, bad[1]); err == nil {
			t.Error("accepted", bad)
		}
	}
}
