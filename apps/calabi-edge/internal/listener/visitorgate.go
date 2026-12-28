package listener

import (
	"bytes"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/calabinet/calabi/apps/calabi-edge/internal/policy"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/session"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/visitorerr"
)

// visitorgate.go — per-REQUEST enforcement of Basic auth and login on the
// connections of a tunnel that requires them.
//
// The listeners check request #1 before opening the upstream. Checking only
// that one trusts the connection, and a connection is not a person: a reverse
// proxy in front of the edge (a CDN, nginx with keepalive) puts many visitors on
// one connection, so after the first of them signed in everybody else was let
// through on it.
//
// UNLIKE the other two parsers on this stream (reqcount.go, forwardheaders.go)
// this one never gives up and passes bytes through: whatever it cannot frame
// with certainty is refused, because a request it did not recognise is a request
// it did not check. It is only installed on tunnels that require a visitor to
// authenticate, so everything else keeps the lenient path.

var errVisitorRefused = errors.New("listener: request refused by the tunnel's access policy")

// gateLogin runs the login check for one request, writing the answer to w when
// the request must not be forwarded. "" = let it through; otherwise the metrics
// outcome of the refusal.
func gateLogin(w io.Writer, pol *policy.Policy, head []byte, path, host string, https bool) string {
	if pol.LoginUnavailable() {
		writeVisitorError(w, head, 503, visitorerr.ErrSignInUnavailable)
		return "login_unavailable"
	}
	if pol.GateOAuth(w, path, host, https, headerValue(head, "Cookie"), time.Now()) {
		return "oauth_redirect"
	}
	return ""
}

// isAuthDenial tells the refusals that belong in the tunnel's access log from
// the ones that say nothing about who the visitor is.
func isAuthDenial(outcome string) bool {
	switch outcome {
	case "auth_required", "oauth_redirect", "login_unavailable":
		return true
	}
	return false
}

type gateState int

const (
	gateHead      gateState = iota // collecting a request head
	gateBody                       // left bytes of a Content-Length body remain
	gateChunkSize                  // collecting a chunk-size line
	gateChunkData                  // left bytes of chunk data remain
	gateChunkEnd                   // collecting the CRLF after chunk data
	gateTrailers                   // collecting trailer lines
	gateSwitched                   // the upstream switched protocols: no more HTTP
)

const gateMaxChunkLine = 4 * 1024

// visitorGate is the visitor→upstream reader of a protected connection, starting
// right after request #1's head. A request's bytes come out of Read only once
// the request has passed.
type visitorGate struct {
	src       io.Reader
	conn      net.Conn
	proxy     *session.Proxy
	host      string
	https     bool
	onRefused func(outcome string)
	responses *gateResponses

	state    gateState
	left     int64
	line     []byte // the head or line being collected
	trailers int
	// upgrading: the last request asked to switch protocols, and what follows it
	// is HTTP or not depending on the upstream's answer.
	upgrading bool
	// answeredAt is how many response bytes had been sent when the last request
	// was let through; overlapped is set when the next one started without any
	// more having been sent, i.e. the client did not wait for its answer.
	answeredAt int64
	overlapped bool

	buf     []byte
	carry   []byte // read from src, not processed yet
	out     bytes.Buffer
	refused error
	srcErr  error
	done    chan struct{}
}

// newVisitorGate starts the gate after request #1, whose head the caller has
// already checked — including with framingIsClear.
func newVisitorGate(conn net.Conn, src io.Reader, firstHead []byte, proxy *session.Proxy, host string, https bool,
	onRefused func(outcome string)) *visitorGate {
	g := &visitorGate{
		src: src, conn: conn, proxy: proxy, host: host, https: https, onRefused: onRefused,
		responses: &gateResponses{w: conn},
		buf:       make([]byte, 32*1024),
		done:      make(chan struct{}),
	}
	fr, _ := parseFraming(firstHead)
	g.forwarded(fr)
	return g
}

// close releases a Read that is waiting for the upstream's answer. The handler
// calls it when the connection is over.
func (g *visitorGate) close() { close(g.done) }

func (g *visitorGate) Read(p []byte) (int, error) {
	for {
		switch {
		case g.out.Len() > 0:
			return g.out.Read(p)
		case g.refused != nil:
			return 0, g.refused
		case len(g.carry) > 0:
			g.carry, g.refused = g.process(g.carry)
		case g.srcErr != nil:
			return 0, g.srcErr // a head cut short is dropped, not forwarded
		default:
			var n int
			n, g.srcErr = g.src.Read(g.buf)
			g.carry = g.buf[:n]
		}
	}
}

