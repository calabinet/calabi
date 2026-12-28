package session

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"golang.org/x/crypto/nacl/box"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
	proto "github.com/calabinet/calabi/pkg/protocol"
)

// testGrants is the GrantAuth a standalone edge wires (cmd/calabi-edge coordGrants):
// the coordinator's signature, valid now, good for a self-hosted node.
type testGrants struct{ pub ed25519.PublicKey }

func (g testGrants) VerifyGrant(grant []byte, now time.Time) (meshproto.RelayGrant, error) {
	rg, err := meshproto.VerifyPublishGrant(g.pub, grant, now)
	if err != nil {
		return rg, err
	}
	if !rg.Scope.Permits(meshproto.RelayKindSelfHosted) {
		return rg, errors.New("scope")
	}
	return rg, nil
}

type testDevice struct {
	key  meshproto.NodeKey
	priv [meshproto.KeyLen]byte
}

func newTestDevice(t *testing.T) testDevice {
	t.Helper()
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return testDevice{key: meshproto.NodeKey(*pub), priv: *priv}
}

type testCoord struct {
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
}

func newTestCoord(t *testing.T) testCoord {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return testCoord{pub: pub, priv: priv}
}

func (c testCoord) grant(t *testing.T, node meshproto.NodeKey, meshnet int64, expiry time.Time) []byte {
	t.Helper()
	g, err := meshproto.SignPublishGrant(c.priv, meshproto.RelayGrant{Node: node, Meshnet: meshnet, Scope: meshproto.RelayScopeAll, Expiry: expiry})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// edgeRig is an edge session on one end of an in-memory yamux connection and
// the device's control stream on the other.
type edgeRig struct {
	sess     *Session
	client   io.ReadWriteCloser
	features []string // what the client says in HELLO
}

func newEdgeRig(t *testing.T) edgeRig {
	t.Helper()
	a, b := net.Pipe()
	srv, err := yamux.Server(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	cli, err := yamux.Client(b, nil)
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan net.Conn, 1)
	go func() {
		c, _ := srv.Accept()
		accepted <- c
	}()
	ctrl, err := cli.Open()
	if err != nil {
		t.Fatal(err)
	}
	s := New(slog.New(slog.NewTextHandler(io.Discard, nil)), srv, <-accepted)
	t.Cleanup(func() { _ = s.Close(); _ = cli.Close() })
	return edgeRig{sess: s, client: ctrl}
}

func (r edgeRig) send(t *testing.T, ft proto.FrameType, v any) {
	t.Helper()
	b, err := proto.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := proto.WriteFrame(r.client, proto.Frame{Version: proto.CurrentMajor, Type: ft, Payload: b}); err != nil {
		t.Fatal(err)
	}
}

func (r edgeRig) read(t *testing.T) proto.Frame {
	t.Helper()
	f, err := proto.ReadFrame(r.client)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	return f
}

// handshake runs the edge's side with grant auth and the device's side with
// makeAuth, which gets the challenge the edge sent.
func (r edgeRig) handshake(t *testing.T, grants GrantAuth, makeAuth func(ch meshproto.EdgeChallenge) proto.AuthRequest) (HandshakeResult, error, proto.AuthResponse) {
	t.Helper()
	type result struct {
		res HandshakeResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := r.sess.PerformServerHandshake("edge-1", "test", "example.com", 0, 0, nil, grants)
		done <- result{res, err}
	}()
	r.send(t, proto.FrameHello, proto.HelloRequest{ProtocolMajor: uint32(proto.CurrentMajor), Features: r.features})
	var ack proto.HelloAck
	if err := proto.Unmarshal(r.read(t).Payload, &ack); err != nil {
		t.Fatal(err)
	}
	ch, err := meshproto.ParseEdgeChallenge(ack.AuthChallenge)
	if err != nil {
		t.Fatalf("HELLO_ACK carries no usable challenge: %v", err)
	}
	r.send(t, proto.FrameAuth, makeAuth(ch))
	var resp proto.AuthResponse
	if err := proto.Unmarshal(r.read(t).Payload, &resp); err != nil {
		t.Fatal(err)
	}
	out := <-done
	return out.res, out.err, resp
}

func TestGrantHandshakeAcceptsTheDeviceTheCoordinatorVouchesFor(t *testing.T) {
	coord, dev := newTestCoord(t), newTestDevice(t)
	r := newEdgeRig(t)
	res, err, resp := r.handshake(t, testGrants{coord.pub}, func(ch meshproto.EdgeChallenge) proto.AuthRequest {
		return proto.AuthRequest{Grant: coord.grant(t, dev.key, 7, time.Now().Add(time.Hour)), Proof: meshproto.SealEdgeProof(ch, dev.key, dev.priv)}
	})
	if err != nil || resp.Error != nil {
		t.Fatalf("refused: %v / %+v", err, resp.Error)
	}
	if res.TenantID != "7" || resp.TenantID != "7" {
		t.Fatalf("tenant = %q / %q, want the grant's meshnet 7", res.TenantID, resp.TenantID)
	}
	if res.ClientID != dev.key.String() {
		t.Fatalf("client = %q, want the device's node key", res.ClientID)
	}
}

func TestGrantHandshakeRefuses(t *testing.T) {
	coord, dev := newTestCoord(t), newTestDevice(t)
	other, stranger := newTestCoord(t), newTestDevice(t)
	for name, makeAuth := range map[string]func(t *testing.T, ch meshproto.EdgeChallenge) proto.AuthRequest{
		// Seeing a grant — any peer can see a node key — is not holding its key.
		"a proof by another key": func(t *testing.T, ch meshproto.EdgeChallenge) proto.AuthRequest {
			return proto.AuthRequest{Grant: coord.grant(t, dev.key, 7, time.Now().Add(time.Hour)), Proof: meshproto.SealEdgeProof(ch, dev.key, stranger.priv)}
		},
		"another coordinator's grant": func(t *testing.T, ch meshproto.EdgeChallenge) proto.AuthRequest {
			return proto.AuthRequest{Grant: other.grant(t, dev.key, 7, time.Now().Add(time.Hour)), Proof: meshproto.SealEdgeProof(ch, dev.key, dev.priv)}
		},
		"an expired grant": func(t *testing.T, ch meshproto.EdgeChallenge) proto.AuthRequest {
			return proto.AuthRequest{Grant: coord.grant(t, dev.key, 7, time.Now().Add(-time.Minute)), Proof: meshproto.SealEdgeProof(ch, dev.key, dev.priv)}
		},
		"a token instead": func(t *testing.T, _ meshproto.EdgeChallenge) proto.AuthRequest {
			return proto.AuthRequest{Token: "dev-token-please-change"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newEdgeRig(t)
			_, err, resp := r.handshake(t, testGrants{coord.pub}, func(ch meshproto.EdgeChallenge) proto.AuthRequest { return makeAuth(t, ch) })
			if err == nil || resp.Error == nil {
				t.Fatal("accepted")
			}
			if resp.Error.Code != proto.CodeAuthInvalidToken {
				t.Fatalf("code = %d, want %d (the client reads it as a refused credential)", resp.Error.Code, proto.CodeAuthInvalidToken)
			}
		})
	}
}

// A session lives as long as its device keeps presenting fresh grants for the
// key it proved: a renewal extends it, and one for another device ends it.
func TestGrantRefresh(t *testing.T) {
	coord, dev, other := newTestCoord(t), newTestDevice(t), newTestDevice(t)
	r := newEdgeRig(t)
	first := time.Now().Add(time.Hour)
	if _, err, _ := r.handshake(t, testGrants{coord.pub}, func(ch meshproto.EdgeChallenge) proto.AuthRequest {
		return proto.AuthRequest{Grant: coord.grant(t, dev.key, 7, first), Proof: meshproto.SealEdgeProof(ch, dev.key, dev.priv)}
	}); err != nil {
		t.Fatal(err)
	}
	refresh := func(g []byte) proto.Frame {
		b, _ := proto.Marshal(proto.AuthRefresh{Grant: g})
		return proto.Frame{Type: proto.FrameAuthRefresh, Payload: b}
	}

	later := time.Now().Add(2 * time.Hour)
	r.sess.handleAuthRefresh(refresh(coord.grant(t, dev.key, 7, later)))
	r.sess.mu.Lock()
	got := r.sess.grantExpiry
	r.sess.mu.Unlock()
	// Grants carry whole seconds.
	if got.Before(later.Add(-time.Second)) {
		t.Fatalf("expiry %v after a renewal to %v", got, later)
	}

	errFrame := make(chan proto.Frame, 1)
	go func() {
		f, err := proto.ReadFrame(r.client)
		if err == nil {
			errFrame <- f
		}
	}()
	r.sess.handleAuthRefresh(refresh(coord.grant(t, other.key, 7, later)))
	select {
	case <-r.sess.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("a renewal for another device did not end the session")
	}
	select {
	case f := <-errFrame:
		if f.Type != proto.FrameError {
			t.Fatalf("got %s, want ERROR", f.Type)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the device was not told why")
	}
}

// A grant that runs out unrenewed ends the session — how a device deleted or
// disabled on the coordinator loses its tunnels.
func TestGrantExpiryEndsTheSession(t *testing.T) {
	coord, dev := newTestCoord(t), newTestDevice(t)
	r := newEdgeRig(t)
	if _, err, _ := r.handshake(t, testGrants{coord.pub}, func(ch meshproto.EdgeChallenge) proto.AuthRequest {
		return proto.AuthRequest{Grant: coord.grant(t, dev.key, 7, time.Now().Add(1500*time.Millisecond)), Proof: meshproto.SealEdgeProof(ch, dev.key, dev.priv)}
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.sess.watchGrantExpiry(ctx, noClose)
	errFrame := make(chan proto.Frame, 1)
	go func() {
		f, err := proto.ReadFrame(r.client)
		if err == nil {
			errFrame <- f
		}
	}()
	select {
	case <-r.sess.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the session outlived its grant")
	}
	select {
	case f := <-errFrame:
		var e proto.ErrorPayload
		_ = proto.Unmarshal(f.Payload, &e)
		if f.Type != proto.FrameError || e.MessageKey != "calabi.err.auth.grant_expired" {
			t.Fatalf("got %s %+v, want ERROR grant_expired", f.Type, e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the device was not told why")
	}
}

// A token-verifier session has no grant and is not watched.
func TestTokenSessionIsNotWatchedForAGrant(t *testing.T) {
	r := newEdgeRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { r.sess.watchGrantExpiry(ctx, noClose); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watchGrantExpiry waited on a session with no grant")
	}
	select {
	case <-r.sess.Done():
		t.Fatal("a token session was ended for having no grant")
	default:
	}
}

func noClose(*Proxy, string, string) {}

func (testGrants) CheckEndpoint(context.Context, meshproto.EndpointCheck) error   { return nil }
func (testGrants) RecheckEndpoint(context.Context, meshproto.EndpointCheck) error { return nil }
func (testGrants) NamesEnforced() bool                                            { return false }
func (testGrants) EndpointUpdates() <-chan struct{}                               { return nil }

// liveGrants is a coordinator whose answer the test sets.
type liveGrants struct {
	testGrants
	changes *meshproto.EndpointChanges
	mu      *sync.Mutex
	answer  *error
	asked   *[]meshproto.EndpointCheck
}

func newLiveGrants(pub ed25519.PublicKey, answer error) liveGrants {
	return liveGrants{testGrants{pub}, &meshproto.EndpointChanges{}, &sync.Mutex{}, &answer, &[]meshproto.EndpointCheck{}}
}

func (g liveGrants) EndpointUpdates() <-chan struct{} { return g.changes.Subscribe() }
func (g liveGrants) CheckEndpoint(_ context.Context, q meshproto.EndpointCheck) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	*g.asked = append(*g.asked, q)
	return *g.answer
}
func (g liveGrants) RecheckEndpoint(ctx context.Context, q meshproto.EndpointCheck) error {
	return g.CheckEndpoint(ctx, q)
}
func (g liveGrants) set(err error) {
	g.mu.Lock()
	*g.answer = err
	g.mu.Unlock()
	g.changes.Notify()
}
func (g liveGrants) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(*g.asked)
}

var errAway = fmt.Errorf("%w: connection refused", ErrRegistryUnavailable)

// signedIn is a session whose device got in with a grant expiring in ttl.
func signedIn(t *testing.T, coord testCoord, grants GrantAuth, ttl time.Duration, domains bool, features ...string) (edgeRig, error) {
	t.Helper()
	dev, r := newTestDevice(t), newEdgeRig(t)
	r.features = features
	grant, err := meshproto.SignPublishGrant(coord.priv, meshproto.RelayGrant{Node: dev.key, Meshnet: 7, Expiry: time.Now().Add(ttl), DomainsRequired: domains})
	if err != nil {
		t.Fatal(err)
	}
	_, err, _ = r.handshake(t, grants, func(ch meshproto.EdgeChallenge) proto.AuthRequest {
		return proto.AuthRequest{Grant: grant, Proof: meshproto.SealEdgeProof(ch, dev.key, dev.priv)}
	})
	return r, err
}

// A coordinator that cannot be asked keeps nobody out and ends nothing — until
// the grant runs out. Its refusal does both at once.
func TestOnlyARefusalEndsASession(t *testing.T) {
	coord := newTestCoord(t)
	if _, err := signedIn(t, coord, newLiveGrants(coord.pub, ErrPublishDenied), time.Minute, false); !errors.Is(err, ErrPublishDenied) {
		t.Fatal("a refused device got in", err)
	}
	g := newLiveGrants(coord.pub, errAway)
	r, err := signedIn(t, coord, g, time.Minute, false)
	if err != nil {
		t.Fatal("an unreachable coordinator kept a device with a valid grant out", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.sess.watchGrantExpiry(ctx, noClose)
	go func() { _, _ = proto.ReadFrame(r.client) }()
	for i := range 3 {
		before := g.count()
		g.changes.Notify()
		for deadline := time.Now().Add(2 * time.Second); g.count() == before; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("not rechecked", i)
			}
			g.changes.Notify()
		}
	}
	select {
	case <-r.sess.Done():
		t.Fatal("ended by a coordinator that gave no answer")
	case <-time.After(100 * time.Millisecond):
	}
	g.set(ErrPublishDenied)
	select {
	case <-r.sess.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("revocation ignored")
	}
}

func TestUnreachableCoordinatorDoesNotExtendAGrant(t *testing.T) {
	coord := newTestCoord(t)
	g := newLiveGrants(coord.pub, errAway)
	r, err := signedIn(t, coord, g, 2*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.sess.watchGrantExpiry(ctx, noClose)
	go func() { _, _ = proto.ReadFrame(r.client) }()
	select {
	case <-r.sess.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("outlived its grant")
	}
}

// Enforced (the grant says so), a name that cannot be confirmed is refused and
// is not opened. Otherwise the coordinator is not asked. A recheck has the
// session's names either way.
func TestDomainIsConfirmedOnlyWhenEnforced(t *testing.T) {
	coord := newTestCoord(t)
	for _, tc := range []struct {
		enforced bool
		answer   error
		allowed  bool
	}{
		{false, errAway, true},
		{true, nil, true},
		{true, errAway, false},
		{true, ErrDomainReserved, false},
	} {
		g := newLiveGrants(coord.pub, nil)
		r, err := signedIn(t, coord, g, time.Minute, tc.enforced)
		if err != nil {
			t.Fatal(err)
		}
		g.set(tc.answer)
		before := g.count()
		if err := r.sess.authorizeEndpoint(context.Background(), "app.example", false); (err == nil) != tc.allowed {
			t.Errorf("%+v: %v", tc, err)
		}
		if asked := g.count() > before; asked != tc.enforced {
			t.Errorf("%+v: asked the coordinator = %v", tc, asked)
		}
		r.sess.RegisterProxy(&Proxy{ID: "p", Domain: "app.example"})
		if got := len(r.sess.endpointCheck().Names); got != 1 {
			t.Errorf("%+v: %d names in a recheck", tc, got)
		}
	}
}

// nameGrants is a coordinator on which some names are another device's.
type nameGrants struct {
	testGrants
	changes *meshproto.EndpointChanges
	mu      sync.Mutex
	taken   map[string]bool
	off     bool // names are not enforced
	claims  []meshproto.EndpointName
}

func (g *nameGrants) NamesEnforced() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.off
}
func (g *nameGrants) EndpointUpdates() <-chan struct{} { return g.changes.Subscribe() }
func (g *nameGrants) CheckEndpoint(_ context.Context, q meshproto.EndpointCheck) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if q.Claim == nil {
		return nil
	}
	g.claims = append(g.claims, *q.Claim)
	if g.taken[q.Claim.Name] {
		return ErrDomainReserved
	}
	return nil
}
func (g *nameGrants) RecheckEndpoint(_ context.Context, q meshproto.EndpointCheck) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	var lost []string
	for _, n := range q.Names {
		if g.taken[n.Name] && !g.off {
			lost = append(lost, n.Name)
		}
	}
	if len(lost) > 0 {
		return &NamesLostError{Names: lost}
	}
	return nil
}
func (g *nameGrants) take(names ...string) {
	g.mu.Lock()
	for _, n := range names {
		g.taken[n] = true
	}
	g.mu.Unlock()
	g.changes.Notify()
}

// routes is a registrar and a port pool that count what is open.
type routes struct {
	mu       sync.Mutex
	open     map[string]bool
	free     []uint32
	released map[uint32]int
}

func (r *routes) add(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.open[id] = true
	return nil
}
func (r *routes) RegisterHTTP(_ string, _ *Session, id string) error { return r.add(id) }
func (r *routes) RegisterSNI(_ string, _ *Session, id string) error  { return r.add(id) }
func (r *routes) RegisterTCP(_ uint32, _ *Session, id string) (io.Closer, error) {
	return io.NopCloser(nil), r.add(id)
}
func (r *routes) RegisterUDP(_ uint32, _ *Session, id string) (io.Closer, error) {
	return io.NopCloser(nil), r.add(id)
}
func (r *routes) UnregisterByProxyID(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.open, id)
}
func (r *routes) isOpen(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.open[id]
}
func (r *routes) Allocate() (uint32, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.free) == 0 {
		return 0, false
	}
	p := r.free[len(r.free)-1]
	r.free = r.free[:len(r.free)-1]
	return p, true
}
func (r *routes) Release(p uint32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.free = append(r.free, p)
	r.released[p]++
}
func (r *routes) Reserve(uint32) {}

