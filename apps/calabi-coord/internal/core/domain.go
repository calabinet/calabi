package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// Which device an endpoint's public name belongs to, on a self-hosted server.
//
// A name is what a visitor reaches: a domain ("wiki.example.com") or a port of
// one edge ("tcp://edge.example.com:7001"). Without this an edge hands a name to
// whichever approved device asks while nobody holds it, so a device that is
// offline can lose its name to another one.
//
// Nothing is looked at until an administrator turns it on (EnforceNames). Names
// in use before that are known only from what devices reported about
// themselves, which proves nothing. So they are recorded as pending: the one
// device that reported a name goes on using it and no other can take it, and an
// administrator confirms it. A name several devices reported is contested: who
// is on it stays on it, nobody can open it anew, and an administrator decides.
//
// An owner is a meshnet and a device key, not a device id: a device deleted by
// mistake and joined again with the same key is still the owner.

// endpointNameStore is what a persistent coordinator store adds for this.
type endpointNameStore interface {
	PlatformSettingStore
	// CompareSetting writes next if the value is old ("": there is none).
	CompareSetting(ctx context.Context, key, old, next string) (bool, error)
	// DeleteSetting removes the value if it is old.
	DeleteSetting(ctx context.Context, key, old string) (bool, error)
	ListSettings(ctx context.Context, prefix string) (map[string]string, error)
	// AllTunnels is every meshnet's reported tunnels.
	AllTunnels(ctx context.Context) ([]Tunnel, error)
}

const (
	// domainRequired is whether ownership is enforced; off until an
	// administrator turns it on.
	domainRequired = "endpoint_domain_required"
	// domainRequiredSince is when that was, in unix seconds. A setting of its
	// own: a coordinator from before it must still read domainRequired.
	domainRequiredSince = "endpoint_domain_required_since"
	namePrefix          = "endpoint_name:"
	revokedPrefix       = "revoked_node_key:"
)

// A name the edge picked itself is kept for its device this long after it was
// last in use, so that one-off endpoints do not use names up for good. Asking
// for a name by itself makes it permanent.
const (
	autoNameLease = 7 * 24 * time.Hour
	autoNameRenew = autoNameLease - 12*time.Hour
)

// edgeSeenWithin is how recently an edge must have asked about devices for
// enforcement to be turned on; one that waits for changes asks every 25s.
const edgeSeenWithin = 90 * time.Second

var (
	ErrDomainConflict = errors.New("this address belongs to another device or waits for the server's administrator")
	ErrPublishDenied  = errors.New("endpoint access denied")
	ErrNodeKeyRevoked = errors.New("core: this device's key was revoked")
	// ErrNameChanged: the record is not what the administrator was looking at.
	ErrNameChanged = errors.New("this address has changed since it was listed; list it again")
	ErrNoEdgeAsks  = errors.New("no edge is asking this coordinator about devices; every new endpoint would be refused. Set CALABI_COORD_EDGE_TOKEN_FILE here and CALABI_EDGE_REGISTRY_TOKEN_FILE on every edge first")
	ErrNamesNeedDB = errors.New("this needs a self-hosted coordinator with a database")
)

// NamesLostError lists the names a recheck asked about that are not the
// device's. It is an ErrDomainConflict.
type NamesLostError struct{ Names []string }

func (e *NamesLostError) Error() string {
	return ErrDomainConflict.Error() + ": " + strings.Join(e.Names, ", ")
}
func (e *NamesLostError) Unwrap() error { return ErrDomainConflict }

// States of a name.
const (
	NamePending   = "pending"   // in use by one device, not confirmed
	NameConfirmed = "confirmed" // an administrator decided whose it is
	NameContested = "contested" // several devices reported it
	NameReserved  = "reserved"  // held by an administrator; nobody may use it
)

type nameOwner struct {
	Meshnet int64  `json:"m"`
	Key     string `json:"k"`
	Device  string `json:"n,omitempty"` // its name then, for when it is gone
}

func (o nameOwner) is(p nameOwner) bool { return o.Meshnet == p.Meshnet && o.Key == p.Key }

func ownerOf(n *Node) nameOwner {
	return nameOwner{Meshnet: int64(n.Meshnet), Key: n.NodeKey.String(), Device: n.Name}
}

type nameRecord struct {
	State string `json:"s"`
	// Owners is one device, or the contenders; of a reserved name, whose it was.
	Owners []nameOwner `json:"o,omitempty"`
	Since  int64       `json:"t"`
	Until  int64       `json:"u,omitempty"` // end of the lease; 0: none
}

