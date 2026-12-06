package core

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"testing"
)

func TestCheckPortAccessUsesInboundRules(t *testing.T) {
	ctx := context.Background()
	c := newTestCoord()
	c.ACL = NewMemACLStore()
	for i, name := range []string{"a", "b"} {
		if _, err := c.Register(ctx, RegisterInput{Meshnet: 1, Name: name, NodeKey: key(byte(i + 1))}); err != nil {
			t.Fatal(err)
		}
	}
	doc := &ACLPolicy{ACLs: []ACLRule{
		{Action: "accept", Src: []string{"a"}, Dst: []string{"b"}, Ports: []string{"udp:5432"}},
		{Action: "accept", Src: []string{"a"}, Dst: []string{"b"}, Ports: []string{"tcp:5400-5500"}},
		{Action: "accept", Src: []string{"a"}, Dst: []string{"b:443"}},
	}}
	for _, tc := range []struct {
		name, src, dst, proto string
		port, rule            int
	}{
		{"tcp range skips udp rule", "a", "b", "tcp", 5432, 1},
		{"udp matches earlier rule", "a", "b", "udp", 5432, 0},
		{"reverse direction denied", "b", "a", "tcp", 5432, -1},
		{"outside ranges denied", "a", "b", "tcp", 5501, -1},
		{"legacy destination port", "a", "b", "udp", 443, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := c.CheckPortAccess(ctx, 1, tc.src, tc.dst, doc, tc.proto, tc.port)
			if err != nil {
				t.Fatal(err)
			}
			if got.Transport == nil || got.Transport.Rule != tc.rule || got.Transport.Allowed != (tc.rule >= 0) {
				t.Fatalf("transport = %+v, want rule %d", got.Transport, tc.rule)
			}
		})
	}
}

func TestPreviewACLReportsPortChangesWithUnchangedDevicePairs(t *testing.T) {
	ctx := context.Background()
	c := newTestCoord()
	store := NewMemACLStore()
	c.ACL = store
	for i, name := range []string{"a", "b"} {
		if _, err := c.Register(ctx, RegisterInput{Meshnet: 1, Name: name, NodeKey: key(byte(i + 1))}); err != nil {
			t.Fatal(err)
		}
	}
	before := ACLPolicy{ACLs: []ACLRule{
		{Action: "accept", Src: []string{"a"}, Dst: []string{"b"}, Ports: []string{"tcp:1-100", "tcp:90-110", "udp:53"}},
	}}
	if err := store.SetACL(ctx, 1, before); err != nil {
		t.Fatal(err)
	}
	after := ACLPolicy{ACLs: []ACLRule{
		{Action: "accept", Src: []string{"a"}, Dst: []string{"b"}, Ports: []string{"tcp:50-120"}},
	}}
	got, err := c.PreviewACL(ctx, 1, after)
	if err != nil {
		t.Fatal(err)
	}
	wantAdded := []AccessChange{{Src: "a", Dst: "b", PortRange: PortRange{First: 111, Last: 120, Proto: "tcp"}}}
	wantRemoved := []AccessChange{
		{Src: "a", Dst: "b", PortRange: PortRange{First: 1, Last: 49, Proto: "tcp"}},
		{Src: "a", Dst: "b", PortRange: PortRange{First: 53, Last: 53, Proto: "udp"}},
	}
	if got.Unchanged != 1 || got.Traffic == nil ||
		got.Traffic.AddedCount != len(wantAdded) || got.Traffic.RemovedCount != len(wantRemoved) ||
		!slices.Equal(got.Traffic.Added, wantAdded) || !slices.Equal(got.Traffic.Removed, wantRemoved) {
		t.Fatalf("preview = %+v, traffic = %+v", got, got.Traffic)
	}
}

