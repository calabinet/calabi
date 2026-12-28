// HTTPS visitor listener.
//
// Architecturally identical to the HTTP listener (sniff Host, route by
// domain, OpenProxyConn, replay head bytes, io.Copy) — the difference
// is a TLS-1.2+ terminator wrapping the accept loop. The terminator's
// GetCertificate is wired to certclient, which provides hot-swappable
// per-SNI certificates pulled from cert-svc.
//
// Distinct from sni.go: this listener TERMINATES TLS at the edge (edge
// has and uses the user's cert + key) and ships plaintext HTTP/1.x to
// the client over yamux. sni.go is byte-passthrough — edge never sees
// inside the TLS.
//
// limitations (carried forward from HTTP listener):
//   - HTTP/1.x only over TLS. HTTP/2 ALPN negotiation.
//   - Single Host per connection; pipelined cross-host requests aren't
//     supported (visitor sees the first response and the conn closes).
package listener

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync/atomic"
	"time"

	"github.com/calabinet/calabi/apps/calabi-edge/internal/accesslog"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/mesh"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/ratelimit"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/router"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/session"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/visitorerr"
	proto "github.com/calabinet/calabi/pkg/protocol"
)

// HTTPSOptions configures the listener.
type HTTPSOptions struct {
	Addr     string
	Router   *router.Router
	Observer HTTPObserver // reuse the HTTP observer interface; proxy_type label = "https"
	// GetCertificate is plugged in by main from certclient. Required when
	// Addr is non-empty; if nil the listener panics at startup (better
	// than serving with a missing cert table).
	GetCertificate func(*tls.ClientHelloInfo) (*tls.Certificate, error)
	// MeshResolver / SelfEdgeID enable intra-region peer forwarding on a
	// router miss. nil resolver = mesh disabled.
	MeshResolver OwnerResolver
	SelfEdgeID   int64
	// GlobalLimiter is the process-wide backpressure. nil =
	// unlimited. Checked at accept before the TLS handshake completes work.
	GlobalLimiter *ratelimit.GlobalLimiter
	// Passthrough turns on TLS passthrough on this port:
	// a ClientHello whose
	// server_name is in the router's SNI table is handed here untouched —
	// the bytes already read in head, the rest still in br — instead of being
	// terminated. main sets it only on a node that serves one organization;
	// nil terminates every connection, as before.
	Passthrough PassthroughFunc
}

// PassthroughFunc takes over a visitor connection whose ClientHello has been
// read but not answered: head is that ClientHello record, br holds whatever
// follows it, host is its server_name. It owns visitor from here and closes it.
type PassthroughFunc func(visitor net.Conn, br *bufio.Reader, head []byte, host string)

// HTTPS is the TLS-terminating HTTP listener handle.
type HTTPS struct {
	opts   HTTPSOptions
	logger *slog.Logger

	ln       net.Listener
	stopping atomic.Bool
}

// NewHTTPS builds an unstarted HTTPS listener.
func NewHTTPS(logger *slog.Logger, opts HTTPSOptions) *HTTPS {
	return &HTTPS{
		opts:   opts,
		logger: logger.With("component", "listener.https"),
	}
}

// Run blocks until ctx cancels or Listen fails. Empty Addr is a no-op
// (HTTPS is opt-in via cfg.Tunnel.HTTPSAddr()).
func (h *HTTPS) Run(ctx context.Context) error {
	if h.opts.Addr == "" {
		<-ctx.Done()
		return nil
	}
	if h.opts.GetCertificate == nil {
		return fmt.Errorf("listener.https: GetCertificate is required when Addr=%q", h.opts.Addr)
	}
	// A plain TCP listener: the TLS server is wrapped around each connection in
	// serve, which may first have to read the ClientHello itself.
	ln, err := net.Listen("tcp", h.opts.Addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", h.opts.Addr, err)
	}
	h.logger.Info("https listener up", "addr", h.opts.Addr, "tls_passthrough", h.opts.Passthrough != nil)
	return h.serveListener(ctx, ln)
}