// process consumes data, moving what may be forwarded to g.out. It returns what
// it has not looked at yet, which is non-empty only when something already in
// g.out has to reach the upstream first.
func (g *visitorGate) process(data []byte) ([]byte, error) {
	for len(data) > 0 {
		switch g.state {
		case gateSwitched:
			g.out.Write(data)
			return nil, nil

		case gateBody, gateChunkData:
			n := int64(len(data))
			if n > g.left {
				n = g.left
			}
			g.out.Write(data[:n])
			data = data[n:]
			if g.left -= n; g.left == 0 {
				if g.state == gateBody {
					g.state = gateHead
				} else {
					g.state = gateChunkEnd
				}
			}

		case gateHead:
			if g.upgrading {
				if g.out.Len() > 0 {
					return data, nil // let the upgrade request reach the upstream
				}
				if g.responses.switched(g.done) {
					g.state = gateSwitched
					continue
				}
				g.upgrading = false
			}
			b := data[0]
			data = data[1:]
			if len(g.line) == 0 {
				if b == '\r' || b == '\n' {
					continue // stray line end between requests
				}
				g.overlapped = g.responses.sent.Load() == g.answeredAt
			}
			g.line = append(g.line, b)
			if len(g.line) > rcMaxHead {
				return nil, g.refuse("bad_framing", func(w io.Writer) { writeStatus(w, 400, "Bad Request") })
			}
			if b != '\n' || !endsWithHeaderTerminator(g.line) {
				continue
			}
			head := g.line
			g.line = nil
			if err := g.check(head); err != nil {
				return nil, err
			}

		default: // the line-based parts of a chunked body
			b := data[0]
			data = data[1:]
			g.line = append(g.line, b)
			if len(g.line) > gateMaxChunkLine {
				return nil, g.badBody()
			}
			if b != '\n' {
				continue
			}
			line := g.line
			g.line = nil
			if !bytes.HasSuffix(line, []byte("\r\n")) || bytes.IndexByte(line[:len(line)-2], '\r') >= 0 {
				return nil, g.badBody()
			}
			g.out.Write(line)
			text := string(line[:len(line)-2])
			switch g.state {
			case gateChunkSize:
				size, ok := parseChunkSize(text)
				if !ok {
					return nil, g.badBody()
				}
				g.left, g.state = size, gateChunkData
				if size == 0 {
					g.state, g.trailers = gateTrailers, 0
				}
			case gateChunkEnd:
				if text != "" {
					return nil, g.badBody()
				}
				g.state = gateChunkSize
			case gateTrailers:
				if g.trailers += len(line); g.trailers > rcMaxHead {
					return nil, g.badBody()
				}
				if text == "" {
					g.state = gateHead
				}
			}
		}
	}
	return nil, nil
}

// check decides about one complete request head and, when it passes, forwards it
// and sets up its body.
func (g *visitorGate) check(head []byte) error {
	fr, ok := parseFraming(head)
	if !ok {
		return g.refuse("bad_framing", func(w io.Writer) { writeStatus(w, 400, "Bad Request") })
	}
	// This connection was routed by its first request. One for another name
	// belongs to another tunnel, and answering it with this one's login would
	// send its visitor to the wrong place.
	if !strings.EqualFold(headerValue(head, "Host"), g.host) {
		return g.refuse("misdirected", func(w io.Writer) { writeStatus(w, 421, "Misdirected Request") })
	}
	// The CURRENT policy, so an edit applies to connections already open.
	pol := g.proxy.LoadPolicy()
	if !pol.CheckBasicAuth(headerValue(head, "Authorization")) {
		return g.refuse("auth_required", func(w io.Writer) { write401(w, head, basicAuthRealm) })
	}
	var answer bytes.Buffer
	if outcome := gateLogin(&answer, pol, head, fr.target, g.host, g.https); outcome != "" {
		return g.refuse(outcome, func(w io.Writer) { _, _ = w.Write(answer.Bytes()) })
	}
	g.out.Write(head)
	g.forwarded(fr)
	return nil
}

// forwarded sets the state that follows a request that was let through.
func (g *visitorGate) forwarded(fr framing) {
	g.answeredAt = g.responses.sent.Load()
	switch {
	case fr.chunked:
		g.state = gateChunkSize
	case fr.length > 0:
		g.state, g.left = gateBody, fr.length
	default:
		g.state = gateHead
	}
	if fr.upgrade {
		g.upgrading = true
		g.responses.watchSwitch()
	}
}

// badBody ends the connection without an answer: the request it belongs to was
// already forwarded, and the upstream may be answering it.
func (g *visitorGate) badBody() error {
	g.onRefused("bad_framing")
	return errVisitorRefused
}

// refuse answers the visitor in place of the upstream and ends the connection.
//
// Only when the client waited for its previous answer. Otherwise that answer may
// still be on its way, and ours would land in the middle of it; the connection
// just closes, and the client repeats the request on a new one.
func (g *visitorGate) refuse(outcome string, answer func(io.Writer)) error {
	g.onRefused(outcome)
	if !g.overlapped {
		// Bounded: a visitor that does not read must not hold this open.
		_ = g.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		g.responses.replace(answer)
	}
	return errVisitorRefused
}

