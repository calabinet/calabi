// Package store is the PLATFORM (SaaS) NodeStore: an ent/DB-backed
// implementation of core.NodeStore over a calabi-coord-owned mesh_nodes table.
// It lives under internal/platform so the deployment-agnostic core and
// the self-hosted coordinator never link ent — a self-hosted coordinator keeps the in-memory
// NodeStore. The DB is the durable registry behind admin visibility, seat
// billing, and console.
package store

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"time"

	"github.com/calabinet/calabi/apps/calabi-coord/internal/core"
	"github.com/calabinet/calabi/apps/calabi-coord/internal/platform/store/ent"
	"github.com/calabinet/calabi/apps/calabi-coord/internal/platform/store/ent/meshacl"
	"github.com/calabinet/calabi/apps/calabi-coord/internal/platform/store/ent/meshaclrevision"
	"github.com/calabinet/calabi/apps/calabi-coord/internal/platform/store/ent/meshnode"
	"github.com/calabinet/calabi/apps/calabi-coord/internal/platform/store/ent/meshservice"
	"github.com/calabinet/calabi/apps/calabi-coord/internal/platform/store/ent/meshsetting"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// Store implements core.NodeStore over ent.
type Store struct{ client *ent.Client }

// New wraps an ent client.
func New(c *ent.Client) *Store { return &Store{client: c} }

// Close releases the underlying DB.
func (s *Store) Close() error { return s.client.Close() }

// Migrate runs the ent-managed schema migration (idempotent — safe every boot).
func (s *Store) Migrate(ctx context.Context) error {
	if err := s.client.Schema.Create(ctx); err != nil {
		return fmt.Errorf("coord store: migrate: %w", err)
	}
	return nil
}