func (r nameRecord) holds(o nameOwner) bool {
	return r.State != NameReserved && slices.ContainsFunc(r.Owners, o.is)
}
func (r nameRecord) expired(now time.Time) bool { return r.Until > 0 && now.Unix() >= r.Until }
func (r nameRecord) encode() string             { b, _ := json.Marshal(r); return string(b) }

func decodeName(raw string) (nameRecord, error) {
	var r nameRecord
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return r, fmt.Errorf("core: unreadable endpoint address record: %w", err)
	}
	return r, nil
}

// canonicalName is the one spelling a name is kept under.
func canonicalName(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, proto := range []string{"tcp://", "udp://"} {
		rest, ok := strings.CutPrefix(s, proto)
		if !ok {
			continue
		}
		host, port, err := net.SplitHostPort(rest)
		n, perr := strconv.ParseUint(port, 10, 16)
		if host = strings.TrimSuffix(host, "."); err != nil || perr != nil || n == 0 || host == "" || strings.ContainsAny(host, "/ ") {
			return "", fmt.Errorf("%q is not an edge's host and port", s)
		}
		return proto + net.JoinHostPort(host, strconv.FormatUint(n, 10)), nil
	}
	host := strings.TrimSuffix(s, ".")
	if len(host) > 253 {
		return "", fmt.Errorf("%q is not a domain", s)
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 {
			return "", fmt.Errorf("%q is not a domain", s)
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
				return "", fmt.Errorf("%q is not a domain", s)
			}
		}
	}
	return host, nil
}

// reportedName is the name of a tunnel a device reported, "" for none. Its
// address is a bare host, or an edge's host:port, without a scheme.
func reportedName(tn Tunnel) string {
	addr := tn.PublicAddr
	if i := strings.Index(addr, "://"); i >= 0 {
		addr = addr[i+3:]
	}
	switch kind := strings.ToLower(tn.Type); kind {
	case "tcp", "udp":
		addr = kind + "://" + addr
	default:
		if host, _, err := net.SplitHostPort(addr); err == nil {
			addr = host
		}
	}
	name, err := canonicalName(addr)
	if err != nil {
		return ""
	}
	return name
}

// DomainsRequired reports whether a device may only open the names this
// coordinator has recorded for it.
func (c *Coordinator) DomainsRequired(ctx context.Context) (bool, error) {
	if c.PlatformSettings == nil {
		return false, nil
	}
	v, _, err := c.PlatformSettings.GetSetting(ctx, domainRequired)
	if err != nil {
		return false, fmt.Errorf("core: read whether endpoint addresses are enforced: %w", err)
	}
	return v == "on", nil
}

// enforcedBy is when no edge goes by the old rule any more, nil once that is so.
// An edge that hears from this coordinator applies it at once. One that does not
// goes by its devices' grants, and those from before have run out by then: it
// opens nothing new, but keeps what is open until it hears.
func (c *Coordinator) enforcedBy(ctx context.Context) (*time.Time, error) {
	v, _, err := c.PlatformSettings.GetSetting(ctx, domainRequiredSince)
	if err != nil {
		return nil, fmt.Errorf("core: read since when endpoint addresses are enforced: %w", err)
	}
	since, _ := strconv.ParseInt(v, 10, 64)
	by := time.Unix(since, 0).Add(PublishGrantTTL).UTC()
	if !time.Now().Before(by) {
		return nil, nil
	}
	return &by, nil
}

func (c *Coordinator) nameStore() (endpointNameStore, bool) {
	db, ok := c.PlatformSettings.(endpointNameStore)
	return db, ok && c.SelfHosted()
}

// EdgeAsked notes that an edge with a valid credential was here.
func (c *Coordinator) EdgeAsked() { c.edgeAsked.Store(time.Now().Unix()) }

