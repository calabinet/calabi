package main

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"reflect"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/calabinet/calabi/apps/client/internal/localweb"
	"github.com/calabinet/calabi/apps/client/internal/mesh"
	"github.com/calabinet/calabi/apps/client/internal/platform/statusapi"
)

// The two daemon kinds serve /v1/mesh from two different structs: the local
// daemon from localweb.MeshPeer, the platform daemon from statusapi.MeshPeer,
// bridged by toStatusapiMesh's hand-written field-by-field copy. Adding a field
// to one side compiles fine and silently drops the value on the other — which is
// exactly what happened to RTTMicros in 1.7.1: the mesh core measured it, the
// console never showed it, because everyone testing ran the local daemon while
// every installed Windows service is the platform one.
//
// These two tests pin both halves of that: the shapes agree, and the copy is
// total.

func TestMeshPeerShapesAgreeAcrossDaemonKinds(t *testing.T) {
	assertShapesAgree(t, reflect.TypeOf(localweb.MeshPeer{}), reflect.TypeOf(statusapi.MeshPeer{}))
}

// Same guard for the datapath counters. Go's struct conversion in
// toStatusapiMesh already forces the field names and types to match — it stops
// compiling otherwise — but conversion IGNORES struct tags, so the wire names
// can still drift apart silently. That is the half that matters: the SPA reads
// the json, not the Go.
func TestMeshDatapathShapesAgreeAcrossDaemonKinds(t *testing.T) {
	assertShapesAgree(t, reflect.TypeOf(localweb.MeshDatapath{}), reflect.TypeOf(statusapi.MeshDatapath{}))
}

// And the THIRD copy. `calabi mesh status` decodes /v1/mesh into its own
// anonymous struct in mesh.go, which the two guards above never touched — so a
// counter added to both daemons and forgotten here decodes as zero and PRINTS as
// zero. That is not a missing number, it is a wrong one, and it is precisely the
// failure that lost rtt_micros in 1.7.1.
//
// This one was found by a compile error rather than by a test, and only because
// the new field happened to be printed. A field added to the views and not
// printed would have slipped through in silence.
func TestMeshDatapathShapeMatchesTheCLIDecoder(t *testing.T) {
	cli, ok := reflect.TypeOf(meshStatusResp{}).FieldByName("Datapath")
	if !ok {
		t.Fatal("meshStatusResp has no Datapath field — rename it and this guard stops guarding")
	}
	view := reflect.TypeOf(statusapi.MeshDatapath{})
	byWire := map[string]reflect.StructField{}
	for i := 0; i < cli.Type.NumField(); i++ {
		f := cli.Type.Field(i)
		byWire[f.Tag.Get("json")] = f
	}
	for i := 0; i < view.NumField(); i++ {
		v := view.Field(i)
		name := v.Tag.Get("json")
		c, ok := byWire[name]
		if !ok {
			t.Errorf("the daemon reports %q (%s) and `calabi mesh status` does not decode it — "+
				"it will read as zero, which looks like an answer", name, v.Name)
			continue
		}
		if c.Type != v.Type {
			t.Errorf("%q: daemon has %s, the CLI decodes %s", name, v.Type, c.Type)
		}
	}
}

// The leg probe is a third shape crossing the same boundary, converted by a Go
// struct conversion in ProbeRelayLeg — so the field names and types cannot drift
// without a compile error, but the json TAGS can, silently, and the tags are what
// anyone reading the endpoint sees.
func TestMeshRelayProbeShapesAgreeAcrossDaemonKinds(t *testing.T) {
	assertShapesAgree(t, reflect.TypeOf(localweb.MeshRelayProbe{}), reflect.TypeOf(statusapi.MeshRelayProbe{}))
}

// nestedStructSlices reports whether both types are slices of structs — the one
// case where differing Go types are expected rather than a drift.
func nestedStructSlices(a, b reflect.Type) bool {
	return a.Kind() == reflect.Slice && b.Kind() == reflect.Slice &&
		a.Elem().Kind() == reflect.Struct && b.Elem().Kind() == reflect.Struct
}

