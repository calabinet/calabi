package listener

// visitorgate_test.go — every request on a protected tunnel is checked, not
// only the first one on its connection.
//
// All four ways in are driven for real: a public HTTP and HTTPS listener, and
// the same two on an edge that does not own the tunnel and relays to the owner.
// Behind them is a real session with a real client loop and a real backend, so
// "refused" can be asserted where it matters: the backend saw nothing.

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"golang.org/x/crypto/bcrypt"

	"github.com/calabinet/calabi/apps/calabi-edge/internal/policy"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/router"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/session"
	proto "github.com/calabinet/calabi/pkg/protocol"
)

const authTunnelHost = "private.cn-chengdu.example.com"

const (
	gateOAuthCfg = `{"security":{"oauth":{"provider":"google","client_id":"id","client_secret":"fixture"}}}`
	gateGoodAuth = "Authorization: Basic YWxpY2U6cHc=\r\n" // alice:pw
)

func gateBasicCfg(t *testing.T) string {
	t.Helper()
	h, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return `{"security":{"basic_auth":{"users":[{"user":"alice","hash":"` + string(h) + `"}]}}}`
}

// gateNode is one tunnel, its client and backend, and the ways to reach it.
type gateNode struct {
	proxy *session.Proxy
	sess  *session.Session
	dials map[string]func(*testing.T) net.Conn

	mu   sync.Mutex
	seen []string // "METHOD path body" of what reached the backend
}

func (n *gateNode) backendSaw() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.seen...)
}

type fixedOwner string

func (o fixedOwner) ResolveOwner(string) (string, int64, bool) { return string(o), 2, true }

func newGateNode(t *testing.T, configJSON string) *gateNode {
	t.Helper()
	n := &gateNode{dials: map[string]func(*testing.T) net.Conn{}}

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		n.mu.Lock()
		n.seen = append(n.seen, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(body)))
		n.mu.Unlock()
		if r.URL.Path == "/ws" { // switches protocols and echoes
			c, rw, _ := w.(http.Hijacker).Hijack()
			defer c.Close()
			_, _ = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: x\r\n\r\n")
			_, _ = io.Copy(c, rw)
			return
		}
		_, _ = io.WriteString(w, "backend")
	}))
	t.Cleanup(backend.Close)

	a, b := net.Pipe()
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive, cfg.LogOutput = false, io.Discard
	server, err := yamux.Server(a, cfg)
	if err != nil {
		t.Fatal(err)
	}
	client, err := yamux.Client(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	edgeCtrl, clientCtrl := net.Pipe()
	n.sess = session.New(discardLogger(), server, edgeCtrl)
	n.sess.StartStreamAcceptor()
	t.Cleanup(func() {
		_ = n.sess.Close()
		_ = client.Close()
		_ = clientCtrl.Close()
	})
	go func() { // the tunnel client
		for {
			f, err := proto.ReadFrame(clientCtrl)
			if err != nil {
				return
			}
			var req proto.NewConnRequest
			if f.Type != proto.FrameNewConn || proto.Unmarshal(f.Payload, &req) != nil {
				continue
			}
			go func() {
				st, err := client.OpenStream()
				if err != nil {
					return
				}
				defer st.Close()
				var id [8]byte
				binary.BigEndian.PutUint64(id[:], uint64(req.StreamID))
				_, _ = st.Write(id[:])
				up, err := net.Dial("tcp", backend.Listener.Addr().String())
				if err != nil {
					return
				}
				defer up.Close()
				go func() { _, _ = io.Copy(up, st); _ = up.Close() }()
				_, _ = io.Copy(st, up)
			}()
		}
	}()

	pol, err := policy.Parse(configJSON)
	if err != nil {
		t.Fatal(err)
	}
	n.proxy = &session.Proxy{ID: "proxy-1", Type: proto.ProxyKindHTTP}
	n.proxy.SetPolicy(pol)
	n.sess.RegisterProxy(n.proxy)
	owner := router.New()
	if err := owner.RegisterHTTP(authTunnelHost, n.sess, "s1", "proxy-1"); err != nil {
		t.Fatal(err)
	}

	serve := func(handle func(net.Conn)) string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go handle(c)
			}
		}()
		return ln.Addr().String()
	}
	cert, _ := testCert(t, authTunnelHost)
	tlsCfg := &tls.Config{Certificates: []tls.Certificate{cert}}
	fwd := fixedOwner(serve(NewForward(discardLogger(), ForwardOptions{Router: owner}).handle))
	for name, addr := range map[string]string{
		"http":       serve(NewHTTP(discardLogger(), HTTPOptions{Router: owner}).handle),
		"http relay": serve(NewHTTP(discardLogger(), HTTPOptions{Router: router.New(), MeshResolver: fwd}).handle),
		"https":      serve(func(c net.Conn) { NewHTTPS(discardLogger(), HTTPSOptions{Router: owner}).serve(c, tlsCfg) }),
		"https relay": serve(func(c net.Conn) {
			NewHTTPS(discardLogger(), HTTPSOptions{Router: router.New(), MeshResolver: fwd}).serve(c, tlsCfg)
		}),
	} {
		n.dials[name] = func(t *testing.T) net.Conn {
			t.Helper()
			c, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(name, "https") {
				c = tls.Client(c, &tls.Config{ServerName: authTunnelHost, InsecureSkipVerify: true})
			}
			t.Cleanup(func() { _ = c.Close() })
			_ = c.SetDeadline(time.Now().Add(10 * time.Second))
			return c
		}
	}
	return n
}