// CheckEndpoint is nil when the device may publish (and may have the names asked
// about, while that is enforced), ErrPublishDenied or ErrDomainConflict when it
// may not, and any other error when the coordinator could not find out.
func (c *Coordinator) CheckEndpoint(ctx context.Context, q meshproto.EndpointCheck) error {
	if !c.SelfHosted() || q.Meshnet <= 0 || q.Node.IsZero() {
		return ErrPublishDenied
	}
	n, err := c.Nodes.FindByKey(ctx, MeshnetID(q.Meshnet), q.Node)
	if err != nil && !errors.Is(err, ErrNodeNotFound) {
		return fmt.Errorf("core: look up device: %w", err)
	}
	if err != nil || n == nil || n.Disabled || n.SignedOut || !n.Approved {
		return ErrPublishDenied
	}
	if refused, err := c.EndpointRefusal(ctx, n.ID); err != nil {
		return err
	} else if refused != "" {
		return ErrPublishDenied
	}
	if required, err := c.DomainsRequired(ctx); err != nil || !required {
		return err
	}
	db, ok := c.nameStore()
	if !ok {
		return ErrPublishDenied
	}
	owner := ownerOf(n)
	if q.Claim != nil {
		if err := takeName(ctx, db, *q.Claim, owner, false); err != nil {
			return err
		}
	}
	var lost []string
	for _, name := range q.Names {
		err := takeName(ctx, db, name, owner, true)
		if errors.Is(err, ErrDomainConflict) {
			lost = append(lost, name.Name)
		} else if err != nil {
			return err
		}
	}
	if len(lost) > 0 {
		return &NamesLostError{Names: lost}
	}
	return nil
}

// takeName records name as owner's, or says that it is not. live: the device is
// on it now, rather than asking to open it. That is what keeps a contender on a
// contested name, and what records a name that was in use when enforcement began.
func takeName(ctx context.Context, db endpointNameStore, name meshproto.EndpointName, owner nameOwner, live bool) error {
	canonical, err := canonicalName(name.Name)
	if err != nil {
		return fmt.Errorf("%w (%v)", ErrDomainConflict, err)
	}
	key := namePrefix + canonical
	for range 4 {
		raw, _, err := db.GetSetting(ctx, key)
		if err != nil {
			return err
		}
		now := time.Now()
		next := nameRecord{State: NamePending, Owners: []nameOwner{owner}, Since: now.Unix()}
		if name.Auto {
			next.Until = now.Add(autoNameLease).Unix()
		}
		if raw != "" {
			rec, err := decodeName(raw)
			if err != nil {
				return err
			}
			switch {
			case rec.expired(now):
			case !rec.holds(owner), rec.State == NameContested && !live:
				return ErrDomainConflict
			case rec.Until == 0,
				(name.Auto || live) && time.Unix(rec.Until, 0).Sub(now) > autoNameRenew:
				return nil
			default:
				next.State, next.Since = rec.State, rec.Since
				if live {
					next.Until = now.Add(autoNameLease).Unix()
				}
			}
		}
		won, err := db.CompareSetting(ctx, key, raw, next.encode())
		if err != nil {
			return err
		}
		if won {
			return nil
		}
	}
	return errors.New("core: endpoint address is being changed by others")
}

// storedName is a record, and the value it is stored as ("": it is not).
type storedName struct {
	rec nameRecord
	raw string
}

func recordedNames(ctx context.Context, db endpointNameStore) (map[string]storedName, error) {
	rows, err := db.ListSettings(ctx, namePrefix)
	if err != nil {
		return nil, err
	}
	out := make(map[string]storedName, len(rows))
	for key, raw := range rows {
		rec, err := decodeName(raw)
		if err != nil {
			return nil, err
		}
		if !rec.expired(time.Now()) {
			out[strings.TrimPrefix(key, namePrefix)] = storedName{rec, raw}
		}
	}
	return out, nil
}

// addReported adds to names what devices reported about themselves, and returns
// the names that changed: all of them (only 0), or those one node reported — with
// whoever else reported the same name, whose it is as much. An administrator's
// decision is not touched.
func (c *Coordinator) addReported(ctx context.Context, db endpointNameStore, names map[string]storedName, only int64) ([]string, error) {
	tunnels, err := db.AllTunnels(ctx)
	if err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	for _, tn := range tunnels {
		if only == 0 || tn.NodeID == only {
			wanted[reportedName(tn)] = true
		}
	}
	nodes := map[int64]*Node{}
	changed := map[string]bool{}
	for _, tn := range tunnels {
		name := reportedName(tn)
		if name == "" || !wanted[name] {
			continue
		}
		n, seen := nodes[tn.NodeID]
		if !seen {
			if n, err = c.Nodes.Get(ctx, tn.NodeID); err != nil && !errors.Is(err, ErrNodeNotFound) {
				return nil, err
			}
			nodes[tn.NodeID] = n
		}
		if n == nil {
			continue
		}
		cur, owner := names[name], ownerOf(n)
		switch {
		case cur.rec.State == NameConfirmed, cur.rec.State == NameReserved, cur.rec.holds(owner):
			continue
		case len(cur.rec.Owners) == 0:
			since := tn.FirstSeen
			if since.IsZero() {
				since = time.Now()
			}
			cur.rec = nameRecord{State: NamePending, Since: since.Unix()}
		default:
			cur.rec.State, cur.rec.Until = NameContested, 0
		}
		cur.rec.Owners = append(slices.Clone(cur.rec.Owners), owner)
		sort.Slice(cur.rec.Owners, func(i, j int) bool { return cur.rec.Owners[i].Key < cur.rec.Owners[j].Key })
		names[name] = cur
		changed[name] = true
	}
	list := make([]string, 0, len(changed))
	for name := range changed {
		list = append(list, name)
	}
	return list, nil
}

