package store

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/calabi-coord/internal/core"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

func registryCoord(s *Store) *core.Coordinator {
	return &core.Coordinator{Nodes: s, PlatformSettings: s, AuthKeys: core.NewMemAuthKeyStore()}
}

// enforce is an administrator turning ownership on.
func enforce(t *testing.T, c *core.Coordinator) {
	t.Helper()
	c.EdgeAsked()
	if err := c.EnforceNames(context.Background(), true); err != nil {
		t.Fatal(err)
	}
}

// claim is the device asking to open a name, recheck being on it already.
func claim(n *core.Node, name string) meshproto.EndpointCheck {
	return meshproto.EndpointCheck{Meshnet: int64(n.Meshnet), Node: n.NodeKey, Claim: &meshproto.EndpointName{Name: name}}
}

func recheck(n *core.Node, names ...string) meshproto.EndpointCheck {
	q := meshproto.EndpointCheck{Meshnet: int64(n.Meshnet), Node: n.NodeKey}
	for _, name := range names {
		q.Names = append(q.Names, meshproto.EndpointName{Name: name})
	}
	return q
}

func allowed(t *testing.T, c *core.Coordinator, q meshproto.EndpointCheck, what string) {
	t.Helper()
	if err := c.CheckEndpoint(context.Background(), q); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func conflict(t *testing.T, c *core.Coordinator, q meshproto.EndpointCheck, what string) {
	t.Helper()
	if err := c.CheckEndpoint(context.Background(), q); !errors.Is(err, core.ErrDomainConflict) {
		t.Fatalf("%s: %v", what, err)
	}
}

func listed(t *testing.T, c *core.Coordinator, name string) core.EndpointName {
	t.Helper()
	list, err := c.ListEndpointNames(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range list.Names {
		if n.Name == name {
			return n
		}
	}
	return core.EndpointName{}
}

func decide(t *testing.T, c *core.Coordinator, action, name string, node int64) {
	t.Helper()
	if err := c.EndpointNameAction(context.Background(), action, name, listed(t, c, name).Expected, node); err != nil {
		t.Fatalf("%s %s: %v", action, name, err)
	}
}

// reports is n reporting its tunnels, "type address" each, as a daemon does.
func reports(t *testing.T, s *Store, n *core.Node, tunnels ...string) {
	t.Helper()
	var list []core.Tunnel
	for _, tn := range tunnels {
		kind, addr, _ := strings.Cut(tn, " ")
		list = append(list, core.Tunnel{Name: tn, Type: kind, PublicAddr: addr, Status: "offline"})
	}
	if err := s.ReplaceTunnels(context.Background(), n.Meshnet, n.ID, list, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func addPublisher(t *testing.T, s *Store, i byte) *core.Node {
	t.Helper()
	n, err := s.Upsert(context.Background(), &core.Node{Meshnet: 1, Approved: true, Name: "device", NodeKey: key(i), Overlay: netip.AddrFrom4([4]byte{100, 64, 0, i})})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPersistentDomainOwnership(t *testing.T) {
	ctx := context.Background()
	dsn := "sqlite:" + filepath.ToSlash(filepath.Join(t.TempDir(), "registry.db"))
	open := func() (*Store, *core.Coordinator) {
		s, err := Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		return s, registryCoord(s)
	}
	s, c := open()
	enforce(t, c)
	first, second := addPublisher(t, s, 1), addPublisher(t, s, 2)
	allowed(t, c, claim(first, "Wiki.Example."), "first to ask")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, c = open()
	defer s.Close()
	conflict(t, c, claim(second, "wiki.example"), "other owner after restart")
	allowed(t, c, claim(first, "wiki.example"), "owner after restart")

	stale := listed(t, c, "wiki.example").Expected
	decide(t, c, "assign", "wiki.example", second.ID)
	if err := c.EndpointNameAction(ctx, "release", "wiki.example", stale, 0); !errors.Is(err, core.ErrNameChanged) {
		t.Fatal("stale admin action", err)
	}
	allowed(t, c, claim(second, "wiki.example"), "new owner")
	// Only the name that is not its own any more is lost.
	allowed(t, c, claim(first, "other.example"), "another name")
	err := c.CheckEndpoint(ctx, recheck(first, "other.example", "wiki.example"))
	var lost *core.NamesLostError
	if !errors.As(err, &lost) || len(lost.Names) != 1 || lost.Names[0] != "wiki.example" {
		t.Fatal("old route", err)
	}
	decide(t, c, "release", "wiki.example", 0)
	allowed(t, c, claim(first, "wiki.example"), "released name")
}

// Turning ownership on with a history: nobody loses the name it is on or
// is away from, and what is not certain is on the list.
func TestEnforcingStartsFromWhatDevicesReported(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	c := registryCoord(s)
	one, two := addPublisher(t, s, 1), addPublisher(t, s, 2)
	reports(t, s, one, "http wiki.example", "tcp Edge.Example:7001", "sni both.example", "http taken.example", "http ")
	reports(t, s, two, "http both.example", "udp edge.example:7001")
	// Until then nothing is looked at: an upgrade takes no name away.
	allowed(t, c, claim(two, "wiki.example"), "enforced by default")
	if e := listed(t, c, "wiki.example"); e.State != core.NamePending || e.Expected != "" {
		t.Fatalf("no preview: %+v", e)
	}
	decide(t, c, "assign", "taken.example", two.ID)

	if err := c.EnforceNames(ctx, true); !errors.Is(err, core.ErrNoEdgeAsks) {
		t.Fatal("enforced with no edge connected", err)
	}
	enforce(t, c)
	for _, name := range []string{"wiki.example", "tcp://edge.example:7001"} {
		conflict(t, c, claim(two, name), name+" of an offline device")
		allowed(t, c, claim(one, name), name+" back")
		if e := listed(t, c, name); e.State != core.NamePending || len(e.Devices) != 1 || e.Devices[0].ID != one.ID {
			t.Fatalf("%+v", e)
		}
	}
	allowed(t, c, claim(two, "udp://edge.example:7001"), "the same port over UDP is another name")
	conflict(t, c, claim(one, "taken.example"), "an administrator's decision")
	if e := listed(t, c, "both.example"); e.State != core.NameContested || len(e.Devices) != 2 {
		t.Fatalf("%+v", e)
	}
	conflict(t, c, claim(one, "both.example"), "contested, opened anew")
	allowed(t, c, recheck(one, "both.example"), "contested, but on it")
	decide(t, c, "assign", "both.example", one.ID)
	allowed(t, c, claim(one, "both.example"), "decided")
	conflict(t, c, recheck(two, "both.example"), "decided for the other")

	// From here a report proves nothing.
	reports(t, s, two, "http wiki.example")
	enforce(t, c)
	allowed(t, c, claim(one, "wiki.example"), "after another device's report")
	if n, err := c.ConfirmPendingNames(ctx); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	if e := listed(t, c, "wiki.example"); e.State != core.NameConfirmed {
		t.Fatalf("%+v", e)
	}
	decide(t, c, "reserve", "wiki.example", 0)
	conflict(t, c, recheck(one, "wiki.example"), "reserved")
	conflict(t, c, claim(one, "not a name"), "malformed")
}

// A name the edge picked lapses once nobody uses it; asked for by name it stays.
func TestAutomaticNamesLapse(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	c := registryCoord(s)
	enforce(t, c)
	one, two := addPublisher(t, s, 1), addPublisher(t, s, 2)
	auto := func(n *core.Node, name string) meshproto.EndpointCheck {
		q := claim(n, name)
		q.Claim.Auto = true
		return q
	}
	lapse := func(name string) {
		raw := listed(t, c, name).Expected
		var rec map[string]any
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			t.Fatal(err)
		}
		rec["u"] = time.Now().Add(-time.Minute).Unix()
		b, _ := json.Marshal(rec)
		if err := s.SetSetting(ctx, "endpoint_name:"+name, string(b)); err != nil {
			t.Fatal(err)
		}
	}
	allowed(t, c, auto(one, "t-1.example"), "picked")
	conflict(t, c, auto(two, "t-1.example"), "still leased")
	lapse("t-1.example")
	allowed(t, c, auto(two, "t-1.example"), "lapsed")
	lapse("t-1.example")
	if n, err := c.PurgeEndpointNames(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	allowed(t, c, auto(one, "t-2.example"), "picked")
	if n, err := c.ConfirmPendingNames(ctx); err != nil || n != 0 {
		t.Fatal("confirming all of them kept a leased name for good", n, err)
	}
	allowed(t, c, claim(one, "t-2.example"), "asked for by name")
	if e := listed(t, c, "t-2.example"); e.Until != nil {
		t.Fatal("still a lease")
	}
	allowed(t, c, auto(one, "t-2.example"), "again")
	if e := listed(t, c, "t-2.example"); e.Until != nil {
		t.Fatal("a lease again")
	}
}

// What becomes of a deleted device's names.
func TestDeletedDeviceNames(t *testing.T) {
	for _, enforced := range []bool{true, false} {
		t.Run(fmt.Sprintf("enforced=%v", enforced), func(t *testing.T) { testDeletedDeviceNames(t, enforced) })
	}
}

func testDeletedDeviceNames(t *testing.T, enforced bool) {
	ctx := context.Background()
	s := newTestStore(t)
	c := registryCoord(s)
	c.IPAM = core.NewMemIPAM()
	one, two := addPublisher(t, s, 1), addPublisher(t, s, 2)
	reports(t, s, one, "http a.example")
	if enforced {
		enforce(t, c)
	}
	remove := func(n *core.Node, opt core.RemoveNodeOptions) {
		t.Helper()
		if err := c.RemoveNode(ctx, n.Meshnet, n.ID, opt); err != nil {
			t.Fatal(err)
		}
	}
	remove(one, core.RemoveNodeOptions{})
	enforce(t, c)
	conflict(t, c, claim(two, "a.example"), "kept for the deleted device")
	if e := listed(t, c, "a.example"); len(e.Devices) != 1 || e.Devices[0].ID != 0 || e.Devices[0].Name != "device" {
		t.Fatalf("%+v", e)
	}
	if err := c.CheckEndpoint(ctx, claim(one, "a.example")); !errors.Is(err, core.ErrPublishDenied) {
		t.Fatal("deleted device", err)
	}
	again := addPublisher(t, s, 1) // same key, another id
	if again.ID == one.ID {
		t.Fatal("the test needs a new id")
	}
	allowed(t, c, claim(again, "a.example"), "joined again")
	remove(again, core.RemoveNodeOptions{ReleaseNames: true})
	allowed(t, c, claim(two, "a.example"), "released")
	remove(two, core.RemoveNodeOptions{RevokeKey: true})
	if e := listed(t, c, "a.example"); e.State != core.NameReserved {
		t.Fatalf("%+v", e)
	}
}

func TestRevokedKeyNeverJoinsAgain(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	keys := core.NewMemAuthKeyStore()
	c := registryCoord(s)
	c.AuthKeys, c.IPAM = keys, core.NewMemIPAM()
	enforce(t, c)
	join := func(i byte) (*core.Node, error) {
		n, err := c.Register(ctx, core.RegisterInput{Meshnet: 1, NodeKey: key(i), Name: "laptop"})
		return n, err
	}
	n, err := join(1)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetApproved(ctx, n.ID, true); err != nil {
		t.Fatal(err)
	}
	allowed(t, c, claim(n, "a.example"), "before")
	if err := c.RemoveNode(ctx, 1, n.ID, core.RemoveNodeOptions{RevokeKey: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := join(1); !errors.Is(err, core.ErrNodeKeyRevoked) {
		t.Fatal("a revoked key joined", err)
	}
	other, err := join(2)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetApproved(ctx, other.ID, true); err != nil {
		t.Fatal(err)
	}
	conflict(t, c, claim(other, "a.example"), "held for the administrator")
	decide(t, c, "assign", "a.example", other.ID)
	allowed(t, c, claim(other, "a.example"), "handed over")
	// Without a database a revocation would be forgotten on restart: refuse.
	mem := &core.Coordinator{Nodes: core.NewMemNodeStore(), PlatformSettings: core.NewMemPlatformSettingStore(), AuthKeys: keys, IPAM: core.NewMemIPAM()}
	if err := mem.RemoveNode(ctx, 1, 1, core.RemoveNodeOptions{RevokeKey: true}); err == nil || errors.Is(err, core.ErrNodeNotFound) {
		t.Fatal("revoked without a database", err)
	}
}

func TestRefusedDevices(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	c := registryCoord(s)
	enforce(t, c)
	n := addPublisher(t, s, 1)
	q := claim(n, "fresh.example")
	allowed(t, c, q, "approved")
	denied := func(what string) {
		t.Helper()
		if err := c.CheckEndpoint(ctx, q); !errors.Is(err, core.ErrPublishDenied) {
			t.Fatal(what, err)
		}
	}
	for _, setting := range []core.EndpointSettings{{Enabled: false}, {Enabled: true, DisabledNodeIDs: []int64{n.ID}}} {
		if _, err := c.SaveEndpointSettings(ctx, setting); err != nil {
			t.Fatal(err)
		}
		denied("blocked device accepted")
	}
	if _, err := c.SaveEndpointSettings(ctx, core.EndpointSettings{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetApproved(ctx, n.ID, false); err != nil {
		t.Fatal(err)
	}
	denied("unapproved device accepted")
}

func TestConcurrentDomainAcquisition(t *testing.T) {
	s := newTestStore(t)
	enforce(t, registryCoord(s))
	addPublisher(t, s, 1)
	addPublisher(t, s, 2)
	done := make(chan error, 2)
	for _, id := range []byte{1, 2} {
		go func() {
			done <- registryCoord(s).CheckEndpoint(context.Background(), claim(&core.Node{Meshnet: 1, NodeKey: key(id)}, "race.example"))
		}()
	}
	a, b := <-done, <-done
	if (a == nil) == (b == nil) {
		t.Fatal("expected exactly one owner", a, b)
	}
}

// A database that cannot answer is not a refusal: an edge ends sessions on one.
func TestDatabaseFailureIsNotARefusal(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	c := registryCoord(s)
	n := addPublisher(t, s, 1)
	q := meshproto.EndpointCheck{Meshnet: 1, Node: n.NodeKey}
	if err := c.CheckEndpoint(ctx, q); err != nil {
		t.Fatal(err)
	}
	unknown := q
	unknown.Node = key(9)
	if err := c.CheckEndpoint(ctx, unknown); !errors.Is(err, core.ErrPublishDenied) {
		t.Fatal("a deleted device is a refusal", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.CheckEndpoint(ctx, q); err == nil || errors.Is(err, core.ErrPublishDenied) || errors.Is(err, core.ErrDomainConflict) {
		t.Fatal("database failure reported as", err)
	}
	if _, _, err := c.EdgeAccess(ctx, n); err == nil {
		t.Fatal("no error for a grant that could not be decided")
	}
}

// The grant tells edges whether ownership is enforced, both ways.
func TestGrantCarriesDomainEnforcement(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	c := registryCoord(s)
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	c.RelayGrants = &core.SigningRelayGrantIssuer{Key: priv}
	n := addPublisher(t, s, 1)
	c.EdgeAsked()
	for _, on := range []bool{false, true, false} {
		if err := c.EnforceNames(ctx, on); err != nil {
			t.Fatal(err)
		}
		_, grant, err := c.EdgeAccess(ctx, n)
		if err != nil {
			t.Fatal(err)
		}
		g, err := meshproto.VerifyPublishGrant(pub, grant, time.Now())
		if err != nil || g.DomainsRequired != on {
			t.Fatalf("enforced %v: required = %v, %v", on, g.DomainsRequired, err)
		}
	}
}

// A lost device takes no address with it that another one is on, also before
// enforcement: then only what both reported says whose it is.
func TestRevokingOneOfTwoReporters(t *testing.T) {
	s := newTestStore(t)
	c := registryCoord(s)
	c.IPAM = core.NewMemIPAM()
	one, two := addPublisher(t, s, 1), addPublisher(t, s, 2)
	reports(t, s, one, "http shared.example", "http own.example")
	reports(t, s, two, "http shared.example")
	if err := c.RemoveNode(context.Background(), 1, one.ID, core.RemoveNodeOptions{RevokeKey: true}); err != nil {
		t.Fatal(err)
	}
	enforce(t, c)
	if e := listed(t, c, "shared.example"); e.State != core.NamePending || len(e.Devices) != 1 || e.Devices[0].ID != two.ID {
		t.Fatalf("%+v", e)
	}
	allowed(t, c, recheck(two, "shared.example"), "the other device stays on")
	conflict(t, c, claim(two, "own.example"), "held for the administrator")

	// Once enforced, a report counts for nothing: a deleted device cannot have
	// put a name on record by naming it.
	reports(t, s, two, "http made-up.example")
	if err := c.RemoveNode(context.Background(), 1, two.ID, core.RemoveNodeOptions{}); err != nil {
		t.Fatal(err)
	}
	allowed(t, c, claim(addPublisher(t, s, 3), "made-up.example"), "only reported")
}