func TestPreviewACLReportsRemoteLoginGrantWithDefaultNetworkAccess(t *testing.T) {
	ctx := context.Background()
	c := newTestCoord()
	store := NewMemACLStore()
	c.ACL = store
	if _, err := c.Register(ctx, RegisterInput{Meshnet: 1, Name: "laptop", NodeKey: key(1), OwnerUserID: 17, OS: "darwin"}); err != nil {
		t.Fatal(err)
	}
	windows, err := c.Register(ctx, RegisterInput{Meshnet: 1, Name: "windows", NodeKey: key(2), OwnerUserID: 23, OS: "windows"})
	if err != nil {
		t.Fatal(err)
	}
	defaultAccess := ACLRule{Action: "accept", Src: []string{"*"}, Dst: []string{"*"}, Ports: []string{"*"}}
	grant := ACLRule{Action: "accept", Src: []string{"user:17"}, Dst: []string{deviceSelector(windows)}, Ports: []string{"tcp:3389"}}
	granted := ACLPolicy{ACLs: []ACLRule{defaultAccess, grant}}
	want := []AccessChange{{Src: "laptop", Dst: "windows", PortRange: PortRange{First: 3389, Last: 3389, Proto: "tcp"}}}

	added, err := c.PreviewACL(ctx, 1, granted)
	if err != nil || added.Traffic == nil || added.Traffic.AddedCount+added.Traffic.RemovedCount != 0 ||
		added.RemoteLogin == nil || added.RemoteLogin.AddedCount != 1 || !slices.Equal(added.RemoteLogin.Added, want) {
		t.Fatalf("grant preview = %+v, traffic = %+v, grants = %+v, error = %v", added, added.Traffic, added.RemoteLogin, err)
	}
	if err := store.SetACL(ctx, 1, granted); err != nil {
		t.Fatal(err)
	}
	removed, err := c.PreviewACL(ctx, 1, ACLPolicy{ACLs: []ACLRule{defaultAccess}})
	if err != nil || removed.Traffic == nil || removed.Traffic.AddedCount+removed.Traffic.RemovedCount != 0 ||
		removed.RemoteLogin == nil || removed.RemoteLogin.RemovedCount != 1 || !slices.Equal(removed.RemoteLogin.Removed, want) {
		t.Fatalf("revoke preview = %+v, traffic = %+v, grants = %+v, error = %v", removed, removed.Traffic, removed.RemoteLogin, err)
	}
}

func TestCheckPortAccessOnlyResolvesConfirmedServices(t *testing.T) {
	c, ctx := serviceCoord(t)
	if _, err := c.Register(ctx, RegisterInput{Meshnet: 1, Name: "a", NodeKey: key(1)}); err != nil {
		t.Fatal(err)
	}
	b, err := c.Register(ctx, RegisterInput{Meshnet: 1, Name: "b", NodeKey: key(2),
		DeclaredServices: []Service{{Name: "postgres", Proto: "tcp", Port: 5432}}})
	if err != nil {
		t.Fatal(err)
	}
	doc := &ACLPolicy{ACLs: []ACLRule{
		{Action: "accept", Src: []string{"a"}, Dst: []string{"b"}, Ports: []string{"svc:postgres"}},
	}}
	check := func(allowed bool, reason string) {
		t.Helper()
		got, err := c.CheckPortAccess(ctx, 1, "a", "b", doc, "tcp", 5432)
		if err != nil || got.Transport == nil || got.Transport.Allowed != allowed || got.Transport.Reason != reason {
			t.Fatalf("transport = %+v, err = %v, want allowed=%v reason=%s", got.Transport, err, allowed, reason)
		}
	}
	check(false, "no_match")
	svc, ok := svcNamed(t, c, 1, b.ID, "postgres")
	if !ok {
		t.Fatal("missing declared service")
	}
	if _, err := c.SetServiceApproved(ctx, 1, svc.ID, true); err != nil {
		t.Fatal(err)
	}
	check(true, "rule")
	if _, err := c.SetNodeApproved(ctx, 1, b.ID, false); err != nil {
		t.Fatal(err)
	}
	check(false, "pending")
}