// recordReported stores what addReported found.
func (c *Coordinator) recordReported(ctx context.Context, db endpointNameStore, only int64) error {
	for range 4 {
		names, err := recordedNames(ctx, db)
		if err != nil {
			return err
		}
		changed, err := c.addReported(ctx, db, names, only)
		if err != nil {
			return err
		}
		all := true
		for _, name := range changed {
			key, old := namePrefix+name, names[name].raw
			if old == "" { // an expired lease is no record, but it is in the way
				if old, _, err = db.GetSetting(ctx, key); err != nil {
					return err
				}
				if old != "" {
					if rec, err := decodeName(old); err != nil || !rec.expired(time.Now()) {
						all = false
						continue
					}
				}
			}
			won, err := db.CompareSetting(ctx, key, old, names[name].rec.encode())
			if err != nil {
				return err
			}
			all = all && won
		}
		if all {
			return nil
		}
	}
	return ErrNameChanged
}

// EndpointNameDevice is a device a name belongs, or may belong, to. ID is 0 once
// the device is gone.
type EndpointNameDevice struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// EndpointName is a name as an administrator sees it.
type EndpointName struct {
	Name    string               `json:"name"`
	State   string               `json:"state"`
	Devices []EndpointNameDevice `json:"devices"`
	Since   time.Time            `json:"since"`
	// Until is when a name the edge picked lapses, if it stays out of use.
	Until *time.Time `json:"until,omitempty"`
	// Expected goes back with an action on this name. Opaque.
	Expected string `json:"expected"`
}

// EndpointNames is the whole of it. While it is not enforced the list is a
// preview: what there would be if it were turned on now.
type EndpointNames struct {
	Enforced bool `json:"enforced"`
	// EnforcedBy is set while enforcement may not have reached every edge yet:
	// when it will have.
	EnforcedBy *time.Time     `json:"enforced_by,omitempty"`
	Names      []EndpointName `json:"names"`
}

func (c *Coordinator) namesAsShown(ctx context.Context, db endpointNameStore) (bool, map[string]storedName, error) {
	enforced, err := c.DomainsRequired(ctx)
	if err != nil {
		return false, nil, err
	}
	names, err := recordedNames(ctx, db)
	if err == nil && !enforced {
		_, err = c.addReported(ctx, db, names, 0)
	}
	return enforced, names, err
}

func (c *Coordinator) ListEndpointNames(ctx context.Context) (EndpointNames, error) {
	db, ok := c.nameStore()
	if !ok {
		return EndpointNames{}, ErrNamesNeedDB
	}
	enforced, names, err := c.namesAsShown(ctx, db)
	if err != nil {
		return EndpointNames{}, err
	}
	out := EndpointNames{Enforced: enforced, Names: make([]EndpointName, 0, len(names))}
	if enforced {
		if out.EnforcedBy, err = c.enforcedBy(ctx); err != nil {
			return EndpointNames{}, err
		}
	}
	for name, s := range names {
		e := EndpointName{Name: name, State: s.rec.State, Devices: []EndpointNameDevice{}, Since: time.Unix(s.rec.Since, 0).UTC(), Expected: s.raw}
		if s.rec.Until > 0 {
			t := time.Unix(s.rec.Until, 0).UTC()
			e.Until = &t
		}
		for _, o := range s.rec.Owners {
			d := EndpointNameDevice{Name: o.Device}
			key, err := meshproto.ParseNodeKey(o.Key)
			if err != nil {
				return EndpointNames{}, err
			}
			n, err := c.Nodes.FindByKey(ctx, MeshnetID(o.Meshnet), key)
			if err != nil && !errors.Is(err, ErrNodeNotFound) {
				return EndpointNames{}, err
			}
			if err == nil && n != nil {
				d = EndpointNameDevice{ID: n.ID, Name: n.Name}
			}
			e.Devices = append(e.Devices, d)
		}
		out.Names = append(out.Names, e)
	}
	// What waits for a decision comes first.
	order := map[string]int{NameContested: 0, NamePending: 1, NameReserved: 2, NameConfirmed: 3}
	sort.Slice(out.Names, func(i, j int) bool {
		a, b := out.Names[i], out.Names[j]
		if order[a.State] != order[b.State] {
			return order[a.State] < order[b.State]
		}
		return a.Name < b.Name
	})
	return out, nil
}