// serveListener runs the accept loop on ln, a plain TCP listener, until ctx
// ends.
func (h *HTTPS) serveListener(ctx context.Context, ln net.Listener) error {
	tlsCfg := &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: h.opts.GetCertificate,
		// NextProtos: http/1.1 only for now; adds h2.
		NextProtos: []string{"http/1.1"},
	}
	h.ln = ln
	go func() {
		<-ctx.Done()
		h.stopping.Store(true)
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if h.stopping.Load() {
				return nil
			}
			h.logger.Warn("accept", "err", err)
			continue
		}
		// global backpressure: shed before the TLS handshake +
		// goroutine cost.
		rel, shed := globalAdmit(h.opts.GlobalLimiter)
		if shed != "" {
			h.observeRequest(shed)
			_ = conn.Close()
			continue
		}
		go func() {
			defer rel()
			h.serve(conn, tlsCfg)
		}()
	}
}

const (
	// httpsHeadDeadline is a visitor's budget for everything before its first
	// request head is in: ClientHello, handshake, head. Reading the ClientHello
	// for passthrough spends from the same budget rather than adding one.
	httpsHeadDeadline = 30 * time.Second
	// httpsHelloBuf holds the largest ClientHello one TLS record can carry
	// (2^14 bytes plus the record header). The dedicated sni_port listener
	// makes do with 4 KiB; port 443 serves every visitor of the node, and a
	// passthrough name whose hello did not fit would be terminated instead.
	httpsHelloBuf = 5 + 16*1024
)

// serve decides who answers the ClientHello on conn. On a node with
// Passthrough and at least one SNI route, it reads the hello's server_name
// first: an SNI route's name is passed through untouched. Everything else —
// another name, no server_name, not TLS, a hello that could not be read — is
// terminated here, starting from the bytes already read, exactly as on a node
// without passthrough. Nothing is dropped for failing to look like a
// passthrough hello.
func (h *HTTPS) serve(conn net.Conn, tlsCfg *tls.Config) {
	_ = conn.SetReadDeadline(time.Now().Add(httpsHeadDeadline))
	if h.opts.Passthrough == nil || !h.opts.Router.HasSNIRoutes() {
		h.handle(tls.Server(conn, tlsCfg))
		return
	}
	br := bufio.NewReaderSize(conn, httpsHelloBuf)
	if total, host, err := peekClientHello(br); err == nil {
		if _, ok := h.opts.Router.LookupSNI(host); ok {
			head := make([]byte, total)
			if _, err := io.ReadFull(br, head); err != nil {
				_ = conn.Close()
				return
			}
			_ = conn.SetReadDeadline(time.Time{})
			h.opts.Passthrough(conn, br, head, host)
			return
		}
	}
	h.handle(tls.Server(&bufferedConn{Conn: conn, r: br}, tlsCfg))
}