func TestPreviewACLCountsChangesBeyondTheSample(t *testing.T) {
	nodes := make([]*Node, 10)
	for i := range nodes {
		nodes[i] = &Node{ID: int64(i + 1), Approved: true, Overlay: netip.AddrFrom4([4]byte{100, 64, 0, byte(i + 1)})}
	}
	after := &ACLPolicy{ACLs: []ACLRule{
		{Action: "accept", Src: []string{"*"}, Dst: []string{"*"}, Ports: []string{"tcp:1-65534"}},
	}}
	got, err := diffACLTraffic(context.Background(), nodes, nil, after)
	if err != nil {
		t.Fatal(err)
	}
	// Every direction loses TCP/65535, all UDP, ICMP, and other IP protocols.
	if got.RemovedCount != 360 || len(got.Removed) != maxAccessChanges || got.AddedCount != 0 {
		t.Fatalf("removed count/sample = %d/%d, added = %d", got.RemovedCount, len(got.Removed), got.AddedCount)
	}
	for i, want := range []PortRange{
		{First: 65535, Last: 65535, Proto: "tcp"},
		{First: 1, Last: 65535, Proto: "udp"},
		{Proto: "icmp"},
		{Proto: "other"},
	} {
		if got.Removed[i].PortRange != want {
			t.Fatalf("range %d = %+v, want %+v", i, got.Removed[i].PortRange, want)
		}
	}
}

func allowAllDoc() ACLPolicy {
	return ACLPolicy{ACLs: []ACLRule{{Action: "accept", Src: []string{"*"}, Dst: []string{"*"}, Ports: []string{"*"}}}}
}

// The case the preview exists for: a meshnet running on the allow-all default
// saves its first restrictive rule. Every pair it no longer covers shows up as
// "removed" — that count is what an admin needs to see BEFORE saving.
func TestDiffPoliciesShowsWhatAFirstRuleCuts(t *testing.T) {
	nodes := []*Node{
		{ID: 1, Name: "laptop", Tags: []string{"tag:laptop"}},
		{ID: 2, Name: "db", Tags: []string{"tag:server"}},
		{ID: 3, Name: "ci", Tags: []string{"tag:server"}},
	}
	// From allow-all (before == nil) to "laptops may reach servers".
	after := ACLPolicy{ACLs: []ACLRule{
		{Action: "accept", Src: []string{"tag:laptop"}, Dst: []string{"tag:server"}},
	}}
	d := DiffPolicies(nodes, nil, after)

	if d.Nodes != 3 || d.TotalPairs != 3 {
		t.Fatalf("nodes=%d pairs=%d, want 3/3", d.Nodes, d.TotalPairs)
	}
	// db↔ci is the pair that loses reachability (both servers, no rule covers it).
	if len(d.Removed) != 1 || d.Removed[0].AName != "db" || d.Removed[0].BName != "ci" {
		t.Fatalf("removed = %+v, want just db↔ci", d.Removed)
	}
	if len(d.Added) != 0 {
		t.Fatalf("added = %+v, want none (allow-all already had everything)", d.Added)
	}
	if d.Unchanged != 2 {
		t.Fatalf("unchanged = %d, want 2 (laptop↔db, laptop↔ci)", d.Unchanged)
	}
}

// Loosening a policy reports gains, and the pair list names both ends so the UI
// can say WHICH connections change, not just how many.
func TestDiffPoliciesReportsAdded(t *testing.T) {
	nodes := []*Node{{ID: 1, Name: "a"}, {ID: 2, Name: "b"}}
	before := ACLPolicy{ACLs: []ACLRule{{Action: "accept", Src: []string{"a"}, Dst: []string{"a"}}}}
	d := DiffPolicies(nodes, &before, allowAllDoc())
	if len(d.Added) != 1 || d.Added[0].AName != "a" || d.Added[0].BName != "b" {
		t.Fatalf("added = %+v, want a↔b", d.Added)
	}
	if len(d.Removed) != 0 {
		t.Fatalf("removed = %+v, want none", d.Removed)
	}
}

// A disabled node is already out of every netmap, so it must not inflate the
// "connections cut" number with links that don't exist.
func TestDiffPoliciesIgnoresDisabledNodes(t *testing.T) {
	nodes := []*Node{
		{ID: 1, Name: "a"},
		{ID: 2, Name: "b"},
		{ID: 3, Name: "parked", Disabled: true},
	}
	d := DiffPolicies(nodes, nil, ACLPolicy{ACLs: []ACLRule{
		{Action: "accept", Src: []string{"a"}, Dst: []string{"b"}},
	}})
	if d.Nodes != 2 || d.TotalPairs != 1 {
		t.Fatalf("nodes=%d pairs=%d, want 2/1 (parked node excluded)", d.Nodes, d.TotalPairs)
	}
	if len(d.Removed) != 0 {
		t.Fatalf("removed = %+v, want none", d.Removed)
	}
}