// Upsert inserts (ID==0) or updates a node. On insert the store assigns the ID.
func (s *Store) Upsert(ctx context.Context, n *core.Node) (*core.Node, error) {
	eps, err := marshalStrings(addrPortsToStrings(n.Endpoints))
	if err != nil {
		return nil, err
	}
	realRoutes, err := marshalStrings(prefixesToStrings(n.RealRoutes))
	if err != nil {
		return nil, err
	}
	approved, err := marshalStrings(prefixesToStrings(n.ApprovedRoutes))
	if err != nil {
		return nil, err
	}
	routes, err := marshalStrings(prefixesToStrings(n.AdvertisedRoutes))
	if err != nil {
		return nil, err
	}
	tags, err := marshalStrings(n.Tags)
	if err != nil {
		return nil, err
	}
	aliasReq, err := marshalStrings(prefixesToStrings(n.AliasedRoutes))
	if err != nil {
		return nil, err
	}
	aliases, err := marshalRouteAliases(n.RouteAliases)
	if err != nil {
		return nil, err
	}
	hostRequests, err := marshalStrings(prefixesToStrings(n.HostAliasRequests))
	if err != nil {
		return nil, err
	}
	approvedHosts, err := marshalStrings(prefixesToStrings(n.ApprovedAliasHosts))
	if err != nil {
		return nil, err
	}

	if n.ID == 0 {
		row, err := s.client.MeshNode.Create().
			SetMeshnetID(int64(n.Meshnet)).
			SetNodeKey(n.NodeKey.String()).
			SetName(n.Name).
			SetHostName(n.HostName).
			SetNamePinned(n.NamePinned).
			SetDiscoKey(discoText(n.DiscoKey)).
			SetOverlay(addrText(n.Overlay)).
			SetDerpHome(n.DERPHome).
			SetEndpointsJSON(eps).
			SetAdvertisedRoutesJSON(routes).
			SetApprovedRoutesJSON(approved).
			SetRealRoutesJSON(realRoutes).
			SetAliasedRoutesJSON(aliasReq).
			SetHostAliasRequestsJSON(hostRequests).
			SetApprovedAliasHostsJSON(approvedHosts).
			SetRouteAliasesJSON(aliases).
			SetRoutesReviewed(n.RoutesReviewed).
			SetOwnerUserID(n.OwnerUserID).
			SetDeviceFingerprint(n.DeviceFingerprint).
			SetOs(n.OS).
			SetClientType(n.ClientType).
			SetAppVersion(n.AppVersion).
			SetCoreVersion(n.CoreVersion).
			// Nillable: SetNillableBlockIncoming leaves the column NULL when the
			// node said nothing, which is the "too old to say" state — distinct
			// from a reported false.
			SetNillableBlockIncoming(n.BlockIncoming).
			SetNillableACLPortless(n.ACLPortless).
			SetNillableACLIcmp(n.ACLICMP).
			SetTagsPinned(n.TagsPinned).
			SetApproved(n.Approved).
			SetMeshDisabled(n.MeshDisabled).
			SetTagsJSON(tags).
			SetEnrolledBy(n.EnrolledBy).
			SetSignedOut(n.SignedOut).
			Save(ctx)
		if err != nil {
			return nil, fmt.Errorf("coord store: create node: %w", err)
		}
		return toNode(row)
	}

	// Deliberately NOT written here: disabled, approved, tags_pinned. Those are
	// admin DECISIONS about the node, each with its own setter (SetDisabled /
	// SetApproved / SetTags), and a node's own re-enrolment must not be able to
	// undo them. Everything else on this call is node-reported state.
	row, err := s.client.MeshNode.UpdateOneID(int(n.ID)).
		SetName(n.Name).
		SetHostName(n.HostName).
		SetNamePinned(n.NamePinned).
		SetDiscoKey(discoText(n.DiscoKey)).
		SetOverlay(addrText(n.Overlay)).
		SetDerpHome(n.DERPHome).
		SetEndpointsJSON(eps).
		SetAdvertisedRoutesJSON(routes).
		SetApprovedRoutesJSON(approved).
		SetAliasedRoutesJSON(aliasReq).
		SetHostAliasRequestsJSON(hostRequests).
		SetApprovedAliasHostsJSON(approvedHosts).
		SetRouteAliasesJSON(aliases).
		SetRoutesReviewed(n.RoutesReviewed).
		SetOwnerUserID(n.OwnerUserID).
		// The node re-reports this on every enrolment, and core.Register decides
		// whether it changes (non-empty only). Leaving it out of the UPDATE meant
		// a node created before it ever had a fingerprint could NEVER acquire
		// one: the value arrived, core merged it, and this dropped it on the
		// floor — silently, since Upsert returns the row it just wrote.
		SetDeviceFingerprint(n.DeviceFingerprint).
		SetOs(n.OS).
		SetClientType(n.ClientType).
		SetAppVersion(n.AppVersion).
		SetCoreVersion(n.CoreVersion).
		// core.Register / UpdateDeclarations already decided whether this
		// changed (nil = the node said nothing = leave the stored value alone),
		// so by the time it gets here n.BlockIncoming IS the value to persist.
		// Same lesson as device_fingerprint above: a field the merge honours and
		// the UPDATE drops can never actually change.
		SetNillableBlockIncoming(n.BlockIncoming).
		SetNillableACLPortless(n.ACLPortless).
		SetNillableACLIcmp(n.ACLICMP).
		SetTagsJSON(tags).
		// Both decided by core.Register: an enrollment with an auth key sets who
		// the node enrolled as and clears a sign-out; a re-registration by proof
		// alone carries the stored values through.
		SetEnrolledBy(n.EnrolledBy).
		SetSignedOut(n.SignedOut).
		Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, core.ErrNodeNotFound
		}
		return nil, fmt.Errorf("coord store: update node %d: %w", n.ID, err)
	}
	return toNode(row)
}

// TouchRegistration updates only online bookkeeping for the same live device.
func (s *Store) TouchRegistration(ctx context.Context, expected *core.Node) (*core.Node, error) {
	// Only LastSeen can commit if the following read fails. No topology or
	// authorization change can become invisible by skipping a notification.
	n, err := s.client.MeshNode.Update().Where(meshnode.ID(int(expected.ID)),
		meshnode.MeshnetID(int64(expected.Meshnet)), meshnode.NodeKey(expected.NodeKey.String()),
		meshnode.Disabled(false), meshnode.MeshDisabled(false), meshnode.SignedOut(false)).SetLastSeen(time.Now()).Save(ctx)
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, core.ErrNodeNotFound
	}
	return s.Get(ctx, expected.ID)
}

// Get returns a node by id, or ErrNodeNotFound.
func (s *Store) Get(ctx context.Context, id int64) (*core.Node, error) {
	row, err := s.client.MeshNode.Get(ctx, int(id))
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, core.ErrNodeNotFound
		}
		return nil, err
	}
	return toNode(row)
}

