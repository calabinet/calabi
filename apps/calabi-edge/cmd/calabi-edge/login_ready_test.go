package main

// login_ready_test.go — a tunnel that requires an org login never serves a
// visitor before that login works.
//
// THE BUG. The login's secret is fetched by tunnel id, and the id was read from
// the Proxy, which only gets it after the persister returns. So the fetch never
// happened at registration: the tunnel came up with no login at all, open to
// everybody, until somebody next edited it.
//
// Everything runs through session.Loop with the real persister and a real HTTP
// listener. "Served" is measured by the NEW_CONN frames the client receives: a
// visitor the edge refuses never causes one.

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"google.golang.org/grpc"

	"github.com/calabinet/calabi/apps/calabi-edge/internal/listener"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/platform/configclient"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/platform/tunnelstore"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/router"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/session"
	pb "github.com/calabinet/calabi/pkg/edge-proto/edgepb"
	proto "github.com/calabinet/calabi/pkg/protocol"
)

const (
	loginDomain   = "app.cn-a.calabi.net"
	orgLoginCfg   = `{"security":{"oauth":{"from_policy":"corp","provider":"github","client_id":"cid"}}}`
	otherLoginCfg = `{"security":{"oauth":{"from_policy":"other","provider":"github","client_id":"cid"}}}`
	inlineCfg     = `{"security":{"oauth":{"provider":"github","client_id":"cid","client_secret":"s"}}}`
)

// loginRPC is tunnel-svc with one tunnel (id 28).
type loginRPC struct {
	portBoundRPC
	config string
	// hold, when set, blocks Claim/Create until closed.
	hold chan struct{}
	// secret answers GetTunnelOAuthSecret, given the number of the call.
	secret  func(call int32) (string, error)
	fetches atomic.Int32
	askedID atomic.Int64
}

func (f *loginRPC) row() (*pb.Tunnel, error) {
	if f.hold != nil {
		<-f.hold
	}
	return &pb.Tunnel{Meta: &pb.ResourceMeta{Id: 28}, OrgId: 4, ConfigJson: f.config}, nil
}
func (f *loginRPC) ClaimTunnel(context.Context, *pb.ClaimTunnelRequest, ...grpc.CallOption) (*pb.Tunnel, error) {
	return f.row()
}
func (f *loginRPC) CreateTunnel(context.Context, *pb.CreateTunnelRequest, ...grpc.CallOption) (*pb.Tunnel, error) {
	return f.row()
}
func (f *loginRPC) ReportStatus(context.Context, *pb.ReportStatusRequest, ...grpc.CallOption) (*pb.ReportStatusResponse, error) {
	return &pb.ReportStatusResponse{}, nil
}
func (f *loginRPC) GetTunnelOAuthSecret(_ context.Context, in *pb.GetTunnelOAuthSecretRequest, _ ...grpc.CallOption) (*pb.GetTunnelOAuthSecretResponse, error) {
	f.askedID.Store(in.GetTunnelId())
	s, err := f.secret(f.fetches.Add(1))
	if err != nil {
		return nil, err
	}
	return &pb.GetTunnelOAuthSecretResponse{ClientSecret: s}, nil
}

func secretWorks(int32) (string, error) { return "s", nil }
func secretFails(int32) (string, error) { return "", errors.New("control plane unreachable") }

type loginEdge struct {
	t       *testing.T
	rpc     *loginRPC
	sess    *session.Session
	applier *routeApplier
	addr    string
	ready   chan struct{} // closed when the client got its NEW_PROXY_RESP
	served  atomic.Int32  // NEW_CONN frames
}