// bufferedConn reads through r, a reader over the connection that may already
// hold bytes read from it.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// handle serves one terminated visitor connection. serve has set its read
// deadline.
func (h *HTTPS) handle(visitor net.Conn) {
	defer visitor.Close()

	br := bufio.NewReaderSize(visitor, 8192)
	head, host, method, path, err := sniffHTTP(br)
	if err != nil {
		h.logger.Debug("sniff", "err", err, "remote", visitor.RemoteAddr())
		h.observeRequest("sniff_failed")
		return
	}
	_ = visitor.SetReadDeadline(time.Time{})

	target, ok := h.opts.Router.LookupHTTP(host)
	if !ok {
		// maybe a same-region peer owns this host — relay to it. The
		// visitor's TLS is already terminated here, so we forward as KindHTTPS
		// and the owner routes it on the same Host-keyed table.
		if relayToPeer(h.logger, h.opts.MeshResolver, h.opts.SelfEdgeID, h.opts.Observer,
			mesh.KindHTTPS, host, path, visitor, br, head) {
			return
		}
		writeVisitorError(visitor, head, 502, visitorerr.ErrNoTunnel)
		h.observeRequest("no_tunnel")
		return
	}
	sess, ok := target.Session.(*session.Session)
	if !ok {
		writeVisitorError(visitor, head, 500, visitorerr.ErrInternal)
		h.observeRequest("internal_error")
		return
	}

	// Security policy (server-authoritative IP allowlist) — see http.go. TLS
	// is already terminated here, so the source IP is the real visitor's.
	proxy := sess.Proxy(target.ProxyID)
	if proxy == nil {
		// The route is there but the tunnel is not: it is being set up or torn
		// down. Its policy is unknown, so it is not served.
		writeVisitorError(visitor, head, 502, visitorerr.ErrNoTunnel)
		h.observeRequest("no_tunnel")
		return
	}
	pol := proxy.LoadPolicy()
	if pol != nil {
		if pol.HasIPRules() && !pol.AllowIPString(extractIP(visitor.RemoteAddr())) {
			writeVisitorError(visitor, head, 403, visitorerr.ErrIPBlocked)
			h.observeRequest("ip_denied")
			noteAccessAddr(sess, target.ProxyID, visitor.RemoteAddr(), accesslog.DeniedIP)
			return
		}
		// Basic auth — see http.go. TLS is already terminated here.
		if pol.HasBasicAuth() && !pol.CheckBasicAuth(headerValue(head, "Authorization")) {
			write401(visitor, head, basicAuthRealm)
			h.observeRequest("auth_required")
			noteAccessAddr(sess, target.ProxyID, visitor.RemoteAddr(), accesslog.DeniedAuth)
			return
		}
		if pol.HasRateLimit() && !pol.AllowRate(extractIP(visitor.RemoteAddr())) {
			writeVisitorError(visitor, head, 429, visitorerr.ErrRateLimited)
			h.observeRequest("rate_limited")
			noteAccessAddr(sess, target.ProxyID, visitor.RemoteAddr(), accesslog.DeniedRate)
			return
		}
		// OAuth authentication — see http.go. HTTPS=true so the redirect_uri is https.
		if outcome := gateLogin(visitor, pol, head, path, host, true); outcome != "" {
			h.observeRequest(outcome)
			noteAccessAddr(sess, target.ProxyID, visitor.RemoteAddr(), accesslog.DeniedAuth)
			return
		}
		if pol.RequiresVisitorAuth() && !framingIsClear(head) {
			writeStatus(visitor, 400, "Bad Request")
			h.observeRequest("bad_framing")
			return
		}
	}

	// Anti-abuse gates. HTTPS is TLS-terminated HTTP, so it
	// shares the HTTP new-connection rate bucket; concurrent cap is shared
	// across all listener types for the org.
	if err := sess.AllowHTTPConn(); err != nil {
		writeVisitorError(visitor, head, 429, visitorerr.ErrUnavailable)
		h.observeRequest("rate_limited")
		return
	}
	release, err := sess.AcquireConn()
	if err != nil {
		writeVisitorError(visitor, head, 503, visitorerr.ErrConnLimit)
		h.observeRequest("conn_capped")
		return
	}
	defer release()

	// Per-day request cap (daily_http_reqs): count request #1 (the sniffed
	// head); subsequent requests are counted by the request-boundary parser
	// wrapping the visitor→stream copy below.
	if err := sess.AllowHTTPReq(); err != nil {
		writeVisitorError(visitor, head, 429, visitorerr.ErrDailyCap)
		h.observeRequest("daily_req_capped")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream, err := sess.OpenProxyConn(ctx, &proto.NewConnRequest{
		ProxyID:      target.ProxyID,
		VisitorIP:    extractIP(visitor.RemoteAddr()),
		VisitorPort:  uint32(extractPort(visitor.RemoteAddr())),
		OriginalHost: host,
		OriginalPath: path,
	})
	if err != nil {
		h.logger.Info("open upstream", "err", err, "host", host)
		writeVisitorError(visitor, head, 502, upstreamErrCode(err))
		h.observeRequest("open_upstream_failed")
		return
	}
	defer stream.Close()
	noteAccessAddr(sess, target.ProxyID, visitor.RemoteAddr(), accesslog.Allowed)

	// Stamp reverse-proxy forwarding headers (real visitor IP, scheme=https,
	// host) on every request so the backend sees the real client; a per-tunnel
	// header rewrite, if any, runs AFTER. Request #1 here; #2..N via the wrapper
	// below.
	visitorIP := extractIP(visitor.RemoteAddr())
	headXform := func(h []byte) []byte {
		h = injectForwardHeaders(h, visitorIP, host, true)
		if pol.HasRequestHeaders() {
			h = pol.RewriteRequestHead(h)
		}
		return h
	}
	replayHead := headXform(head)
	if _, err := stream.Write(replayHead); err != nil {
		h.observeRequest("replay_head_failed")
		return
	}
	h.observeRequest("ok")
	h.observeBytes("visitor_to_client", int64(len(replayHead)))
	// per-tunnel byte attribution (see metered.go / http.go).
	inC, outC := proxyMeters(sess, target.ProxyID)
	inC.Add(uint64(len(replayHead)))

	h.logger.Info("proxying https",
		"host", host, "method", method, "path", path,
		"session_id", target.SessionID, "proxy_id", target.ProxyID)

	// Per-session bandwidth limiter.
	lim := sess.LimiterFor(target.ProxyID)
	type result struct {
		dir   string
		bytes int64
		err   error
	}
	errCh := make(chan result, 2)
	// Live byte metering — see metered.go and the matching block in http.go
	// for why both halves are wrapped instead of posting totals on close.
	// Wrap the visitor→stream half with the request-boundary counter (see
	// reqcount.go) so keepalive requests are metered against the per-day cap.
	reqCounter := newRequestCounter(head, sess.AllowHTTPReq)
	// On a tunnel that asks visitors who they are, every later request on this
	// connection is checked too, before any of it is forwarded. See http.go for
	// why the policy is read again.
	from, to := io.Reader(br), io.Writer(visitor)
	if proxy.LoadPolicy().RequiresVisitorAuth() {
		gate := newVisitorGate(visitor, br, head, proxy, host, true, func(outcome string) {
			h.observeRequest(outcome)
			if isAuthDenial(outcome) {
				noteAccessAddr(sess, target.ProxyID, visitor.RemoteAddr(), accesslog.DeniedAuth)
			}
		})
		defer gate.close()
		from, to = gate, gate.responses
	}
	vsrc := wrapHeadTransform(from, headXform, head)
	go func() {
		n, e := io.Copy(newBytesMeter(lim.Writer(stream), inC), reqCounter.wrap(vsrc))
		errCh <- result{"visitor->stream", n, e}
	}()
	go func() {
		n, e := io.Copy(newBytesMeter(lim.Writer(to), outC), stream)
		errCh <- result{"stream->visitor", n, e}
	}()
	first := <-errCh
	switch first.dir {
	case "visitor->stream":
		h.observeBytes("visitor_to_client", first.bytes)
	case "stream->visitor":
		h.observeBytes("client_to_visitor", first.bytes)
	}
	h.logger.Debug("https direction finished",
		"dir", first.dir, "bytes", first.bytes, "err", first.err,
		"proxy_id", target.ProxyID)
}

func (h *HTTPS) observeRequest(outcome string) {
	if h.opts.Observer != nil {
		h.opts.Observer.OnVisitorRequest("https", outcome)
	}
}

func (h *HTTPS) observeBytes(direction string, n int64) {
	if h.opts.Observer != nil {
		h.opts.Observer.OnBytesTransferred("https", direction, n)
	}
}
