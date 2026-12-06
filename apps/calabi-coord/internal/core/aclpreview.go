package core

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
)

// Answering "what will this ACL edit actually do?" before it is saved, and
// "why can/can't A reach B?" after it is. Both run the SAME matcher the netmap
// filter runs (MemPolicy), so a preview can't drift from the enforcement — the
// failure mode of a hand-written simulator is that it agrees with the real
// filter right up until the day it matters.
//
// The original pair fields report netmap visibility. Transport checks and
// changes additionally use the inbound packet filter, with a specific direction.

// ReachPair is one node pair whose reachability changed.
type ReachPair struct {
	AID   int64  `json:"a_id"`
	AName string `json:"a_name"`
	BID   int64  `json:"b_id"`
	BName string `json:"b_name"`
}

// ACLDiff is what an edit would change, in node pairs.
type ACLDiff struct {
	Nodes               int             `json:"nodes"`
	TotalPairs          int             `json:"total_pairs"`
	Added               []ReachPair     `json:"added"`     // newly reachable
	Removed             []ReachPair     `json:"removed"`   // cut by this edit
	Unchanged           int             `json:"unchanged"` // pairs whose reachability is untouched
	Traffic             *ACLTrafficDiff `json:"traffic,omitempty"`
	RemoteLogin         *ACLTrafficDiff `json:"remote_login,omitempty"`
	FirstConfiguration  bool            `json:"first_configuration,omitempty"`
	Baseline            string          `json:"baseline"`
	IncompatibleDevices []string        `json:"incompatible_devices,omitempty"`
}

// AccessCheck explains one src→dst question against a policy.
type AccessCheck struct {
	SrcName string `json:"src"`
	DstName string `json:"dst"`
	// Forward/Reverse report whether a rule permits that direction, and which
	// rule (index into the doc's acls, -1 when none matched).
	Forward     bool `json:"forward"`
	ForwardRule int  `json:"forward_rule"`
	Reverse     bool `json:"reverse"`
	ReverseRule int  `json:"reverse_rule"`
	// Reachable is the EFFECTIVE answer at the netmap layer: undirected, so
	// either direction matching opens the pair (see the note above).
	Reachable bool             `json:"reachable"`
	Transport *AccessTransport `json:"transport,omitempty"`
}

// reachable reports whether the pair is mutually visible under p (nil = the
// allow-all default: no stored doc and no policy file).
func reachable(p *ACLPolicy, a, b *Node) bool {
	if p == nil {
		return true
	}
	m := MemPolicy{Policy: *p}
	return m.canReach(a, b) || m.canReach(b, a)
}

// matchingRule returns the index of the first accept rule permitting src→dst,
// or -1. Nil policy = allow-all, reported as rule -1 (there is no document to
// point at).
func matchingRule(p *ACLPolicy, src, dst *Node) int {
	if p == nil {
		return -1
	}
	for i, r := range p.ACLs {
		if !strings.EqualFold(strings.TrimSpace(r.Action), "accept") {
			continue
		}
		if matchAny(r.Src, src, p.Groups) && matchDst(r.Dst, src, dst, p.Groups) {
			return i
		}
	}
	return -1
}

// DiffPolicies reports what changes between two policies over a node set: which
// pairs gain reachability and which LOSE it. `before` nil means the meshnet
// currently runs on the allow-all default (no stored doc, no policy file) — the
// case where the first save is most likely to cut everything by surprise.
//
// Pairs are unordered (i<j) because the netmap layer is undirected. Disabled
// nodes are skipped: they are already out of every netmap, so counting them
// would inflate the "cut" number with connections that don't exist.
func DiffPolicies(nodes []*Node, before *ACLPolicy, after ACLPolicy) ACLDiff {
	active := make([]*Node, 0, len(nodes))
	for _, n := range nodes {
		if n != nil && !n.Disabled {
			active = append(active, n)
		}
	}
	sort.Slice(active, func(i, j int) bool { return active[i].ID < active[j].ID })

	d := ACLDiff{Nodes: len(active)}
	for i := 0; i < len(active); i++ {
		for j := i + 1; j < len(active); j++ {
			a, b := active[i], active[j]
			d.TotalPairs++
			was := reachable(before, a, b)
			now := reachable(&after, a, b)
			switch {
			case was == now:
				d.Unchanged++
			case now:
				d.Added = append(d.Added, pairOf(a, b))
			default:
				d.Removed = append(d.Removed, pairOf(a, b))
			}
		}
	}
	return d
}

func pairOf(a, b *Node) ReachPair {
	return ReachPair{AID: a.ID, AName: a.Name, BID: b.ID, BName: b.Name}
}

// PreviewACL computes what saving `doc` would do to the caller's meshnet. The
// baseline is what the meshnet runs on RIGHT NOW: its stored doc, else the
// policy file, else the allow-all default (see currentPolicy).
func (c *Coordinator) PreviewACL(ctx context.Context, t MeshnetID, doc ACLPolicy) (ACLDiff, error) {
	nodes, err := c.nodesWithServices(ctx, t)
	if err != nil {
		return ACLDiff{}, err
	}
	before, err := c.currentPolicy(ctx, t)
	if err != nil {
		return ACLDiff{}, err
	}
	diff := DiffPolicies(nodes, before, doc)
	diff.FirstConfiguration = before == nil
	diff.Baseline = "allow_rules"
	if hasFullMeshAllow(&doc) {
		diff.Baseline = "allow_all"
	}
	if hasACLAction(&doc, "deny") || hasICMPRule(&doc) {
		if err := ValidateACLPolicy(doc); err != nil {
			return ACLDiff{}, fmt.Errorf("%w: %s", ErrInvalidACL, err)
		}
		diff.IncompatibleDevices, err = incompatibleACLDevices(ctx, nodes, &doc)
		if err != nil {
			return ACLDiff{}, fmt.Errorf("%w: %s", ErrInvalidACL, err)
		}
	}
	diff.Traffic, err = diffACLTraffic(ctx, nodes, before, &doc)
	if err == nil {
		diff.RemoteLogin, err = diffRemoteLogin(ctx, nodes, before, &doc)
	}
	return diff, err
}