// FindByKey returns the node in meshnet t with the given key, or
// core.ErrNodeNotFound (drives idempotent re-enrollment).
func (s *Store) FindByKey(ctx context.Context, t core.MeshnetID, key meshproto.NodeKey) (*core.Node, error) {
	row, err := s.client.MeshNode.Query().
		Where(meshnode.MeshnetID(int64(t)), meshnode.NodeKey(key.String())).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, core.ErrNodeNotFound
		}
		return nil, err
	}
	return toNode(row)
}

// ListRegistrationNames retains every other name in the organization.
func (s *Store) ListRegistrationNames(ctx context.Context, t core.MeshnetID, exceptID int64) ([]string, error) {
	var names []string
	err := s.client.MeshNode.Query().Where(meshnode.MeshnetID(int64(t)), meshnode.IDNEQ(int(exceptID))).
		Select(meshnode.FieldName).Scan(ctx, &names)
	return names, err
}

// ListRegistrationPeers includes the state required by new devices and routes.
func (s *Store) ListRegistrationPeers(ctx context.Context, t core.MeshnetID) ([]*core.Node, error) {
	rows, err := s.client.MeshNode.Query().Where(meshnode.MeshnetID(int64(t))).
		Select(meshnode.FieldID, meshnode.FieldName, meshnode.FieldDisabled, meshnode.FieldMeshDisabled, meshnode.FieldOwnerUserID,
			meshnode.FieldApprovedRoutesJSON, meshnode.FieldRealRoutesJSON, meshnode.FieldRouteAliasesJSON,
			meshnode.FieldHostAliasRequestsJSON, meshnode.FieldApprovedAliasHostsJSON).
		Order(ent.Asc(meshnode.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*core.Node, 0, len(rows))
	for _, row := range rows {
		n := &core.Node{ID: int64(row.ID), Name: row.Name, Disabled: row.Disabled, MeshDisabled: row.MeshDisabled, OwnerUserID: row.OwnerUserID}
		if n.ApprovedRoutes, err = parsePrefixes(row.ApprovedRoutesJSON); err != nil {
			return nil, err
		}
		if n.RealRoutes, err = parsePrefixes(row.RealRoutesJSON); err != nil {
			return nil, err
		}
		if n.RouteAliases, err = parseRouteAliases(row.RouteAliasesJSON); err != nil {
			return nil, err
		}
		if n.HostAliasRequests, err = parsePrefixes(row.HostAliasRequestsJSON); err != nil {
			return nil, err
		}
		if n.ApprovedAliasHosts, err = parsePrefixes(row.ApprovedAliasHostsJSON); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

// ListMeshnet returns every node in a meshnet (caller applies ACL).
func (s *Store) ListMeshnet(ctx context.Context, t core.MeshnetID) ([]*core.Node, error) {
	rows, err := s.client.MeshNode.Query().
		Where(meshnode.MeshnetID(int64(t))).
		Order(ent.Asc(meshnode.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*core.Node, 0, len(rows))
	for _, r := range rows {
		n, err := toNode(r)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

// SetSignedOut records a device's sign-out (core.Node.SignedOut).
func (s *Store) SetSignedOut(ctx context.Context, id int64, signedOut bool) error {
	err := s.client.MeshNode.UpdateOneID(int(id)).SetSignedOut(signedOut).Exec(ctx)
	if ent.IsNotFound(err) {
		return core.ErrNodeNotFound
	}
	return err
}

func (s *Store) SetMeshDisabled(ctx context.Context, id int64, disabled bool) error {
	err := s.client.MeshNode.UpdateOneID(int(id)).SetMeshDisabled(disabled).Exec(ctx)
	if ent.IsNotFound(err) {
		return core.ErrNodeNotFound
	}
	return err
}

// SetDisabled flips a node's admin kill switch.
func (s *Store) SetDisabled(ctx context.Context, id int64, disabled bool) error {
	err := s.client.MeshNode.UpdateOneID(int(id)).SetDisabled(disabled).Exec(ctx)
	if ent.IsNotFound(err) {
		return core.ErrNodeNotFound
	}
	return err
}

// AllOverlays returns every allocated overlay address across all meshnets, so
// startup can warm the in-memory IPAM past them and avoid re-handing a live
// address to a fresh node. Invalid/empty overlays are skipped.
func (s *Store) AllOverlays(ctx context.Context) ([]netip.Addr, error) {
	rows, err := s.client.MeshNode.Query().Select(meshnode.FieldOverlay).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]netip.Addr, 0, len(rows))
	for _, r := range rows {
		if r.Overlay == "" {
			continue
		}
		if a, err := netip.ParseAddr(r.Overlay); err == nil {
			out = append(out, a)
		}
	}
	return out, nil
}

// AllRouteAliases returns every stand-in prefix currently allocated, so the
// in-memory alias allocator can be warmed past them after a restart — the same
// hazard AllOverlays exists for, one level up: re-handing a live alias would
// point some consumer's route at a different site's LAN.
func (s *Store) AllRouteAliases(ctx context.Context) ([]netip.Prefix, error) {
	rows, err := s.client.MeshNode.Query().Select(meshnode.FieldRouteAliasesJSON).All(ctx)
	if err != nil {
		return nil, err
	}
	var out []netip.Prefix
	for _, r := range rows {
		as, err := parseRouteAliases(r.RouteAliasesJSON)
		if err != nil {
			continue // a node whose blob won't parse holds no alias we can honour
		}
		for _, a := range as {
			out = append(out, core.AliasAllocationUnit(a))
		}
	}
	return out, nil
}

// GetACL returns the meshnet's stored ACL doc, or (zero,false,nil) if none is
// stored. A malformed stored blob is an error (it should never
// happen — SetACL only ever writes marshalled docs).
func (s *Store) GetACL(ctx context.Context, t core.MeshnetID) (core.ACLPolicy, bool, error) {
	row, err := s.client.MeshACL.Query().Where(meshacl.MeshnetID(int64(t))).Only(ctx)
	if ent.IsNotFound(err) {
		return core.ACLPolicy{}, false, nil
	}
	if err != nil {
		return core.ACLPolicy{}, false, err
	}
	var p core.ACLPolicy
	if row.PolicyJSON != "" {
		if err := json.Unmarshal([]byte(row.PolicyJSON), &p); err != nil {
			return core.ACLPolicy{}, false, fmt.Errorf("coord store: acl doc for meshnet %d: %w", t, err)
		}
	}
	return p, true, nil
}

// SetACL upserts the meshnet's ACL doc (one row per meshnet). Callers validate
// the doc (core.ValidateACLPolicy) before persisting.
func (s *Store) SetACL(ctx context.Context, t core.MeshnetID, p core.ACLPolicy) error {
	blob, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("coord store: marshal acl doc: %w", err)
	}
	existing, err := s.client.MeshACL.Query().Where(meshacl.MeshnetID(int64(t))).Only(ctx)
	if ent.IsNotFound(err) {
		return s.client.MeshACL.Create().
			SetMeshnetID(int64(t)).
			SetPolicyJSON(string(blob)).
			Exec(ctx)
	}
	if err != nil {
		return err
	}
	return s.client.MeshACL.UpdateOneID(existing.ID).SetPolicyJSON(string(blob)).Exec(ctx)
}

// UpdateEndpoints replaces a node's discovered endpoints.
func (s *Store) UpdateEndpoints(ctx context.Context, id int64, eps []netip.AddrPort) error {
	blob, err := marshalStrings(addrPortsToStrings(eps))
	if err != nil {
		return err
	}
	err = s.client.MeshNode.UpdateOneID(int(id)).SetEndpointsJSON(blob).Exec(ctx)
	if ent.IsNotFound(err) {
		return core.ErrNodeNotFound
	}
	return err
}

// ---- declared services ----

// ListNodeServices includes every declaration source and approval state, scoped
// by both organization and device. Reconciliation applies ownership rules.
func (s *Store) ListNodeServices(ctx context.Context, t core.MeshnetID, nodeID int64) ([]core.Service, error) {
	rows, err := s.client.MeshService.Query().
		Where(meshservice.MeshnetID(int64(t)), meshservice.NodeID(nodeID)).
		Order(ent.Asc(meshservice.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]core.Service, 0, len(rows))
	for _, row := range rows {
		out = append(out, toService(row))
	}
	return out, nil
}

// ListServices returns every service declared in the meshnet, oldest first.
func (s *Store) ListServices(ctx context.Context, t core.MeshnetID) ([]core.Service, error) {
	rows, err := s.client.MeshService.Query().
		Where(meshservice.MeshnetID(int64(t))).
		Order(ent.Asc(meshservice.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]core.Service, 0, len(rows))
	for _, r := range rows {
		out = append(out, toService(r))
	}
	return out, nil
}

// CreateService stores a declaration. A duplicate (node, name) is refused by the
// unique index; surface it as the domain error so the API answers 409/400
// instead of leaking a constraint message.
func (s *Store) CreateService(ctx context.Context, in core.Service) (*core.Service, error) {
	row, err := s.client.MeshService.Create().
		SetMeshnetID(int64(in.Meshnet)).
		SetNodeID(in.NodeID).
		SetName(in.Name).
		SetProto(in.Proto).
		SetPort(in.Port).
		SetTarget(in.Target).
		SetNote(in.Note).
		SetApproved(in.Approved).
		SetSource(sourceOrNode(in.Source)).
		Save(ctx)
	if ent.IsConstraintError(err) {
		return nil, core.ErrServiceExists
	}
	if err != nil {
		return nil, err
	}
	out := toService(row)
	return &out, nil
}

// UpdateService rewrites the mutable fields of a declaration (proto/port/note/
// approved). Name, node and meshnet are identity and never change here.
func (s *Store) UpdateService(ctx context.Context, in core.Service) error {
	err := s.client.MeshService.UpdateOneID(int(in.ID)).
		SetProto(in.Proto).
		SetPort(in.Port).
		SetTarget(in.Target).
		SetNote(in.Note).
		SetApproved(in.Approved).
		Exec(ctx)
	if ent.IsNotFound(err) {
		return core.ErrServiceNotFound
	}
	return err
}

// DeleteService removes one declaration by id.
func (s *Store) DeleteService(ctx context.Context, id int64) error {
	err := s.client.MeshService.DeleteOneID(int(id)).Exec(ctx)
	if ent.IsNotFound(err) {
		return core.ErrServiceNotFound
	}
	return err
}

func toService(m *ent.MeshService) core.Service {
	return core.Service{
		ID:        int64(m.ID),
		Meshnet:   core.MeshnetID(m.MeshnetID),
		NodeID:    m.NodeID,
		Name:      m.Name,
		Proto:     m.Proto,
		Port:      m.Port,
		Target:    m.Target,
		Note:      m.Note,
		Source:    sourceOrNode(m.Source),
		Approved:  m.Approved,
		CreatedAt: m.CreatedAt,
	}
}

// sourceOrNode normalizes an empty source to "node". Rows written before the
// column existed came from devices, and reading them as console-authored would
// strand them outside reconciliation — their device could never withdraw or
// correct them again.
func sourceOrNode(s string) string {
	if s == core.ServiceSourceConsole {
		return core.ServiceSourceConsole
	}
	return core.ServiceSourceNode
}

// AppendRevision records one saved ACL document (append-only history).
func (s *Store) AppendRevision(ctx context.Context, t core.MeshnetID, p core.ACLPolicy, actor string) error {
	blob, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("coord store: marshal acl revision: %w", err)
	}
	return s.client.MeshACLRevision.Create().
		SetMeshnetID(int64(t)).
		SetPolicyJSON(string(blob)).
		SetActor(actor).
		Exec(ctx)
}

// ListRevisions returns a meshnet's saved ACL documents, newest first. A
// malformed stored blob is SKIPPED rather than failing the whole listing — one
// bad row must not cost the admin access to the rest of their history.
func (s *Store) ListRevisions(ctx context.Context, t core.MeshnetID, limit int) ([]core.ACLRevision, error) {
	q := s.client.MeshACLRevision.Query().
		Where(meshaclrevision.MeshnetID(int64(t))).
		Order(ent.Desc(meshaclrevision.FieldCreatedAt), ent.Desc(meshaclrevision.FieldID))
	if limit > 0 {
		q = q.Limit(limit)
	}
	rows, err := q.All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]core.ACLRevision, 0, len(rows))
	for _, row := range rows {
		var p core.ACLPolicy
		if row.PolicyJSON != "" {
			if err := json.Unmarshal([]byte(row.PolicyJSON), &p); err != nil {
				continue
			}
		}
		out = append(out, core.ACLRevision{
			ID:        int64(row.ID),
			Policy:    p,
			Actor:     row.Actor,
			CreatedAt: row.CreatedAt,
		})
	}
	return out, nil
}