func startLoginEdge(t *testing.T, rpc *loginRPC, claim int64) *loginEdge {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	a, b := net.Pipe()
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive, cfg.LogOutput = false, io.Discard
	mux, err := yamux.Server(a, cfg)
	if err != nil {
		t.Fatal(err)
	}
	client, err := yamux.Client(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	edgeCtrl, clientCtrl := net.Pipe()
	sess := session.New(log, mux, edgeCtrl)
	sess.TenantID, sess.DeviceID = "4", 7
	sess.StartStreamAcceptor()
	mgr := session.NewManager(log, nil)
	mgr.Register(sess)

	r := router.New()
	reg := newRouterBridge(r, log, nil, nil, false)
	index := &tunnelIDIndex{}
	store := tunnelstore.Wrap(log, rpc, testEdgeID, "edge-a", "cn-a.calabi.net")
	e := &loginEdge{t: t, rpc: rpc, sess: sess, ready: make(chan struct{}),
		applier: &routeApplier{edgeNodeID: testEdgeID, registrar: reg, manager: mgr, index: index, logger: log, secrets: store}}

	ctx, cancel := context.WithCancel(context.Background())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e.addr = ln.Addr().String()
	_ = ln.Close()
	h := listener.NewHTTP(log, listener.HTTPOptions{Addr: e.addr, Router: r})
	go func() { _ = h.Run(ctx) }()
	go sess.Loop(ctx, reg, fixedDomains{}, router.NewPortPool(20000, 20999), nil,
		&tunnelPersisterAdapter{tc: store, logger: log, edgeLabel: "edge-a", index: index})
	t.Cleanup(func() {
		cancel()
		_ = sess.Close()
		_ = clientCtrl.Close()
		_ = client.Close()
	})

	go func() { // the client: counts, and answers one request per connection
		for {
			f, err := proto.ReadFrame(clientCtrl)
			if err != nil {
				return
			}
			switch f.Type {
			case proto.FrameNewProxyResp:
				close(e.ready)
			case proto.FrameNewConn:
				var req proto.NewConnRequest
				_ = proto.Unmarshal(f.Payload, &req)
				if st, err := client.OpenStream(); err == nil {
					_, _ = st.Write(binary.BigEndian.AppendUint64(nil, uint64(req.StreamID)))
					_, _ = io.WriteString(st, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
					// Like the real client: when the edge ends the stream, so do we.
					go func() { _, _ = io.Copy(io.Discard, st); _ = st.Close() }()
				}
				e.served.Add(1)
			}
		}
	}()
	f, err := proto.EncodePayload(proto.FrameNewProxy, &proto.NewProxyRequest{
		Name: "app", Type: proto.ProxyKindHTTP, LocalAddr: "127.0.0.1:1", Domain: loginDomain, ClaimTunnelID: claim,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := proto.WriteFrame(clientCtrl, f); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *loginEdge) waitReady() {
	e.t.Helper()
	select {
	case <-e.ready:
	case <-time.After(5 * time.Second):
		e.t.Fatal("no NEW_PROXY_RESP")
	}
}

// visit makes one anonymous request and returns the status, 0 when the edge
// let it through.
func (e *loginEdge) visit() int {
	e.t.Helper()
	before := e.served.Load()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+e.addr+"/", nil)
		req.Host = loginDomain
		done := make(chan int, 1)
		go func() {
			resp, err := (&http.Transport{DisableKeepAlives: true}).RoundTrip(req)
			if err != nil {
				done <- -1
				return
			}
			_ = resp.Body.Close()
			done <- resp.StatusCode
		}()
		for waiting := true; waiting; {
			select {
			case code := <-done:
				if code == 200 {
					return 0
				}
				// The listener or the route may not be up yet.
				if code != -1 && code != 502 {
					return code
				}
				waiting = false
			case <-time.After(5 * time.Millisecond):
				if e.served.Load() != before {
					return 0
				}
			}
		}
		if ctx.Err() != nil {
			e.t.Fatal("the edge never answered")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (e *loginEdge) want(status int) {
	e.t.Helper()
	if got := e.visit(); got != status {
		e.t.Fatalf("anonymous visitor got %d, want %d (0 = let through)", got, status)
	}
	if status != 0 && e.served.Load() != 0 {
		e.t.Fatal("a visitor reached the client")
	}
}

func (e *loginEdge) edit(config string) {
	e.applier.applyPolicyDelta(configclient.Delta{Kind: "upsert", Route: configclient.Route{
		ID: 28, ClientID: 7, EdgeNodeID: testEdgeID, Domain: loginDomain, ConfigJSON: config}})
}

func fastRetries(t *testing.T) {
	first, most := oauthRetryFirst, oauthRetryMax
	oauthRetryFirst, oauthRetryMax = 20*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { oauthRetryFirst, oauthRetryMax = first, most })
}

// The tunnel comes up with its login, on both ways a client registers, with no
// edit needed.
func TestOrgLoginWorksFromRegistration(t *testing.T) {
	for name, claim := range map[string]int64{"claim": 28, "create": 0} {
		t.Run(name, func(t *testing.T) {
			e := startLoginEdge(t, &loginRPC{config: orgLoginCfg, secret: secretWorks}, claim)
			e.waitReady()
			e.want(302)
			if n, id := e.rpc.fetches.Load(), e.rpc.askedID.Load(); n != 1 || id != 28 {
				t.Fatalf("secret fetched %d times, last for tunnel %d; want once for 28", n, id)
			}
		})
	}
}

// Before the control plane has answered, nothing is known about the tunnel.
func TestNoVisitorBeforeThePolicyArrives(t *testing.T) {
	hold := make(chan struct{})
	e := startLoginEdge(t, &loginRPC{config: orgLoginCfg, secret: secretWorks, hold: hold}, 28)
	e.want(503)
	close(hold)
	e.waitReady()
	e.want(302)
}

// Control: a tunnel without a login opens once its policy is known.
func TestTunnelWithoutALoginOpens(t *testing.T) {
	e := startLoginEdge(t, &loginRPC{config: `{}`, secret: secretWorks}, 28)
	e.waitReady()
	e.want(0)
}

// The secret cannot be fetched: closed, then open to signed-in visitors as soon
// as it can, without a reconnect or an edit.
func TestOrgLoginSecretFailureClosesThenRecovers(t *testing.T) {
	fastRetries(t)
	var up atomic.Bool
	e := startLoginEdge(t, &loginRPC{config: orgLoginCfg, secret: func(int32) (string, error) {
		if up.Load() {
			return "s", nil
		}
		return secretFails(0)
	}}, 28)
	e.waitReady()
	e.want(503)
	up.Store(true)
	for deadline := time.Now().Add(5 * time.Second); e.visit() != 302; {
		if time.Now().After(deadline) {
			t.Fatal("the login never recovered")
		}
	}
	e.want(302)
}

func TestUnusablePolicyIsNotServed(t *testing.T) {
	for name, cfg := range map[string]string{
		"unknown provider": `{"security":{"oauth":{"provider":"nope","client_id":"c","client_secret":"s"}}}`,
		"missing secret":   `{"security":{"oauth":{"provider":"github","client_id":"c"}}}`,
		"unreadable":       `{"security":`,
	} {
		t.Run(name, func(t *testing.T) {
			e := startLoginEdge(t, &loginRPC{config: cfg, secret: secretWorks}, 28)
			e.waitReady()
			e.want(503)
			e.edit(inlineCfg) // fixing the settings is enough
			e.want(302)
		})
	}
}

// An edit that lands while registration is still fetching the secret is newer
// than what registration holds.
func TestEditDuringRegistrationWins(t *testing.T) {
	fetching, release := make(chan struct{}), make(chan struct{})
	e := startLoginEdge(t, &loginRPC{config: orgLoginCfg, secret: func(call int32) (string, error) {
		if call == 1 {
			close(fetching)
			<-release
		}
		return "s", nil
	}}, 28)
	<-fetching
	e.edit(`{"security":{"basic_auth":{"users":[{"user":"a","hash":"h"}]}}}`)
	close(release)
	e.waitReady()
	e.want(401)
}

func TestEditsToALiveTunnel(t *testing.T) {
	t.Run("an unrelated edit keeps the login without fetching again", func(t *testing.T) {
		e := startLoginEdge(t, &loginRPC{config: orgLoginCfg, secret: secretWorks}, 28)
		e.waitReady()
		e.edit(strings.Replace(orgLoginCfg, `"oauth"`, `"rate_limit":{"per_minute":600},"oauth"`, 1))
		e.want(302)
		if n := e.rpc.fetches.Load(); n != 1 {
			t.Fatalf("secret fetched %d times, want 1", n)
		}
	})
	t.Run("a login turned on without its secret closes the tunnel", func(t *testing.T) {
		e := startLoginEdge(t, &loginRPC{config: `{}`, secret: secretFails}, 28)
		e.waitReady()
		e.edit(orgLoginCfg)
		e.want(503)
	})
	t.Run("another login without its secret closes the tunnel", func(t *testing.T) {
		e := startLoginEdge(t, &loginRPC{config: orgLoginCfg, secret: func(call int32) (string, error) {
			if call == 1 {
				return "s", nil
			}
			return secretFails(call)
		}}, 28)
		e.waitReady()
		e.want(302)
		e.edit(otherLoginCfg)
		e.want(503)
	})
}

// A connection opened while the tunnel asked for nothing is not checked per
// request, so turning a login on has to end it.
func TestTurningALoginOnClosesOpenConnections(t *testing.T) {
	e := startLoginEdge(t, &loginRPC{config: `{}`, secret: secretWorks}, 28)
	e.waitReady()
	e.want(0) // the listener is up
	c, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(c, "GET / HTTP/1.1\r\nHost: "+loginDomain+"\r\n\r\n")
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("first request: %v %v", resp, err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	e.edit(orgLoginCfg)
	if _, err := br.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("the open connection outlived the login being turned on (read: %v)", err)
	}
}