// EndpointNameAction is an administrator's decision about one name:
//
//   - confirm: it belongs to the device it is pending for;
//   - assign: it belongs to node;
//   - reserve: nobody may use it;
//   - release: forget it. The next device to ask gets it, and one that is on it
//     now keeps it; to give a name to a device, assign it.
//
// expected is what the list said (EndpointName.Expected).
func (c *Coordinator) EndpointNameAction(ctx context.Context, action, name, expected string, nodeID int64) error {
	db, ok := c.nameStore()
	if !ok {
		return ErrNamesNeedDB
	}
	name, err := canonicalName(name)
	if err != nil {
		return err
	}
	next := nameRecord{Since: time.Now().Unix()}
	won := false
	switch action {
	case "release":
		if expected == "" {
			return errors.New("nothing is recorded for this address yet")
		}
		won, err = db.DeleteSetting(ctx, namePrefix+name, expected)
	case "confirm":
		_, names, lerr := c.namesAsShown(ctx, db)
		if lerr != nil {
			return lerr
		}
		cur := names[name]
		if cur.raw != expected {
			return ErrNameChanged
		}
		if cur.rec.State != NamePending {
			return errors.New("only an address pending for one device can be confirmed; assign this one")
		}
		next.State, next.Owners = NameConfirmed, cur.rec.Owners
	case "assign":
		n, gerr := c.Nodes.Get(ctx, nodeID)
		if gerr != nil {
			return gerr
		}
		next.State, next.Owners = NameConfirmed, []nameOwner{ownerOf(n)}
	case "reserve":
		next.State = NameReserved
	default:
		return fmt.Errorf("unknown action %q", action)
	}
	if err == nil && next.State != "" {
		won, err = db.CompareSetting(ctx, namePrefix+name, expected, next.encode())
	}
	if err != nil {
		return err
	}
	if !won {
		return ErrNameChanged
	}
	c.EndpointChanges.Notify()
	return nil
}