func namedSession(t *testing.T, features ...string) (*nameGrants, *routes, edgeRig, func(proto.NewProxyRequest) proto.NewProxyResponse) {
	t.Helper()
	return namedSessionWith(t, true, features...)
}

// namedSessionWith: enforced is what the device's grant says, and the coordinator.
func namedSessionWith(t *testing.T, enforced bool, features ...string) (*nameGrants, *routes, edgeRig, func(proto.NewProxyRequest) proto.NewProxyResponse) {
	t.Helper()
	coord := newTestCoord(t)
	g := &nameGrants{testGrants: testGrants{coord.pub}, changes: &meshproto.EndpointChanges{}, taken: map[string]bool{}, off: !enforced}
	r, err := signedIn(t, coord, g, time.Minute, enforced, features...)
	if err != nil {
		t.Fatal(err)
	}
	rt := &routes{open: map[string]bool{}, free: []uint32{7003, 7002, 7001}, released: map[uint32]int{}}
	go r.sess.Loop(context.Background(), rt, nil, rt, nil, nil)
	return g, rt, r, func(req proto.NewProxyRequest) proto.NewProxyResponse {
		t.Helper()
		r.send(t, proto.FrameNewProxy, req)
		var resp proto.NewProxyResponse
		if err := proto.Unmarshal(r.read(t).Payload, &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}
}

// Losing one name costs that proxy, and nothing else of the session's.
func TestALostNameEndsOneProxy(t *testing.T) {
	g, rt, r, open := namedSession(t, proto.FeatureServerClose)
	keep := open(proto.NewProxyRequest{Type: proto.ProxyKindHTTP, Domain: "keep.example"})
	lose := open(proto.NewProxyRequest{Type: proto.ProxyKindHTTP, Domain: "lose.example"})
	port := open(proto.NewProxyRequest{Type: proto.ProxyKindTCP})
	if keep.Error != nil || lose.Error != nil || port.Error != nil || port.RemotePort != 7001 {
		t.Fatalf("%+v %+v %+v", keep, lose, port)
	}
	g.take("lose.example", "tcp:7001")
	told := map[string]bool{}
	for range 2 {
		f := r.read(t)
		var c proto.CloseProxyRequest
		if err := proto.Unmarshal(f.Payload, &c); err != nil || f.Type != proto.FrameCloseProxy || c.Reason == "" {
			t.Fatalf("%s %+v %v", f.Type, c, err)
		}
		told[c.ProxyID] = true
	}
	if !told[lose.ProxyID] || !told[port.ProxyID] || rt.isOpen(lose.ProxyID) || rt.isOpen(port.ProxyID) || !rt.isOpen(keep.ProxyID) {
		t.Fatal("wrong proxies ended", told)
	}
	// The client closing it as well, and the end of the session, find it gone.
	r.send(t, proto.FrameCloseProxy, proto.CloseProxyRequest{ProxyID: port.ProxyID})
	if again := open(proto.NewProxyRequest{Type: proto.ProxyKindHTTP, Domain: "more.example"}); again.Error != nil {
		t.Fatal("the session is not usable any more", again.Error)
	}
	_ = r.sess.Close()
	for deadline := time.Now().Add(2 * time.Second); rt.isOpen(keep.ProxyID); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("not cleaned up")
		}
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.released[7001] != 1 {
		t.Fatalf("port released %d times", rt.released[7001])
	}
}