// An identical policy changes nothing — the preview must not cry wolf on a
// re-save (the console re-saves the same doc all the time).
func TestDiffPoliciesNoopEdit(t *testing.T) {
	nodes := []*Node{{ID: 1, Name: "a"}, {ID: 2, Name: "b"}, {ID: 3, Name: "c"}}
	p := allowAllDoc()
	d := DiffPolicies(nodes, &p, p)
	if len(d.Added)+len(d.Removed) != 0 || d.Unchanged != 3 {
		t.Fatalf("noop edit reported changes: %+v", d)
	}
}

// The checker names the rule that decided the answer, and is honest that the
// netmap layer is undirected: a one-way rule still opens the pair both ways
// (directional enforcement is the node-side packet filter's).
func TestCheckAccessNamesTheRuleAndIsHonestAboutDirection(t *testing.T) {
	c := newTestCoord()
	store := NewMemACLStore()
	c.ACL = store
	ctx := context.Background()
	laptop, _ := c.Register(ctx, RegisterInput{Meshnet: 1, Name: "laptop", NodeKey: key(1), Tags: []string{"tag:laptop"}})
	_, _ = c.Register(ctx, RegisterInput{Meshnet: 1, Name: "db", NodeKey: key(2), Tags: []string{"tag:server"}})
	_ = laptop

	doc := ACLPolicy{ACLs: []ACLRule{
		{Action: "accept", Src: []string{"nobody"}, Dst: []string{"nobody"}},
		{Action: "accept", Src: []string{"tag:laptop"}, Dst: []string{"tag:server"}},
	}}
	if err := store.SetACL(ctx, 1, doc); err != nil {
		t.Fatal(err)
	}

	got, err := c.CheckAccess(ctx, 1, "laptop", "db", nil) // nil = what's live
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !got.Forward || got.ForwardRule != 1 {
		t.Fatalf("forward = %v rule %d, want true via rule 1", got.Forward, got.ForwardRule)
	}
	if got.Reverse || got.ReverseRule != -1 {
		t.Fatalf("reverse = %v rule %d, want no matching rule", got.Reverse, got.ReverseRule)
	}
	// No reverse rule, yet the pair IS reachable — that's the undirected netmap
	// layer, and the UI has to say so.
	if !got.Reachable {
		t.Fatal("pair should be reachable: the netmap layer is undirected")
	}

	// Unknown node names are an error, not a silent "denied".
	if _, err := c.CheckAccess(ctx, 1, "laptop", "ghost", nil); err == nil {
		t.Fatal("unknown dst should error")
	}

	// Overlay IP and device:<id> selectors also resolve the node unambiguously.
	var laptopNode, dbNode *Node
	nodes, _ := c.Nodes.ListMeshnet(ctx, 1)
	for _, n := range nodes {
		if n.Name == "laptop" {
			laptopNode = n
		} else if n.Name == "db" {
			dbNode = n
		}
	}
	byIP, err := c.CheckAccess(ctx, 1, laptopNode.Overlay.String(), dbNode.Overlay.String(), nil)
	if err != nil {
		t.Fatalf("check by overlay IP: %v", err)
	}
	if !byIP.Forward || byIP.ForwardRule != 1 || byIP.SrcName != "laptop" || byIP.DstName != "db" {
		t.Fatalf("byIP = %+v, want laptop->db rule 1", byIP)
	}
	byID, err := c.CheckAccess(ctx, 1, fmt.Sprintf("device:%d", laptopNode.ID), fmt.Sprintf("device:%d", dbNode.ID), nil)
	if err != nil {
		t.Fatalf("check by device id: %v", err)
	}
	if !byID.Forward || byID.ForwardRule != 1 {
		t.Fatalf("byID = %+v, want forward rule 1", byID)
	}
}

