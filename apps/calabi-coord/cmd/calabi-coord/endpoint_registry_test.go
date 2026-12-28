package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/calabi-coord/internal/adminhttp"
	"github.com/calabinet/calabi/apps/calabi-coord/internal/core"
	"github.com/calabinet/calabi/apps/calabi-coord/internal/platform/store"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func registryUnderTest(t *testing.T, path string) (http.Handler, *core.Coordinator, *store.Store) {
	t.Helper()
	db, err := store.Open("")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err = db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	c := &core.Coordinator{Nodes: db, PlatformSettings: db, AuthKeys: core.NewMemAuthKeyStore()}
	admin := meshAdminAuth("operator", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	return registryHandler(admin, edgeChannel(c, "operator", path, quiet)), c, db
}

func post(h http.Handler, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestRegistryCredentialIsolation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "edge.token")
	h, _, _ := registryUnderTest(t, path)
	token, err := os.ReadFile(path)
	if err != nil || len(token) != 64 {
		t.Fatal("credential file", err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".edge-token-*")); len(left) != 0 {
		t.Fatal("left a temporary credential behind", left)
	}
	for _, tc := range []struct {
		path, token string
		status      int
	}{
		{"/admin/endpoint-names", string(token), 401},
		{"/admin/endpoint-names", "operator", 200},
		{meshproto.EndpointCheckPath, "", 401},
		{meshproto.EndpointCheckPath, "operator", 401},
		{meshproto.EndpointCheckPath, string(token), 200},
	} {
		if w := post(h, tc.path, tc.token, "{}"); w.Code != tc.status {
			t.Fatalf("%s got %d want %d", tc.path, w.Code, tc.status)
		}
	}
	// One edge's own credential, and no more than the file says.
	own := strings.Repeat("e", 40)
	named := path + ".tokyo"
	if err := os.WriteFile(named, []byte(own+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".weak", []byte("weak"), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := post(h, meshproto.EndpointCheckPath, own, "{}"); w.Code != 200 {
		t.Fatal("an edge's own credential", w.Code)
	}
	if w := post(h, "/admin/endpoint-names", own, "{}"); w.Code != 401 {
		t.Fatal("it opened the admin API", w.Code)
	}
	if w := post(h, meshproto.EndpointCheckPath, "weak", "{}"); w.Code != 401 {
		t.Fatal("a weak credential", w.Code)
	}
	other := strings.Repeat("o", 40)
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "other.key"), []byte(other), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := post(h, meshproto.EndpointCheckPath, other, "{}"); w.Code != 401 {
		t.Fatal("a file that is no edge's credential", w.Code)
	}
	if err := os.Remove(named); err != nil {
		t.Fatal(err)
	}
	if w := post(h, meshproto.EndpointCheckPath, own, "{}"); w.Code != 401 {
		t.Fatal("a removed credential", w.Code)
	}
	again, _, _ := registryUnderTest(t, path)
	if w := post(again, meshproto.EndpointCheckPath, string(token), "{}"); w.Code != 200 {
		t.Fatal("a restart changed the credential")
	}
}

// Whatever is wrong with the credential, device management keeps working.
func TestRegistryTroubleLeavesTheAdminAPIUp(t *testing.T) {
	dir := t.TempDir()
	short, shared := filepath.Join(dir, "short"), filepath.Join(dir, "shared")
	if err := os.WriteFile(short, []byte("cut off"), 0o600); err != nil {
		t.Fatal(err)
	}
	operator := strings.Repeat("o", 40)
	if err := os.WriteFile(shared, []byte(operator), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"no such directory": filepath.Join(dir, "missing", "edge.token"),
		"a directory":       dir,
		"cut off":           short,
	} {
		h, _, _ := registryUnderTest(t, path)
		if w := post(h, "/admin/endpoint-names", "operator", "{}"); w.Code != 200 {
			t.Errorf("%s: admin API answers %d", name, w.Code)
		}
	}
	if raw, _ := os.ReadFile(short); string(raw) != "cut off" {
		t.Error("overwrote a file it did not make")
	}
	if _, err := edgeToken(shared, operator); err == nil {
		t.Error("accepted the admin token as the edge credential")
	}
	if _, err := edgeToken(filepath.Join(dir, "new"), ""); err == nil {
		t.Error("served edges on an unauthenticated listener")
	}
}

func TestEdgeAsksAboutManyDevicesAtOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "edge.token")
	h, _, db := registryUnderTest(t, path)
	token, _ := os.ReadFile(path)
	ok := &core.Node{Meshnet: 1, Approved: true, Name: "ok", NodeKey: meshproto.NodeKey{1}}
	off := &core.Node{Meshnet: 1, Approved: true, Disabled: true, Name: "off", NodeKey: meshproto.NodeKey{2}}
	for _, n := range []*core.Node{ok, off} {
		saved, err := db.Upsert(context.Background(), n)
		if err != nil {
			t.Fatal(err)
		}
		if n.Disabled {
			if err := db.SetDisabled(context.Background(), saved.ID, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	ask := func() []meshproto.EndpointVerdict {
		body, _ := json.Marshal(meshproto.EndpointChecks{Checks: []meshproto.EndpointCheck{
			{Meshnet: 1, Node: ok.NodeKey}, {Meshnet: 1, Node: off.NodeKey}, {Meshnet: 1, Node: meshproto.NodeKey{3}},
		}})
		w := post(h, meshproto.EndpointCheckPath, string(token), string(body))
		var out meshproto.EndpointVerdicts
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 || len(out.Verdicts) != 3 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return out.Verdicts
	}
	if v := ask(); v[0] != meshproto.EndpointAllowed || v[1] != meshproto.EndpointDenied || v[2] != meshproto.EndpointDenied {
		t.Fatal(v)
	}
	_ = db.Close()
	for _, v := range ask() {
		if v != meshproto.EndpointUnknown {
			t.Fatal("a database failure read as", v)
		}
	}
}

// An edge that was away when something changed hears of it on its next watch.
func TestWatchReportsAChangeItMissed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "edge.token")
	h, c, _ := registryUnderTest(t, path)
	token, _ := os.ReadFile(path)
	watch := func(since string) (int, string) {
		w := post(h, meshproto.EndpointCheckPath+"?watch=1&since="+since, string(token), "")
		return w.Code, w.Header().Get(meshproto.EndpointVersionHeader)
	}
	code, v1 := watch("")
	if code != 204 || v1 == "" {
		t.Fatal(code, v1)
	}
	c.EndpointChanges.Notify()
	code, v2 := watch(v1)
	if code != 204 || v2 == v1 {
		t.Fatal("missed change not reported", code, v2)
	}
	done := make(chan int, 1)
	go func() { code, _ := watch(v2); done <- code }()
	select {
	case <-done:
		t.Fatal("answered with nothing changed")
	case <-time.After(50 * time.Millisecond):
	}
	c.EndpointChanges.Notify()
	select {
	case code := <-done:
		if code != 204 {
			t.Fatal(code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("not woken")
	}
}

// The answer says whether names are enforced now, and the list since when every
// edge is sure to.
func TestAnswerSaysWhatIsEnforced(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "edge.token")
	h, c, db := registryUnderTest(t, path)
	token, _ := os.ReadFile(path)
	for _, on := range []bool{false, true, false} {
		c.EdgeAsked()
		if err := c.EnforceNames(ctx, on); err != nil {
			t.Fatal(err)
		}
		var out meshproto.EndpointVerdicts
		w := post(h, meshproto.EndpointCheckPath, string(token), `{"Checks":[{"Meshnet":1}]}`)
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Enforced == nil || *out.Enforced != on {
			t.Fatalf("enforced %v: %s", on, w.Body)
		}
		list, err := c.ListEndpointNames(ctx)
		if err != nil || (list.EnforcedBy != nil) != on {
			t.Fatalf("enforced %v: %+v, %v", on, list, err)
		}
		if on {
			if left := time.Until(*list.EnforcedBy); left <= core.PublishGrantTTL-time.Minute || left > core.PublishGrantTTL+time.Second {
				t.Fatal(left)
			}
			old := strconv.FormatInt(time.Now().Add(-core.PublishGrantTTL).Unix(), 10)
			if err := db.SetSetting(ctx, "endpoint_domain_required_since", old); err != nil {
				t.Fatal(err)
			}
			if list, err := c.ListEndpointNames(ctx); err != nil || !list.Enforced || list.EnforcedBy != nil {
				t.Fatalf("still taking effect: %+v, %v", list, err)
			}
		}
	}
}

// The commands an administrator runs, against the server they run against.
func TestAddressCommands(t *testing.T) {
	ctx := context.Background()
	_, c, db := registryUnderTest(t, filepath.Join(t.TempDir(), "edge.token"))
	c.IPAM = core.NewMemIPAM()
	srv := httptest.NewServer(meshAdminAuth("operator", adminhttp.New(c, core.NewNotifier(), quiet)))
	defer srv.Close()
	flags := []string{"--admin", strings.TrimPrefix(srv.URL, "http://"), "--token", "operator"}
	run := func(cmd func([]string) int, want int, verb string, args ...string) {
		t.Helper()
		if got := cmd(append(append([]string{verb}, flags...), args...)); got != want {
			t.Fatalf("%s %v = %d, want %d", verb, args, got, want)
		}
	}
	var ids []string
	for i := byte(1); i <= 3; i++ {
		n, err := db.Upsert(ctx, &core.Node{Meshnet: 1, Approved: true, Name: "d", NodeKey: meshproto.NodeKey{i}, Overlay: netip.AddrFrom4([4]byte{100, 64, 0, i})})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, strconv.FormatInt(n.ID, 10))
	}
	ask := func(i byte, name string) error {
		return c.CheckEndpoint(ctx, meshproto.EndpointCheck{Meshnet: 1, Node: meshproto.NodeKey{i}, Claim: &meshproto.EndpointName{Name: name}})
	}
	run(runEndpoint, 1, "enforce") // no edge asks
	c.EdgeAsked()
	run(runEndpoint, 0, "enforce")
	if err := ask(1, "a.example"); err != nil {
		t.Fatal(err)
	}
	run(runEndpoint, 0, "list")
	run(runEndpoint, 0, "confirm", "A.example")
	run(runEndpoint, 1, "confirm", "a.example") // it is
	run(runEndpoint, 0, "assign", "a.example", ids[1])
	if ask(1, "a.example") == nil || ask(2, "a.example") != nil {
		t.Fatal("not assigned")
	}
	run(runEndpoint, 0, "reserve", "b.example")
	if ask(1, "b.example") == nil {
		t.Fatal("not reserved")
	}
	run(runEndpoint, 0, "release", "b.example")
	if err := ask(1, "b.example"); err != nil {
		t.Fatal(err)
	}
	run(runEndpoint, 0, "confirm", "--all")
	run(runEndpoint, 2, "confirm")
	run(runEndpoint, 2, "nonsense")

	run(runDevice, 0, "delete", ids[0])
	if ask(3, "b.example") == nil {
		t.Fatal("not kept for the deleted device")
	}
	run(runDevice, 0, "delete", "--release-addresses", ids[1])
	if err := ask(3, "a.example"); err != nil {
		t.Fatal("not released", err)
	}
	run(runDevice, 0, "revoke", ids[2])
	if _, err := c.Register(ctx, core.RegisterInput{Meshnet: 1, NodeKey: meshproto.NodeKey{3}, Name: "d"}); !errors.Is(err, core.ErrNodeKeyRevoked) {
		t.Fatal(err)
	}
	run(runEndpoint, 0, "stop-enforcing")
}