// Delete removes a node row permanently.
func (s *Store) Delete(ctx context.Context, id int64) error {
	err := s.client.MeshNode.DeleteOneID(int(id)).Exec(ctx)
	if ent.IsNotFound(err) {
		return core.ErrNodeNotFound
	}
	return err
}

// SetTags replaces a node's ACL tags and pins them.
func (s *Store) SetTags(ctx context.Context, id int64, tags []string) error {
	raw, err := json.Marshal(tags)
	if err != nil {
		return err
	}
	err = s.client.MeshNode.UpdateOneID(int(id)).
		SetTagsJSON(string(raw)).
		SetTagsPinned(true).
		Exec(ctx)
	if ent.IsNotFound(err) {
		return core.ErrNodeNotFound
	}
	return err
}

// SetApproved flips device approval.
func (s *Store) SetApproved(ctx context.Context, id int64, approved bool) error {
	err := s.client.MeshNode.UpdateOneID(int(id)).SetApproved(approved).Exec(ctx)
	if ent.IsNotFound(err) {
		return core.ErrNodeNotFound
	}
	return err
}

// GetSettings returns a meshnet's switches; an absent row means all defaults.
func (s *Store) GetSettings(ctx context.Context, t core.MeshnetID) (core.MeshnetSettings, error) {
	row, err := s.client.MeshSetting.Query().Where(meshsetting.MeshnetID(int64(t))).Only(ctx)
	if ent.IsNotFound(err) {
		return core.MeshnetSettings{}, nil
	}
	if err != nil {
		return core.MeshnetSettings{}, err
	}
	return core.MeshnetSettings{
		RequireDeviceApproval: row.RequireDeviceApproval,
		ConnRecordsDisabled:   row.ConnRecordsDisabled,
		AutoApproveRoutes:     row.AutoApproveRoutes,
		AliasAddrBudget:       row.AliasAddrBudget,
	}, nil
}