// With no stored doc the meshnet runs allow-all, and the checker says so
// (reachable, with no rule to point at).
func TestCheckAccessAllowAllDefault(t *testing.T) {
	c := newTestCoord()
	c.ACL = NewMemACLStore()
	ctx := context.Background()
	_, _ = c.Register(ctx, RegisterInput{Meshnet: 1, Name: "a", NodeKey: key(1)})
	_, _ = c.Register(ctx, RegisterInput{Meshnet: 1, Name: "b", NodeKey: key(2)})

	got, err := c.CheckAccess(ctx, 1, "a", "b", nil)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !got.Reachable || !got.Forward || got.ForwardRule != -1 {
		t.Fatalf("allow-all default = %+v, want reachable with no rule index", got)
	}
}

// PreviewACL compares against what the meshnet runs on right now, not against
// an empty policy.
func TestPreviewACLUsesLiveBaseline(t *testing.T) {
	c := newTestCoord()
	store := NewMemACLStore()
	c.ACL = store
	ctx := context.Background()
	_, _ = c.Register(ctx, RegisterInput{Meshnet: 1, Name: "a", NodeKey: key(1)})
	_, _ = c.Register(ctx, RegisterInput{Meshnet: 1, Name: "b", NodeKey: key(2)})
	if err := store.SetACL(ctx, 1, allowAllDoc()); err != nil {
		t.Fatal(err)
	}

	// Narrowing to a rule that covers nothing cuts the only pair.
	d, err := c.PreviewACL(ctx, 1, ACLPolicy{ACLs: []ACLRule{
		{Action: "accept", Src: []string{"a"}, Dst: []string{"a"}},
	}})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(d.Removed) != 1 {
		t.Fatalf("removed = %+v, want the a↔b pair", d.Removed)
	}
}

// SaveACL is the single write path: it validates, stores, and records history.
// A refused document must leave BOTH the live policy and the history untouched
// — a history that contains versions which were never live would be worse than
// no history at all.
func TestSaveACLRecordsHistoryAndRejectsInvalid(t *testing.T) {
	c := newTestCoord()
	c.ACL = NewMemACLStore()
	revs := NewMemACLRevisionStore()
	c.ACLRevisions = revs
	ctx := context.Background()

	first := allowAllDoc()
	if err := c.SaveACL(ctx, 1, first, "user:42"); err != nil {
		t.Fatalf("save: %v", err)
	}
	second := ACLPolicy{ACLs: []ACLRule{{Action: "accept", Src: []string{"a"}, Dst: []string{"b"}, Ports: []string{"*"}}}}
	if err := c.SaveACL(ctx, 1, second, "admin:7"); err != nil {
		t.Fatalf("save 2: %v", err)
	}

	// An empty doc is refused (the deny-all trap) and wrapped so the HTTP layer
	// can answer 400 rather than 500.
	err := c.SaveACL(ctx, 1, ACLPolicy{}, "user:42")
	if !errors.Is(err, ErrInvalidACL) {
		t.Fatalf("empty doc err = %v, want ErrInvalidACL", err)
	}

	got, err := c.ACLRevisionsFor(ctx, 1, 20)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("revisions = %d, want 2 (the refused save must not be recorded)", len(got))
	}
	if len(got[0].Policy.ACLs) != 1 || got[0].Actor != "admin:7" {
		t.Fatalf("newest revision = %+v, want the second save first", got[0])
	}
	if got[1].Actor != "user:42" {
		t.Fatalf("oldest revision actor = %q, want user:42", got[1].Actor)
	}
	// The live policy is the last accepted one, not the refused one.
	live, ok, _ := c.ACL.GetACL(ctx, 1)
	if !ok || len(live.ACLs) != 1 {
		t.Fatalf("live policy = %+v ok=%v, want the second doc", live, ok)
	}
	// limit caps the list.
	if got, _ := c.ACLRevisionsFor(ctx, 1, 1); len(got) != 1 {
		t.Fatalf("limit=1 returned %d", len(got))
	}
}

// History is optional: a coordinator with no revision store still saves rules.
func TestSaveACLWithoutRevisionStore(t *testing.T) {
	c := newTestCoord()
	c.ACL = NewMemACLStore()
	ctx := context.Background()
	if err := c.SaveACL(ctx, 1, allowAllDoc(), ""); err != nil {
		t.Fatalf("save without history: %v", err)
	}
	revs, err := c.ACLRevisionsFor(ctx, 1, 10)
	if err != nil || len(revs) != 0 {
		t.Fatalf("revisions = %v err = %v, want empty", revs, err)
	}
}