// Turned on, enforcement holds for a session that is up, whose grant is from
// before; turned off, it is over as soon.
func TestEnforcementReachesALiveSession(t *testing.T) {
	g, rt, r, open := namedSessionWith(t, false, proto.FeatureServerClose)
	g.take("lose.example", "other.example")
	http := func(domain string) proto.NewProxyResponse {
		return open(proto.NewProxyRequest{Type: proto.ProxyKindHTTP, Domain: domain})
	}
	keep, lose := http("keep.example"), http("lose.example")
	if keep.Error != nil || lose.Error != nil {
		t.Fatalf("%+v %+v", keep, lose)
	}
	turn := func(off bool) {
		g.mu.Lock()
		g.off = off
		g.mu.Unlock()
		g.changes.Notify()
	}
	turn(false)
	var c proto.CloseProxyRequest
	if f := r.read(t); f.Type != proto.FrameCloseProxy || proto.Unmarshal(f.Payload, &c) != nil || c.ProxyID != lose.ProxyID {
		t.Fatalf("%s %+v", f.Type, c)
	}
	if !rt.isOpen(keep.ProxyID) || rt.isOpen(lose.ProxyID) {
		t.Fatal("wrong proxy ended")
	}
	if resp := http("other.example"); resp.Error == nil || resp.Error.Code != proto.CodeAddressTaken {
		t.Fatalf("another device's name opened under the old grant: %+v", resp)
	}
	turn(true)
	if resp := http("other.example"); resp.Error != nil {
		t.Fatal(resp.Error)
	}
}