// SetSettings upserts a meshnet's switches (one row per meshnet).
func (s *Store) SetSettings(ctx context.Context, t core.MeshnetID, in core.MeshnetSettings) error {
	existing, err := s.client.MeshSetting.Query().Where(meshsetting.MeshnetID(int64(t))).Only(ctx)
	if ent.IsNotFound(err) {
		return s.client.MeshSetting.Create().
			SetMeshnetID(int64(t)).
			SetRequireDeviceApproval(in.RequireDeviceApproval).
			SetConnRecordsDisabled(in.ConnRecordsDisabled).
			SetAutoApproveRoutes(in.AutoApproveRoutes).
			SetAliasAddrBudget(in.AliasAddrBudget).
			Exec(ctx)
	}
	if err != nil {
		return err
	}
	return s.client.MeshSetting.UpdateOneID(existing.ID).
		SetRequireDeviceApproval(in.RequireDeviceApproval).
		SetConnRecordsDisabled(in.ConnRecordsDisabled).
		SetAutoApproveRoutes(in.AutoApproveRoutes).
		SetAliasAddrBudget(in.AliasAddrBudget).
		Exec(ctx)
}

// UpdateApprovedRoutes records the admin's route decision and marks the node
// reviewed, so its later claims no longer route automatically.
func (s *Store) UpdateApprovedRoutes(ctx context.Context, id int64, routes []netip.Prefix, realRoutes ...[]netip.Prefix) error {
	blob, err := marshalStrings(prefixesToStrings(routes))
	if err != nil {
		return err
	}
	update := s.client.MeshNode.UpdateOneID(int(id)).SetApprovedRoutesJSON(blob).SetRoutesReviewed(true)
	if len(realRoutes) > 0 {
		real, err := marshalStrings(prefixesToStrings(realRoutes[0]))
		if err != nil {
			return err
		}
		update.SetRealRoutesJSON(real)
	}
	if len(realRoutes) > 1 {
		hosts, err := marshalStrings(prefixesToStrings(realRoutes[1]))
		if err != nil {
			return err
		}
		update.SetApprovedAliasHostsJSON(hosts)
	}
	if len(realRoutes) > 2 {
		legacy, err := marshalStrings(prefixesToStrings(realRoutes[2]))
		if err != nil {
			return err
		}
		update.SetAliasedRoutesJSON(legacy)
	}
	err = update.Exec(ctx)
	if ent.IsNotFound(err) {
		return core.ErrNodeNotFound
	}
	return err
}