// ConfirmPendingNames confirms every pending name, and returns how many.
func (c *Coordinator) ConfirmPendingNames(ctx context.Context) (int, error) {
	list, err := c.ListEndpointNames(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range list.Names {
		// A lease is for a one-off endpoint; confirming it would keep it for good.
		if e.State != NamePending || e.Until != nil {
			continue
		}
		if err := c.EndpointNameAction(ctx, "confirm", e.Name, e.Expected, 0); err == nil {
			n++
		} else if !errors.Is(err, ErrNameChanged) {
			return n, err
		}
	}
	return n, nil
}

// EnforceNames turns enforcement on or off. Turning it on first records what is
// in use, so that no device loses the name it is on, or is away from.
func (c *Coordinator) EnforceNames(ctx context.Context, on bool) error {
	db, ok := c.nameStore()
	if !ok {
		return ErrNamesNeedDB
	}
	was, err := c.DomainsRequired(ctx)
	if err != nil || was == on {
		// Already on: reports made since then must not put names in question.
		return err
	}
	value := "off"
	if on {
		if time.Since(time.Unix(c.edgeAsked.Load(), 0)) > edgeSeenWithin {
			return ErrNoEdgeAsks
		}
		if err := c.recordReported(ctx, db, 0); err != nil {
			return err
		}
		// First: once it is on, it must be known since when.
		if err := db.SetSetting(ctx, domainRequiredSince, strconv.FormatInt(time.Now().Unix()+1, 10)); err != nil {
			return err
		}
		value = "on"
	}
	if err := db.SetSetting(ctx, domainRequired, value); err != nil {
		return err
	}
	c.EndpointChanges.Notify()
	return nil
}

// PurgeEndpointNames drops the names the edge picked that nobody came back to.
func (c *Coordinator) PurgeEndpointNames(ctx context.Context) (int, error) {
	db, ok := c.nameStore()
	if !ok {
		return 0, nil
	}
	rows, err := db.ListSettings(ctx, namePrefix)
	if err != nil {
		return 0, err
	}
	n := 0
	for key, raw := range rows {
		if rec, err := decodeName(raw); err != nil || !rec.expired(time.Now()) {
			continue
		}
		gone, err := db.DeleteSetting(ctx, key, raw)
		if err != nil {
			return n, err
		}
		if gone {
			n++
		}
	}
	return n, nil
}

// RemoveNodeOptions is what happens to a deleted device's names and key. By
// default its names stay its own: only the same key, joined and approved again,
// gets them back.
type RemoveNodeOptions struct {
	// ReleaseNames frees its names for other devices.
	ReleaseNames bool
	// RevokeKey is for a device that is lost or not trusted any more: its key
	// never joins again, and its names are held until an administrator decides.
	RevokeKey bool
}

// RemoveNode deletes a device (DeleteNode), and settles its names and its key.
func (c *Coordinator) RemoveNode(ctx context.Context, t MeshnetID, nodeID int64, opt RemoveNodeOptions) error {
	db, ok := c.nameStore()
	if !ok {
		if opt != (RemoveNodeOptions{}) {
			return ErrNamesNeedDB
		}
		return c.DeleteNode(ctx, t, nodeID)
	}
	if opt.ReleaseNames && opt.RevokeKey {
		return errors.New("either release a device's addresses or revoke its key")
	}
	n, err := c.Nodes.Get(ctx, nodeID)
	if err != nil {
		return err
	}
	if n.Meshnet != t {
		return ErrNodeNotFound
	}
	// The key first: registration looks at it under the lock deletion takes, so
	// there is no moment in which the device can come back.
	if opt.RevokeKey {
		if err := db.SetSetting(ctx, revokedPrefix+n.NodeKey.String(), time.Now().UTC().Format(time.RFC3339)); err != nil {
			return fmt.Errorf("core: revoke key: %w", err)
		}
	}
	// What it reported goes with it, and is all there is to know its names by
	// while they are not enforced. Once they are, a report counts for nothing.
	enforced, err := c.DomainsRequired(ctx)
	if err != nil {
		return err
	}
	if !opt.ReleaseNames && !enforced {
		if err := c.recordReported(ctx, db, nodeID); err != nil {
			return fmt.Errorf("core: keep the device's addresses: %w", err)
		}
	}
	if err := c.DeleteNode(ctx, t, nodeID); err != nil {
		return err
	}
	if !opt.ReleaseNames && !opt.RevokeKey {
		return nil
	}
	if err := takeNamesFrom(ctx, db, ownerOf(n), opt.RevokeKey); err != nil {
		return fmt.Errorf("core: the device is deleted, but its addresses are still kept for it (settle them in the address list): %w", err)
	}
	c.EndpointChanges.Notify()
	return nil
}

// takeNamesFrom ends owner's hold on its names: hold keeps them reserved, or
// else they are free.
func takeNamesFrom(ctx context.Context, db endpointNameStore, owner nameOwner, hold bool) error {
	for range 4 {
		names, err := recordedNames(ctx, db)
		if err != nil {
			return err
		}
		all := true
		for name, s := range names {
			if !s.rec.holds(owner) {
				continue
			}
			key := namePrefix + name
			next := s.rec
			next.Owners = slices.DeleteFunc(slices.Clone(next.Owners), owner.is)
			var won bool
			switch {
			case len(next.Owners) == 0 && !hold:
				won, err = db.DeleteSetting(ctx, key, s.raw)
			case len(next.Owners) == 0:
				next = nameRecord{State: NameReserved, Owners: s.rec.Owners, Since: time.Now().Unix()}
				won, err = db.CompareSetting(ctx, key, s.raw, next.encode())
			default:
				if len(next.Owners) == 1 {
					next.State = NamePending
				}
				won, err = db.CompareSetting(ctx, key, s.raw, next.encode())
			}
			if err != nil {
				return err
			}
			all = all && won
		}
		if all {
			return nil
		}
	}
	return ErrNameChanged
}

// refuseRevokedKey is ErrNodeKeyRevoked for a key an administrator revoked.
func (c *Coordinator) refuseRevokedKey(ctx context.Context, key meshproto.NodeKey) error {
	if !c.SelfHosted() || c.PlatformSettings == nil {
		return nil
	}
	_, revoked, err := c.PlatformSettings.GetSetting(ctx, revokedPrefix+key.String())
	if err != nil {
		return fmt.Errorf("core: look up revoked keys: %w", err)
	}
	if revoked {
		return ErrNodeKeyRevoked
	}
	return nil
}