// A client that would not notice loses the session, as before.
func TestALostNameEndsAnOlderClientsSession(t *testing.T) {
	g, _, r, open := namedSession(t)
	if resp := open(proto.NewProxyRequest{Type: proto.ProxyKindHTTP, Domain: "lose.example"}); resp.Error != nil {
		t.Fatal(resp.Error)
	}
	go g.take("lose.example")
	if f := r.read(t); f.Type != proto.FrameError {
		t.Fatal(f.Type)
	}
	select {
	case <-r.sess.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("left up")
	}
}

// A port kept for another device is passed over, refused when asked for, and
// back in the pool afterwards.
func TestPortsKeptForOtherDevices(t *testing.T) {
	g, rt, _, open := namedSession(t, proto.FeatureServerClose)
	g.take("tcp:7001", "tcp:7002")
	resp := open(proto.NewProxyRequest{Type: proto.ProxyKindTCP})
	if resp.Error != nil || resp.RemotePort != 7003 {
		t.Fatalf("%+v", resp)
	}
	if resp := open(proto.NewProxyRequest{Type: proto.ProxyKindTCP, RemotePort: 7001}); resp.Error == nil || resp.Error.Code != proto.CodeAddressTaken {
		t.Fatalf("%+v", resp)
	}
	if resp := open(proto.NewProxyRequest{Type: proto.ProxyKindTCP}); resp.Error == nil || resp.Error.Code != proto.CodePortOutOfRange {
		t.Fatalf("%+v", resp)
	}
	if resp := open(proto.NewProxyRequest{Type: proto.ProxyKindUDP}); resp.Error != nil || resp.RemotePort == 0 {
		t.Fatalf("the refused ports did not come back: %+v", resp)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if c := g.claims[0]; c != (meshproto.EndpointName{Name: "tcp:7001", Auto: true}) || g.claims[3].Auto {
		t.Fatalf("%+v", g.claims)
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.free) != 1 {
		t.Fatal(rt.free)
	}
}