// UpdateRouteAliases records the stand-in prefixes allocated for this node's
// aliased routes. Called after an approval change reconciles them.
func (s *Store) UpdateRouteAliases(ctx context.Context, id int64, aliases []core.RouteAlias) error {
	blob, err := marshalRouteAliases(aliases)
	if err != nil {
		return err
	}
	err = s.client.MeshNode.UpdateOneID(int(id)).SetRouteAliasesJSON(blob).Exec(ctx)
	if ent.IsNotFound(err) {
		return core.ErrNodeNotFound
	}
	return err
}

// UpdateName sets an admin-chosen node name and pins it, so the node's next
// re-registration stops following its hostname (core.RenameNode validated it).
func (s *Store) UpdateName(ctx context.Context, id int64, name string) error {
	err := s.client.MeshNode.UpdateOneID(int(id)).SetName(name).SetNamePinned(true).Exec(ctx)
	if ent.IsNotFound(err) {
		return core.ErrNodeNotFound
	}
	return err
}

// UpdateDERPHome records the node's measured home relay region.
func (s *Store) UpdateDERPHome(ctx context.Context, id int64, region string) error {
	err := s.client.MeshNode.UpdateOneID(int(id)).SetDerpHome(region).Exec(ctx)
	if ent.IsNotFound(err) {
		return core.ErrNodeNotFound
	}
	return err
}