// eachWayIn runs fn once per way in, each on its own node.
func eachWayIn(t *testing.T, configJSON string, fn func(t *testing.T, n *gateNode, c *gateConn)) {
	for _, name := range []string{"http", "http relay", "https", "https relay"} {
		t.Run(name, func(t *testing.T) {
			n := newGateNode(t, configJSON)
			c := n.dials[name](t)
			fn(t, n, &gateConn{t: t, Conn: c, br: bufio.NewReader(c), redial: func() *gateConn {
				c := n.dials[name](t)
				return &gateConn{t: t, Conn: c, br: bufio.NewReader(c)}
			}})
		})
	}
}

type gateConn struct {
	net.Conn
	t      *testing.T
	br     *bufio.Reader
	redial func() *gateConn
}

func gateRequest(method, path, headers, body string) string {
	return method + " " + path + " HTTP/1.1\r\nHost: " + authTunnelHost + "\r\n" + headers + "\r\n" + body
}

// ask sends raw bytes and returns the response's status, headers and body.
func (c *gateConn) ask(raw string) (int, http.Header, string) {
	c.t.Helper()
	if _, err := io.WriteString(c, raw); err != nil {
		c.t.Fatalf("write: %v", err)
	}
	resp, err := http.ReadResponse(c.br, nil)
	if err != nil {
		c.t.Fatalf("read response: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(body)
}

func (c *gateConn) wantStatus(want int, raw string) http.Header {
	c.t.Helper()
	got, h, body := c.ask(raw)
	if got != want {
		c.t.Fatalf("status %d, want %d (body %q)", got, want, body)
	}
	return h
}

// wantClosed asserts the edge ended the connection with nothing more on it.
func (c *gateConn) wantClosed() {
	c.t.Helper()
	b, err := io.ReadAll(c.br)
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		c.t.Fatal("the connection stayed open")
	}
	if len(b) != 0 {
		c.t.Fatalf("unexpected bytes after the last answer: %q", b)
	}
}

func (n *gateNode) wantBackend(t *testing.T, want ...string) {
	t.Helper()
	if got := n.backendSaw(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("the backend saw %q, want %q", got, want)
	}
}

// identityProvider answers the edge's own calls to Google.
type identityProvider struct{}

func (identityProvider) RoundTrip(r *http.Request) (*http.Response, error) {
	body := `{"access_token":"fake"}`
	if r.Method == http.MethodGet {
		body = `{"email":"a@example.org","email_verified":true}`
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// signIn goes through the whole login and returns the Cookie header line.
func signIn(t *testing.T, c *gateConn) string {
	t.Helper()
	saved := http.DefaultTransport
	http.DefaultTransport = identityProvider{}
	defer func() { http.DefaultTransport = saved }()

	loc, err := url.Parse(c.redial().wantStatus(302, gateRequest("GET", "/", "", "")).Get("Location"))
	if err != nil || loc.Host != "accounts.google.com" {
		t.Fatalf("not sent to the provider: %v %v", loc, err)
	}
	h := c.redial().wantStatus(302, gateRequest("GET",
		"/__calabi/oauth/callback?code=x&state="+url.QueryEscape(loc.Query().Get("state")), "", ""))
	cookie, _, _ := strings.Cut(h.Get("Set-Cookie"), ";")
	if cookie == "" {
		t.Fatal("no session cookie after signing in")
	}
	return "Cookie: " + cookie + "\r\n"
}

// THE BUG: a proxy in front of the edge reuses one connection for many
// visitors. Once one had signed in, everybody after them was let through.
func TestVisitorGateLoginIsCheckedOnEveryRequest(t *testing.T) {
	eachWayIn(t, gateOAuthCfg, func(t *testing.T, n *gateNode, c *gateConn) {
		cookie := signIn(t, c)
		c.wantStatus(200, gateRequest("GET", "/a1", cookie, ""))
		c.wantStatus(200, gateRequest("GET", "/a2", cookie, "")) // the connection is still reused
		h := c.wantStatus(302, gateRequest("GET", "/anonymous", "", ""))
		if !strings.Contains(h.Get("Location"), "accounts.google.com") {
			t.Fatalf("sent to %q, want the provider", h.Get("Location"))
		}
		c.wantClosed()
		n.wantBackend(t, "GET /a1", "GET /a2")
	})
}

func TestVisitorGateBasicAuthIsCheckedOnEveryRequest(t *testing.T) {
	eachWayIn(t, gateBasicCfg(t), func(t *testing.T, n *gateNode, c *gateConn) {
		c.wantStatus(200, gateRequest("POST", "/a", gateGoodAuth+"Content-Length: 5\r\n", "hello"))
		c.wantStatus(200, gateRequest("POST", "/b", gateGoodAuth+"Transfer-Encoding: chunked\r\n",
			"3;x=y\r\nabc\r\n2\r\nde\r\n0\r\nTrailer: v\r\n\r\n"))
		h := c.wantStatus(401, gateRequest("GET", "/anonymous", "", ""))
		if h.Get("WWW-Authenticate") == "" {
			t.Fatal("401 without a challenge")
		}
		c.wantClosed()
		n.wantBackend(t, "POST /a hello", "POST /b abcde")
	})
}

// Requests sent without waiting for the previous answer: the unauthenticated
// one must not reach the backend, and its refusal must not land inside the
// answer to the one before it.
func TestVisitorGatePipelinedRequest(t *testing.T) {
	eachWayIn(t, gateBasicCfg(t), func(t *testing.T, n *gateNode, c *gateConn) {
		_, _ = io.WriteString(c, gateRequest("GET", "/a", gateGoodAuth, "")+gateRequest("GET", "/anonymous", "", ""))
		rest, _ := io.ReadAll(c.br)
		if bytes.Contains(rest, []byte("401")) {
			t.Fatalf("a refusal was written while an answer was outstanding: %q", rest)
		}
		for _, s := range n.backendSaw() {
			if strings.Contains(s, "anonymous") {
				t.Fatal("the unauthenticated request reached the backend")
			}
		}
	})
}

// An Upgrade header alone must not end the checking: an HTTP client may send
// "Upgrade: h2c" on every request, and a backend that ignores it goes on
// speaking HTTP.
func TestVisitorGateUpgradeTheBackendIgnores(t *testing.T) {
	eachWayIn(t, gateBasicCfg(t), func(t *testing.T, n *gateNode, c *gateConn) {
		up := gateGoodAuth + "Connection: Upgrade\r\nUpgrade: h2c\r\n"
		c.wantStatus(200, gateRequest("GET", "/a", up, ""))
		c.wantStatus(200, gateRequest("GET", "/b", up, ""))
		c.wantStatus(401, gateRequest("GET", "/anonymous", "", ""))
		n.wantBackend(t, "GET /a", "GET /b")
	})
}

// A real switch (WebSocket) carries whatever it likes afterwards.
func TestVisitorGateUpgradeTheBackendAccepts(t *testing.T) {
	eachWayIn(t, gateBasicCfg(t), func(t *testing.T, n *gateNode, c *gateConn) {
		c.wantStatus(200, gateRequest("GET", "/a", gateGoodAuth, ""))
		c.wantStatus(101, gateRequest("GET", "/ws", gateGoodAuth+"Connection: Upgrade\r\nUpgrade: x\r\n", ""))
		for _, msg := range []string{"\x81\x05hello", "\r\n\r\n", "GET / HTTP/1.1\r\n\r\n"} {
			_, _ = io.WriteString(c, msg)
			got := make([]byte, len(msg))
			if _, err := io.ReadFull(c.br, got); err != nil || string(got) != msg {
				t.Fatalf("echo of %q = %q, %v", msg, got, err)
			}
		}
	})
}

// Heads two implementations could split differently are refused, first request
// and later ones alike.
func TestVisitorGateAmbiguousFraming(t *testing.T) {
	eachWayIn(t, gateBasicCfg(t), func(t *testing.T, n *gateNode, c *gateConn) {
		const both = gateGoodAuth + "Content-Length: 4\r\nTransfer-Encoding: chunked\r\n"
		c.wantStatus(200, gateRequest("GET", "/a", gateGoodAuth, ""))
		c.wantStatus(400, gateRequest("POST", "/later", both, ""))
		c.redial().wantStatus(400, gateRequest("POST", "/first", both, ""))
		n.wantBackend(t, "GET /a")
	})
}

func TestVisitorGateOtherHostOnTheSameConnection(t *testing.T) {
	eachWayIn(t, gateBasicCfg(t), func(t *testing.T, n *gateNode, c *gateConn) {
		c.wantStatus(200, gateRequest("GET", "/a", gateGoodAuth, ""))
		c.wantStatus(421, "GET /b HTTP/1.1\r\nHost: other.example.com\r\n"+gateGoodAuth+"\r\n")
		n.wantBackend(t, "GET /a")
	})
}

// The login cannot be performed: nobody gets in, by any way in.
func TestVisitorGateLoginUnavailable(t *testing.T) {
	for name, cfg := range map[string]string{
		"org login without its secret": `{"security":{"oauth":{"from_policy":"corp","provider":"google","client_id":"id"}}}`,
		"unusable settings":            `{"security":{"oauth":{"provider":"nope","client_id":"id","client_secret":"s"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			eachWayIn(t, cfg, func(t *testing.T, n *gateNode, c *gateConn) {
				_, _, body := c.ask(gateRequest("GET", "/", "", ""))
				if !strings.Contains(body, "CAL-1011") {
					t.Fatalf("body %q, want CAL-1011", body)
				}
				n.wantBackend(t)
			})
		})
	}
}

// An edited policy applies to the next request on a connection already open.
func TestVisitorGateFollowsPolicyEdits(t *testing.T) {
	eachWayIn(t, gateBasicCfg(t), func(t *testing.T, n *gateNode, c *gateConn) {
		c.wantStatus(200, gateRequest("GET", "/a", gateGoodAuth, ""))
		n.proxy.SetPolicy(policy.Unavailable())
		c.wantStatus(503, gateRequest("GET", "/b", gateGoodAuth, ""))
		n.wantBackend(t, "GET /a")
	})
}

// Control: a tunnel that asks for nothing keeps its lenient path.
func TestVisitorGateNotInstalledWithoutAuth(t *testing.T) {
	eachWayIn(t, `{}`, func(t *testing.T, n *gateNode, c *gateConn) {
		c.wantStatus(200, gateRequest("GET", "/a", "", ""))
		c.wantStatus(200, "GET /b HTTP/1.1\r\nHost: other.example.com\r\n\r\n")
		n.wantBackend(t, "GET /a", "GET /b")
	})
}

// A route whose tunnel is not registered (being set up or torn down).
func TestVisitorGateUnknownTunnelIsNotServed(t *testing.T) {
	eachWayIn(t, `{}`, func(t *testing.T, n *gateNode, c *gateConn) {
		n.sess.UnregisterProxy("proxy-1")
		c.wantStatus(502, gateRequest("GET", "/", "", ""))
		n.wantBackend(t)
	})
}

func TestParseFraming(t *testing.T) {
	const h = "Host: h\r\n"
	for _, tc := range []struct {
		head string
		ok   bool
		want framing
	}{
		{"GET / HTTP/1.1\r\n" + h + "\r\n", true, framing{target: "/"}},
		{"POST /x HTTP/1.1\r\n" + h + "Content-Length: 12\r\nContent-Length: 12\r\n\r\n", true, framing{target: "/x", length: 12}},
		{"POST / HTTP/1.1\r\n" + h + "transfer-encoding:  Chunked \r\n\r\n", true, framing{target: "/", chunked: true}},
		{"GET / HTTP/1.1\r\n" + h + "Upgrade: websocket\r\n\r\n", true, framing{target: "/", upgrade: true}},
		{head: "GET / HTTP/1.1\r\n\r\n"},
		{head: "GET / HTTP/1.1\r\n" + h + h + "\r\n"},
		{head: "GET / HTTP/1.1\n" + h + "\r\n"},
		{head: "GET / HTTP/1.1\r\n" + h + "X: a\rContent-Length: 5\r\n\r\n"},
		{head: "GET /\r\n" + h + "\r\n"},
		{head: "GET / x HTTP/1.1\r\n" + h + "\r\n"},
		{head: "GET / HTTP/1.1\r\n" + h + "Content-Length : 5\r\n\r\n"},
		{head: "GET / HTTP/1.1\r\n" + h + "X: a\r\n Content-Length: 5\r\n\r\n"},
		{head: "GET / HTTP/1.1\r\n" + h + "Content-Length: +5\r\n\r\n"},
		{head: "GET / HTTP/1.1\r\n" + h + "Content-Length: 5, 5\r\n\r\n"},
		{head: "GET / HTTP/1.1\r\n" + h + "Content-Length: 5\r\nContent-Length: 6\r\n\r\n"},
		{head: "GET / HTTP/1.1\r\n" + h + "Content-Length: 5\r\nTransfer-Encoding: chunked\r\n\r\n"},
		{head: "GET / HTTP/1.1\r\n" + h + "Transfer-Encoding: xchunked\r\n\r\n"},
		{head: "GET / HTTP/1.1\r\n" + h + "Transfer-Encoding: chunked\r\nTransfer-Encoding: chunked\r\n\r\n"},
		{head: "GET / HTTP/1.0\r\n" + h + "Transfer-Encoding: chunked\r\n\r\n"},
	} {
		got, ok := parseFraming([]byte(tc.head))
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("%q: %+v %v, want %+v %v", tc.head, got, ok, tc.want, tc.ok)
		}
	}
}

// The gate works the same however the bytes are cut up: one at a time, a
// protected stream comes out byte for byte and stops before the refused request.
func TestVisitorGateByteAtATime(t *testing.T) {
	pol, err := policy.Parse(gateBasicCfg(t))
	if err != nil {
		t.Fatal(err)
	}
	p := &session.Proxy{ID: "p"}
	p.SetPolicy(pol)
	first := gateRequest("POST", "/1", gateGoodAuth+"Content-Length: 3\r\n", "")
	good := "abc" + gateRequest("POST", "/2", gateGoodAuth+"Transfer-Encoding: chunked\r\n", "a\r\n0123456789\r\n0\r\n\r\n") +
		gateRequest("GET", "/3", gateGoodAuth, "")
	for _, bad := range []string{
		gateRequest("GET", "/4", "", ""),
		gateRequest("POST", "/4", gateGoodAuth+"Content-Length: x\r\n", ""),
		"GET /" + strings.Repeat("a", rcMaxHead),
		"GET /cut short",
	} {
		conn, other := net.Pipe()
		go func() { _, _ = io.Copy(io.Discard, other) }()
		src := &oneByte{r: strings.NewReader(good + "\r\n" + bad)}
		g := newVisitorGate(conn, src, []byte(first), p, authTunnelHost, false, func(string) {})
		got, _ := io.ReadAll(g)
		if string(got) != good {
			t.Errorf("before %.20q the upstream got %q, want %q", bad, got, good)
		}
		g.close()
		_ = conn.Close()
		_ = other.Close()
	}
}

type oneByte struct{ r io.Reader }

func (o *oneByte) Read(p []byte) (int, error) { return o.r.Read(p[:1]) }