func assertShapesAgree(t *testing.T, local, platform reflect.Type) {
	t.Helper()
	if local.NumField() != platform.NumField() {
		t.Fatalf("%s field count: localweb has %d, statusapi has %d",
			local.Name(), local.NumField(), platform.NumField())
	}
	for i := 0; i < local.NumField(); i++ {
		l, p := local.Field(i), platform.Field(i)
		switch {
		case l.Name != p.Name:
			t.Errorf("field %d: localweb %s, statusapi %s", i, l.Name, p.Name)
		case l.Type == p.Type:
			// identical type: nothing more to check
		case nestedStructSlices(l.Type, p.Type):
			// A slice of a NAMED struct cannot have the same Go type on both
			// sides — statusapi must not import localweb — so the types differ
			// by construction and comparing them by identity would reject every
			// correct implementation. Recurse instead: the element shapes are
			// what has to agree, and that is the thing the SPA actually reads.
			assertShapesAgree(t, l.Type.Elem(), p.Type.Elem())
		default:
			t.Errorf("field %s: localweb %s, statusapi %s", l.Name, l.Type, p.Type)
		}
		// The wire name matters more than the Go name: the same SPA reads both.
		if l.Tag.Get("json") != p.Tag.Get("json") {
			t.Errorf("field %s json tag: localweb %q, statusapi %q",
				l.Name, l.Tag.Get("json"), p.Tag.Get("json"))
		}
	}
}

func TestToStatusapiMeshCopiesEveryPeerField(t *testing.T) {
	// Every field non-zero, so a field the copy forgot lands as a zero we can spot
	// without naming the fields here — a new field is covered the day it is added.
	var src localweb.MeshPeer
	v := reflect.ValueOf(&src).Elem()
	for i := 0; i < v.NumField(); i++ {
		switch f := v.Field(i); f.Kind() {
		case reflect.String:
			f.SetString("x")
		case reflect.Int64:
			f.SetInt(7)
		case reflect.Bool:
			f.SetBool(true)
		case reflect.Slice:
			f.Set(reflect.MakeSlice(f.Type(), 1, 1))
		default:
			t.Fatalf("field %s: unhandled kind %s — teach this test to fill it",
				v.Type().Field(i).Name, f.Kind())
		}
	}

	got := toStatusapiMesh(localweb.MeshStatus{Peers: []localweb.MeshPeer{src}})
	if len(got.Peers) != 1 {
		t.Fatalf("peers: got %d, want 1", len(got.Peers))
	}
	out := reflect.ValueOf(got.Peers[0])
	for i := 0; i < out.NumField(); i++ {
		if out.Field(i).IsZero() {
			t.Errorf("field %s came out zero — toStatusapiMesh does not copy it",
				out.Type().Field(i).Name)
		}
	}
}

// MeshStatus is the same trap one level up, and the two shapes are NOT equal
// here — statusapi carries fields the local daemon has no concept of (a local
// pause, an org id). So the check is directional: everything the local daemon
// reports must have a counterpart, under the same wire name, on the platform
// one. The SPA is a single build serving both; a field that exists on only one
// side renders on only one kind of machine, which is how rtt_micros managed to
// be invisible on every installed Windows service while working in dev.
func TestMeshStatusFieldsSurviveTheCrossing(t *testing.T) {
	platform := map[string]reflect.StructField{}
	pt := reflect.TypeOf(statusapi.MeshStatus{})
	for i := 0; i < pt.NumField(); i++ {
		platform[pt.Field(i).Name] = pt.Field(i)
	}
	lt := reflect.TypeOf(localweb.MeshStatus{})
	for i := 0; i < lt.NumField(); i++ {
		l := lt.Field(i)
		p, ok := platform[l.Name]
		if !ok {
			t.Errorf("localweb.MeshStatus.%s has no counterpart in statusapi.MeshStatus", l.Name)
			continue
		}
		if l.Tag.Get("json") != p.Tag.Get("json") {
			t.Errorf("field %s json tag: localweb %q, statusapi %q",
				l.Name, l.Tag.Get("json"), p.Tag.Get("json"))
		}
	}
}