// ---- conversion helpers ----

func toNode(m *ent.MeshNode) (*core.Node, error) {
	nk, err := meshproto.ParseNodeKey(m.NodeKey)
	if err != nil {
		return nil, fmt.Errorf("coord store: node_key %q: %w", m.NodeKey, err)
	}
	n := &core.Node{
		ID:           int64(m.ID),
		Meshnet:      core.MeshnetID(m.MeshnetID),
		Name:         m.Name,
		HostName:     m.HostName,
		NamePinned:   m.NamePinned,
		NodeKey:      nk,
		DERPHome:     m.DerpHome,
		Disabled:     m.Disabled,
		MeshDisabled: m.MeshDisabled,
		CreatedAt:    m.CreatedAt,
		LastSeen:     m.LastSeen,
	}
	if m.DiscoKey != "" {
		if dk, err := meshproto.ParseDiscoKey(m.DiscoKey); err == nil {
			n.DiscoKey = dk
		}
	}
	if m.Overlay != "" {
		if a, err := netip.ParseAddr(m.Overlay); err == nil {
			n.Overlay = a
		}
	}
	if n.Endpoints, err = parseAddrPorts(m.EndpointsJSON); err != nil {
		return nil, fmt.Errorf("coord store: endpoints: %w", err)
	}
	if n.AdvertisedRoutes, err = parsePrefixes(m.AdvertisedRoutesJSON); err != nil {
		return nil, fmt.Errorf("coord store: advertised_routes: %w", err)
	}
	if n.AliasedRoutes, err = parsePrefixes(m.AliasedRoutesJSON); err != nil {
		return nil, err
	}
	if n.RouteAliases, err = parseRouteAliases(m.RouteAliasesJSON); err != nil {
		return nil, err
	}
	if n.HostAliasRequests, err = parsePrefixes(m.HostAliasRequestsJSON); err != nil {
		return nil, err
	}
	if n.ApprovedAliasHosts, err = parsePrefixes(m.ApprovedAliasHostsJSON); err != nil {
		return nil, err
	}
	if n.RealRoutes, err = parsePrefixes(m.RealRoutesJSON); err != nil {
		return nil, fmt.Errorf("coord store: real_routes: %w", err)
	}
	if n.ApprovedRoutes, err = parsePrefixes(m.ApprovedRoutesJSON); err != nil {
		return nil, fmt.Errorf("coord store: approved_routes: %w", err)
	}
	n.RoutesReviewed = m.RoutesReviewed
	n.OwnerUserID = m.OwnerUserID
	n.DeviceFingerprint = m.DeviceFingerprint
	n.OS = m.Os
	n.ClientType = m.ClientType
	n.AppVersion = m.AppVersion
	n.CoreVersion = m.CoreVersion
	n.BlockIncoming = m.BlockIncoming
	n.ACLPortless = &m.ACLPortless
	n.ACLICMP = &m.ACLIcmp
	n.TagsPinned = m.TagsPinned
	n.Approved = m.Approved
	n.EnrolledBy = m.EnrolledBy
	n.SignedOut = m.SignedOut
	if n.Tags, err = unmarshalStrings(m.TagsJSON); err != nil {
		return nil, fmt.Errorf("coord store: tags: %w", err)
	}
	return n, nil
}