// gateResponses is the upstream→visitor writer of a protected connection.
type gateResponses struct {
	w    io.Writer
	sent atomic.Int64 // bytes handed to the visitor, counted before they are written

	mu       sync.Mutex
	replaced bool
	// The answer to an upgrade request: seen collects its first bytes until
	// verdict can be closed with isSwitch set.
	verdict  chan struct{}
	seen     []byte
	isSwitch bool
}

func (r *gateResponses) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.replaced {
		return 0, errVisitorRefused
	}
	r.sent.Add(int64(len(p)))
	if r.verdict != nil {
		r.inspect(p)
	}
	return r.w.Write(p)
}

// replace writes the edge's own answer and lets nothing of the upstream follow.
func (r *gateResponses) replace(answer func(io.Writer)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.replaced = true
	answer(r.w)
}

// watchSwitch starts looking at the next response, before its request is
// forwarded.
func (r *gateResponses) watchSwitch() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.verdict, r.seen, r.isSwitch = make(chan struct{}), nil, false
}

// inspect finds the status of the watched response, skipping interim ones.
// Called with mu held.
func (r *gateResponses) inspect(p []byte) {
	decide := func(yes bool) {
		r.isSwitch = yes
		close(r.verdict)
		r.verdict, r.seen = nil, nil
	}
	if room := rcMaxHead - len(r.seen); len(p) > room {
		p = p[:room]
	}
	r.seen = append(r.seen, p...)
	for len(r.seen) >= len("HTTP/1.1 101") {
		status := string(r.seen[9:12])
		switch {
		case !bytes.HasPrefix(r.seen, []byte("HTTP/1.")) || status[0] != '1':
			decide(false)
			return
		case status == "101":
			decide(true)
			return
		}
		end := bytes.Index(r.seen, []byte("\r\n\r\n"))
		if end < 0 {
			if len(r.seen) >= rcMaxHead {
				decide(false)
			}
			return
		}
		r.seen = r.seen[end+4:]
	}
}

// switched waits for the watched response and reports whether the upstream
// switched protocols. false when done closes first.
func (r *gateResponses) switched(done <-chan struct{}) bool {
	r.mu.Lock()
	verdict := r.verdict
	r.mu.Unlock()
	if verdict != nil {
		select {
		case <-verdict:
		case <-done:
			return false
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.isSwitch
}

// framing is what a request head says about where the request ends.
type framing struct {
	target  string
	length  int64
	chunked bool
	upgrade bool
}

// framingIsClear reports whether everybody reading this head would agree on
// where the request ends.
func framingIsClear(head []byte) bool {
	_, ok := parseFraming(head)
	return ok
}

// parseFraming reads a head strictly. ok=false for anything two HTTP
// implementations could read differently: that difference is a request the
// upstream serves and this edge never saw.
func parseFraming(head []byte) (fr framing, ok bool) {
	text, found := strings.CutSuffix(string(head), "\r\n\r\n")
	if !found {
		return fr, false
	}
	lines := strings.Split(text, "\r\n")
	for _, ln := range lines {
		if strings.ContainsAny(ln, "\r\n\x00") {
			return fr, false
		}
	}
	request := strings.Split(lines[0], " ")
	if len(request) != 3 || request[0] == "" || request[1] == "" ||
		(request[2] != "HTTP/1.1" && request[2] != "HTTP/1.0") {
		return fr, false
	}
	fr.target = request[1]
	hosts, lengthText := 0, ""
	for _, ln := range lines[1:] {
		name, value, found := strings.Cut(ln, ":")
		// No name, a folded line, or a space before the colon.
		if !found || name == "" || strings.ContainsAny(name, " \t") {
			return fr, false
		}
		value = strings.Trim(value, " \t")
		switch strings.ToLower(name) {
		case "host":
			hosts++
		case "transfer-encoding":
			if fr.chunked || !strings.EqualFold(value, "chunked") {
				return fr, false
			}
			fr.chunked = true
		case "content-length":
			if lengthText != "" && lengthText != value {
				return fr, false
			}
			n, err := strconv.ParseUint(value, 10, 63)
			if err != nil {
				return fr, false
			}
			lengthText, fr.length = value, int64(n)
		case "upgrade":
			fr.upgrade = fr.upgrade || value != ""
		}
	}
	if hosts != 1 || (fr.chunked && (lengthText != "" || request[2] == "HTTP/1.0")) {
		return fr, false
	}
	return fr, true
}

// parseChunkSize reads a chunk-size line without its CRLF. Extensions are
// allowed and ignored.
func parseChunkSize(line string) (int64, bool) {
	size, _, _ := strings.Cut(line, ";")
	n, err := strconv.ParseUint(strings.TrimRight(size, " \t"), 16, 63)
	return int64(n), err == nil
}