// And the crossing actually copies them. A subnet alias that does not reach the
// console is an address nobody can dial, which makes the whole scheme unusable
// on exactly the daemon kind every installed machine runs.
func TestToStatusapiMeshCarriesSubnetAliases(t *testing.T) {
	got := toStatusapiMesh(localweb.MeshStatus{
		SubnetAliases: []localweb.MeshSubnetAlias{{Alias: "100.96.5.0/24", Real: "192.168.1.0/24"}},
		Peers: []localweb.MeshPeer{{
			PublicKey:     "peer-key",
			SubnetAliases: []localweb.MeshSubnetAlias{{Alias: "100.96.0.0/32", Real: "192.168.13.22/32"}},
		}},
	})
	if len(got.SubnetAliases) != 1 {
		t.Fatalf("subnet aliases: %v, want one", got.SubnetAliases)
	}
	if got.SubnetAliases[0].Alias != "100.96.5.0/24" || got.SubnetAliases[0].Real != "192.168.1.0/24" {
		t.Errorf("mapping came across as %+v", got.SubnetAliases[0])
	}
	if len(got.Peers) != 1 || len(got.Peers[0].SubnetAliases) != 1 {
		t.Fatalf("peer subnet aliases: %+v, want one", got.Peers)
	}
	if got.Peers[0].SubnetAliases[0].Alias != "100.96.0.0/32" || got.Peers[0].SubnetAliases[0].Real != "192.168.13.22/32" {
		t.Errorf("peer mapping came across as %+v", got.Peers[0].SubnetAliases[0])
	}
}

// Same for which of this node's own routes are live. Losing these in the copy
// would show every published route as waiting for approval — on the platform
// daemon only, which is the one every installed machine runs.
func TestToStatusapiMeshCarriesPublishedRoutes(t *testing.T) {
	got := toStatusapiMesh(localweb.MeshStatus{
		PublishedRoutes: []string{"192.168.1.0/24", "0.0.0.0/0"},
		NetmapSeen:      true,
	})
	if !reflect.DeepEqual(got.PublishedRoutes, []string{"192.168.1.0/24", "0.0.0.0/0"}) {
		t.Errorf("published routes came across as %v", got.PublishedRoutes)
	}
	if !got.NetmapSeen {
		t.Error("netmap_seen was dropped: the console would read every route as unknown")
	}
}

// The whole way out, as the console receives it: a datapath snapshot, through
// both status shapes, to the JSON keys the SPA reads (api/types.ts MeshStatus).
// A renamed tag would compile, pass every test above, and show every route as
// "checking" for ever.
func TestOwnRouteReportReachesTheWireUnderTheNamesTheConsoleReads(t *testing.T) {
	snap := mesh.Status{
		PublishedRoutes: []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24"), netip.MustParsePrefix("0.0.0.0/0")},
		NetMapSeen:      true,
	}
	var ms localweb.MeshStatus
	ms.PublishedRoutes, ms.NetmapSeen = ownRouteReport(snap)

	for kind, v := range map[string]any{"local": ms, "platform": toStatusapiMesh(ms)} {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("%s daemon: marshal: %v", kind, err)
		}
		var wire struct {
			PublishedRoutes []string `json:"published_routes"`
			NetmapSeen      bool     `json:"netmap_seen"`
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			t.Fatalf("%s daemon: unmarshal: %v", kind, err)
		}
		if !reflect.DeepEqual(wire.PublishedRoutes, []string{"192.168.1.0/24", "0.0.0.0/0"}) {
			t.Errorf("%s daemon: published_routes = %v", kind, wire.PublishedRoutes)
		}
		if !wire.NetmapSeen {
			t.Errorf("%s daemon: netmap_seen missing from %s", kind, raw)
		}
	}
}