func discoText(k meshproto.DiscoKey) string {
	if k.IsZero() {
		return ""
	}
	return k.String()
}

func addrText(a netip.Addr) string {
	if !a.IsValid() {
		return ""
	}
	return a.String()
}

func addrPortsToStrings(eps []netip.AddrPort) []string {
	out := make([]string, 0, len(eps))
	for _, e := range eps {
		out = append(out, e.String())
	}
	return out
}

func prefixesToStrings(ps []netip.Prefix) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.String())
	}
	return out
}

func parseAddrPorts(blob string) ([]netip.AddrPort, error) {
	ss, err := unmarshalStrings(blob)
	if err != nil {
		return nil, err
	}
	out := make([]netip.AddrPort, 0, len(ss))
	for _, s := range ss {
		ap, err := netip.ParseAddrPort(s)
		if err != nil {
			return nil, err
		}
		out = append(out, ap)
	}
	return out, nil
}

func parsePrefixes(blob string) ([]netip.Prefix, error) {
	ss, err := unmarshalStrings(blob)
	if err != nil {
		return nil, err
	}
	out := make([]netip.Prefix, 0, len(ss))
	for _, s := range ss {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func marshalStrings(ss []string) (string, error) {
	if len(ss) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(ss)
	return string(b), err
}

func unmarshalStrings(blob string) ([]string, error) {
	if blob == "" {
		return nil, nil
	}
	var ss []string
	if err := json.Unmarshal([]byte(blob), &ss); err != nil {
		return nil, err
	}
	return ss, nil
}

// routeAliasRow is the stored shape of a core.RouteAlias: netip.Prefix has no
// stable JSON form we want to depend on across versions, so both halves ride as
// text and are re-parsed, exactly like every other prefix in this table.
type routeAliasRow struct {
	Real  string `json:"real"`
	Alias string `json:"alias"`
	Host  bool   `json:"host,omitempty"`
}

func marshalRouteAliases(as []core.RouteAlias) (string, error) {
	rows := make([]routeAliasRow, 0, len(as))
	for _, a := range as {
		rows = append(rows, routeAliasRow{Real: a.Real.String(), Alias: a.Alias.String(), Host: a.Host})
	}
	b, err := json.Marshal(rows)
	if err != nil {
		return "", fmt.Errorf("coord store: marshal route aliases: %w", err)
	}
	return string(b), nil
}

// parseRouteAliases drops entries it cannot parse rather than failing the whole
// node load: a row written by a future version, or corrupted, must not make the
// node unreadable — losing an alias republishes that route under its real CIDR,
// which is a visible degradation, while losing the node is an outage.
func parseRouteAliases(blob string) ([]core.RouteAlias, error) {
	if blob == "" {
		return nil, nil
	}
	var rows []routeAliasRow
	if err := json.Unmarshal([]byte(blob), &rows); err != nil {
		return nil, fmt.Errorf("coord store: parse route aliases: %w", err)
	}
	out := make([]core.RouteAlias, 0, len(rows))
	for _, r := range rows {
		real, err := netip.ParsePrefix(r.Real)
		if err != nil {
			continue
		}
		alias, err := netip.ParsePrefix(r.Alias)
		if err != nil {
			continue
		}
		if r.Host && (!real.Addr().Is4() || real.Bits() != 32 || !alias.Addr().Is4() || alias.Bits() != 32) {
			continue
		}
		out = append(out, core.RouteAlias{Real: real.Masked(), Alias: alias.Masked(), Host: r.Host})
	}
	return out, nil
}