// CheckAccess answers "can src reach dst" for two nodes named in the meshnet.
// doc is the policy to evaluate — pass nil to ask about what is live now.
func (c *Coordinator) CheckAccess(ctx context.Context, t MeshnetID, srcName, dstName string, doc *ACLPolicy) (AccessCheck, error) {
	return c.checkAccess(ctx, t, srcName, dstName, doc, nil)
}

func (c *Coordinator) CheckPortAccess(ctx context.Context, t MeshnetID, srcName, dstName string, doc *ACLPolicy, protocol string, port int) (AccessCheck, error) {
	valid := (protocol == "tcp" || protocol == "udp") && port >= 1 && port <= 65535
	if !valid && (protocol != "icmp" || port != 0) {
		return AccessCheck{}, ErrInvalidAccessPort
	}
	target := &AccessTransport{Protocol: protocol, Port: uint16(port), Rule: -1}
	return c.checkAccess(ctx, t, srcName, dstName, doc, target)
}

func (c *Coordinator) checkAccess(ctx context.Context, t MeshnetID, srcName, dstName string, doc *ACLPolicy, target *AccessTransport) (AccessCheck, error) {
	nodes, err := c.nodesWithServices(ctx, t)
	if err != nil {
		return AccessCheck{}, err
	}
	src := findNodeByName(nodes, srcName)
	dst := findNodeByName(nodes, dstName)
	if src == nil {
		return AccessCheck{}, fmt.Errorf("%w: %q", ErrNodeNotFound, srcName)
	}
	if dst == nil {
		return AccessCheck{}, fmt.Errorf("%w: %q", ErrNodeNotFound, dstName)
	}
	live := doc == nil
	if live {
		if doc, err = c.currentPolicy(ctx, t); err != nil {
			return AccessCheck{}, err
		}
	}
	fwd := matchingRule(doc, src, dst)
	rev := matchingRule(doc, dst, src)
	if target != nil {
		checkTransport(nodes, src, dst, doc, live, target)
	}
	return AccessCheck{
		SrcName:     src.Name,
		DstName:     dst.Name,
		Forward:     doc == nil || fwd >= 0,
		ForwardRule: fwd,
		Reverse:     doc == nil || rev >= 0,
		ReverseRule: rev,
		Reachable:   reachable(doc, src, dst),
		Transport:   target,
	}, nil
}

// currentPolicy returns the document the meshnet runs on: its stored doc, else
// the one the netmap filter falls back to (the policy file, when one is
// configured). nil only for the allow-all default. A store read error is an
// error here, not a fallback: a preview that quietly compares against the wrong
// baseline would tell the admin the opposite of the truth, and a packet filter
// compiled from the file could open ports the meshnet's own doc closes.
func (c *Coordinator) currentPolicy(ctx context.Context, t MeshnetID) (*ACLPolicy, error) {
	if c.ACL != nil {
		doc, ok, err := c.ACL.GetACL(ctx, t)
		if err != nil {
			return nil, fmt.Errorf("core: read acl: %w", err)
		}
		if ok {
			return &doc, nil
		}
	}
	return policyDocument(c.Policy)
}

// policyDocument returns the document p enforces for a meshnet with no stored
// doc. nil = allow-all.
//
// It is what keeps the packet filter, the checker and the preview on the SAME
// document the peer list was cut with. They used to read the ACL store alone,
// so a meshnet on CALABI_COORD_POLICY_FILE got the file's peers and an
// allow-all filter: every port open, from everywhere.
//
// A PolicyStore not listed here is an error, not nil. nil compiles to "every
// port from everywhere", so defaulting to it would reopen that hole, silently,
// for whatever policy source is added next.
func policyDocument(p PolicyStore) (*ACLPolicy, error) {
	switch p := p.(type) {
	case nil, AllowAllPolicy:
		return nil, nil
	case ACLFilter:
		// Its store is c.ACL, already read by currentPolicy; what is left is
		// the default it falls back to.
		return policyDocument(p.Fallback)
	case *ReloadablePolicy:
		// Never nil, even when the file failed to load: that is an EMPTY doc
		// (deny-all), and has to stay one here.
		doc := p.Doc()
		return &doc, nil
	case MemPolicy:
		return &p.Policy, nil
	}
	return nil, fmt.Errorf("core: cannot tell which ACL document %T enforces", p)
}

func findNodeByName(nodes []*Node, raw string) *Node {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	// Exact device:<id> selector (unambiguous even when multiple devices share a name).
	if strings.HasPrefix(strings.ToLower(trimmed), "device:") {
		if id, err := strconv.ParseInt(strings.TrimSpace(trimmed[len("device:"):]), 10, 64); err == nil && id > 0 {
			for _, n := range nodes {
				if n.ID == id {
					return n
				}
			}
			return nil
		}
	}
	// Exact overlay IP match (e.g. "100.64.0.5").
	if addr, err := netip.ParseAddr(trimmed); err == nil {
		for _, n := range nodes {
			if n.Overlay.IsValid() && n.Overlay == addr {
				return n
			}
		}
	}
	name := NormalizeNodeName(trimmed)
	for _, n := range nodes {
		if NormalizeNodeName(n.Name) == name {
			return n
		}
	}
	return nil
}