// Which relay is whose. The home relay's own latency and the region of the
// relay carrying each peer are what let the console tell "this machine's relay"
// from "the relay that peer is reached through" — two different relays more
// often than not. Both must reach the wire under the names the SPA reads, on
// both daemon kinds.
func TestRelayFactsReachTheWireUnderTheNamesTheConsoleReads(t *testing.T) {
	ms := localweb.MeshStatus{
		Relay:          "edge01-lax.example.net:3340",
		DerpHome:       "us-west",
		RelayRTTMicros: 187000,
		Peers: []localweb.MeshPeer{{
			PublicKey:      "k",
			Path:           "relay",
			Endpoint:       "relay.office.example.net:3340",
			RelayRTTMicros: 4800,
			RelayRegion:    "self-office",
		}},
	}
	for kind, v := range map[string]any{"local": ms, "platform": toStatusapiMesh(ms)} {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("%s daemon: marshal: %v", kind, err)
		}
		var wire struct {
			DerpHome       string `json:"derp_home"`
			RelayRTTMicros int64  `json:"relay_rtt_micros"`
			Peers          []struct {
				RelayRegion    string `json:"relay_region"`
				RelayRTTMicros int64  `json:"relay_rtt_micros"`
			} `json:"peers"`
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			t.Fatalf("%s daemon: unmarshal: %v", kind, err)
		}
		if wire.DerpHome != "us-west" || wire.RelayRTTMicros != 187000 {
			t.Errorf("%s daemon: home relay came across as region %q rtt %d", kind, wire.DerpHome, wire.RelayRTTMicros)
		}
		if len(wire.Peers) != 1 || wire.Peers[0].RelayRegion != "self-office" || wire.Peers[0].RelayRTTMicros != 4800 {
			t.Errorf("%s daemon: peer relay came across as %+v", kind, wire.Peers)
		}
	}
}

// And the counters survive the crossing. Without this, the whole point of them
// is lost on exactly the daemon kind every installed machine runs: a datapath
// that reports zero drops because the copy forgot the field is worse than one
// that reports nothing, because it looks like an answer.
func TestToStatusapiMeshCopiesEveryDatapathField(t *testing.T) {
	var src localweb.MeshDatapath
	v := reflect.ValueOf(&src).Elem()
	for i := 0; i < v.NumField(); i++ {
		switch f := v.Field(i); f.Kind() {
		case reflect.Uint64:
			f.SetUint(7)
		case reflect.Int:
			f.SetInt(7)
		default:
			t.Fatalf("field %s: unhandled kind %s — teach this test to fill it",
				v.Type().Field(i).Name, f.Kind())
		}
	}
	out := reflect.ValueOf(toStatusapiMesh(localweb.MeshStatus{Datapath: src}).Datapath)
	for i := 0; i < out.NumField(); i++ {
		if out.Field(i).IsZero() {
			t.Errorf("field %s came out zero — toStatusapiMesh does not copy it",
				out.Type().Field(i).Name)
		}
	}
}

func TestDeviceLimitReachesBothDaemonStatusShapes(t *testing.T) {
	r := newMeshRunner(quietLogger(), testMeshConfig())
	r.lastErr = fmt.Errorf("%w: %w", mesh.ErrRegister, status.Error(codes.ResourceExhausted, "core: mesh node quota exceeded"))
	local := r.MeshStatus()
	for kind, st := range map[string]any{"local": local, "platform": toStatusapiMesh(local)} {
		raw, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		var wire struct {
			Up    bool   `json:"up"`
			Error string `json:"enrollment_error"`
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			t.Fatal(err)
		}
		if wire.Up || wire.Error != "device_limit" {
			t.Errorf("%s status = %s", kind, raw)
		}
	}
	r.lastErr = status.Error(codes.Unavailable, "temporarily unavailable")
	if got := r.MeshStatus().EnrollmentError; got != "" {
		t.Fatalf("network error became quota: %s", got)
	}
}
