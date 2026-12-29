// Package relay is the controller side of Mac remote control that lives in the local daemon.
// A page in the desktop client opens a WebSocket to the
// daemon; the daemon connects to the Mac's port 17403 over the mesh and passes protocol frames
// both ways. Every WebSocket message is exactly one frame of the Mac's protocol, so the page
// speaks the protocol itself and the daemon never has to decode video.
//
// When the Mac has nobody logged in and offers its login window, the stream behind port 17403 is
// the system screen sharing (RFB). The daemon then takes the RFB side and gives the page pictures
// and input of the same shape as in a normal session (login.go).
package relay

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/net/websocket"

	"github.com/calabinet/calabi/apps/client/internal/macremote/session"
	remotevideo "github.com/calabinet/calabi/apps/client/internal/remote/video"
)

// Frames the daemon adds for the page. They sit above the ranges the Mac uses (1..8, 101..107,
// 201..205).
const (
	TypeConnecting byte = 240 // {} the daemon is dialling the Mac
	TypeConnected  byte = 241 // {"ip":"100.64.x.y"} the Mac answered
	TypeFailed     byte = 242 // {"code":"...","reason":"..."} the session is over; the page may retry
	TypePicture    byte = 243 // login window picture: u16 width, u16 height of the Mac screen, JPEG
	TypeLoginNet   byte = 244 // how the login window pictures are arriving, see loginNet
)

// Failure codes in a TypeFailed frame.
const (
	CodeOffline        = "offline"          // the mesh is down, or the device is not reachable
	CodeRefused        = "refused"          // the Mac does not listen: remote control is off
	CodeTimeout        = "timeout"          // no answer from the Mac
	CodeNotOwnDevice   = "not_own_device"   // not a Mac of the same account
	CodeBusy           = "busy"             // this daemon already has a session
	CodeBadRequest     = "bad_request"      // the first message was wrong
	CodeAccountNeeded  = "account_required" // the login window needs the Mac account and password
	CodeLoginHandover  = "login_handover"   // the password went in; reconnect for the desktop
	CodeLoginFailed    = "login_failed"     // the screen sharing refused the account
	CodeProtocol       = "protocol"         // the page or the Mac broke the protocol
	CodeTooSlow        = "too_slow"         // the page cannot keep up
	CodeUnauthorized   = "unauthorized"
	maxFirstMessage    = 4096
	queueDepth         = 64
	defaultDialTimeout = 10 * time.Second
)

// Config wires the relay to the daemon.
type Config struct {
	// Token says whether a local token is the daemon's current one.
	Token func(string) bool
	// Resolve maps what the page names (the device's overlay address) to the address of a Mac of
	// the same account that may be dialled.
	Resolve func(peer string) (netip.Addr, error)
	// Dial connects to the Mac; the default dials TCP.
	Dial func(ctx context.Context, addr string) (net.Conn, error)
	// DialScreen starts the screen sharing client on conn (login window mode); the default is the
	// RFB client of this repository.
	DialScreen func(conn net.Conn, user, pass string) (Screen, error)
	Logger     *slog.Logger

	// DialTimeout bounds the mesh TCP dial.
	DialTimeout time.Duration
	// WriteTimeout bounds one write to the page.
	WriteTimeout time.Duration
	// QuietAfter is how long a host may say nothing before it is asked whether it is still there,
	// and ProbeTimeout how long it has to answer.
	QuietAfter   time.Duration
	ProbeTimeout time.Duration
	// PictureEvery is the shortest time between two login window pictures.
	PictureEvery time.Duration
	// Port is the remote host TCP port (defaults to 17403 for Mac; 17404 for Windows).
	Port int
	// ProtocolVersion is the outer Hello protocol version (defaults to 1 for Mac; 2 for Windows).
	ProtocolVersion int
	// ControllerLimit validates frame types and payload limits from the page
	// (defaults to macremote/session.ControllerLimit; Windows supplies winremote/session.ControllerLimit).
	ControllerLimit func(byte) int
	// TargetLabel is used in user-facing error messages and logs (defaults to "Mac").
	TargetLabel string
}

// ErrNotOwnDevice is what Resolve returns for a device that is not a Mac of the same account.
var ErrNotOwnDevice = errors.New("not a Mac of this account")

// Service accepts page connections.
type Service struct {
	cfg    Config
	active atomic.Bool
}

// New returns a relay with defaults filled in.
func New(cfg Config) *Service {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = defaultDialTimeout
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 5 * time.Second
	}
	if cfg.QuietAfter <= 0 {
		cfg.QuietAfter = defaultQuietAfter
	}
	if cfg.ProbeTimeout <= 0 {
		cfg.ProbeTimeout = defaultProbeTimeout
	}
	if cfg.PictureEvery <= 0 {
		cfg.PictureEvery = 250 * time.Millisecond
	}
	if cfg.Dial == nil {
		cfg.Dial = func(ctx context.Context, addr string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", addr)
		}
	}
	if cfg.DialScreen == nil {
		cfg.DialScreen = dialRFB
	}
	if cfg.Port <= 0 {
		cfg.Port = session.Port
	}
	if cfg.ProtocolVersion <= 0 {
		cfg.ProtocolVersion = session.ProtocolVersion
	}
	if cfg.ControllerLimit == nil {
		cfg.ControllerLimit = session.ControllerLimit
	}
	if cfg.TargetLabel == "" {
		cfg.TargetLabel = "Mac"
	}
	return &Service{cfg: cfg}
}

// Handler is the WebSocket endpoint. A page reaches it only from the daemon's own origin on a
// loopback address, so another web page cannot drive it.
func (s *Service) Handler() http.Handler {
	return websocket.Server{
		Handshake: func(c *websocket.Config, r *http.Request) error {
			if !loopbackOrigin(r) {
				return errors.New("origin not allowed")
			}
			return nil
		},
		Handler: s.serve,
	}
}

// loopbackOrigin accepts a request whose Host is a loopback address and whose Origin is that
// same host.
func loopbackOrigin(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if host != "localhost" {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.IsLoopback() {
			return false
		}
	}
	o, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || o.Host != r.Host || (o.Scheme != "http" && o.Scheme != "https") {
		return false
	}
	return true
}

// firstMessage is what the page sends right after the WebSocket opens.
type firstMessage struct {
	Token    string `json:"token"`
	Peer     string `json:"peer"`
	Name     string `json:"name"`
	Account  string `json:"account,omitempty"`
	Password string `json:"password,omitempty"`
	// Audio asks the Mac to play its sound here for this session.
	Audio bool `json:"audio,omitempty"`
	// Files allows copying files in this session.
	Files bool `json:"files,omitempty"`
	// Privacy requests physical screen privacy on Windows hosts.
	Privacy *bool `json:"privacy,omitempty"`
	// VideoProtocol advertises supported video protocol versions (e.g. [1, 2] or [2]) in Hello.
	VideoProtocol []int `json:"video_protocol,omitempty"`
	// Display is the picture size the page will ask for, so a Windows host makes its virtual
	// display that size from the start.
	Display *displaySize `json:"display,omitempty"`
}

type displaySize struct {
	W     int `json:"w"`
	H     int `json:"h"`
	Hz    int `json:"hz,omitempty"`
	Scale int `json:"scale,omitempty"`
}

type page struct {
	ws      *websocket.Conn
	wmu     sync.Mutex
	timeout time.Duration
}

// send writes one frame as one binary message.
func (p *page) send(f session.Frame) error {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	_ = p.ws.SetWriteDeadline(time.Now().Add(p.timeout))
	return websocket.Message.Send(p.ws, f.Encode())
}

func (p *page) fail(code, reason string) {
	_ = p.send(session.JSONFrame(TypeFailed, map[string]string{"code": code, "reason": reason}))
}

func (s *Service) serve(ws *websocket.Conn) {
	defer ws.Close()
	ws.PayloadType = websocket.BinaryFrame
	// Bounds the first message; after it the page's frames are read as a stream (readFromPage),
	// each one bounded by its type's limit.
	ws.MaxPayloadBytes = 5 + session.ClipboardImageLimit
	pg := &page{ws: ws, timeout: s.cfg.WriteTimeout}
	log := s.cfg.Logger

	// 1. The first message carries the token, the Mac, and in login window mode the account.
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	var raw []byte
	if err := websocket.Message.Receive(ws, &raw); err != nil || len(raw) > maxFirstMessage {
		return
	}
	_ = ws.SetReadDeadline(time.Time{})
	var first firstMessage
	err := json.Unmarshal(raw, &first)
	for i := range raw {
		raw[i] = 0
	}
	if err != nil {
		pg.fail(CodeBadRequest, "malformed first message")
		return
	}
	defer func() { first.Password = "" }()
	if s.cfg.Token == nil || !s.cfg.Token(first.Token) {
		pg.fail(CodeUnauthorized, "local token mismatch")
		return
	}
	if len(first.Name) > 64 {
		first.Name = first.Name[:64]
	}
	if first.Name == "" {
		first.Name = "calabi"
	}

	// 2. Only one session at a time.
	if !s.active.CompareAndSwap(false, true) {
		pg.fail(CodeBusy, fmt.Sprintf("a %s remote control session is already open on this computer", s.cfg.TargetLabel))
		return
	}
	defer s.active.Store(false)

	// 3. Which target host.
	resolveStart := time.Now()
	ip, err := s.cfg.Resolve(first.Peer)
	resolveMS := time.Since(resolveStart).Milliseconds()
	if err != nil {
		if errors.Is(err, ErrNotOwnDevice) {
			pg.fail(CodeNotOwnDevice, fmt.Sprintf("this device is not a %s of your account", s.cfg.TargetLabel))
		} else {
			pg.fail(CodeOffline, "the mesh is not ready")
		}
		return
	}
	connecting := map[string]int64{}
	if s.cfg.TargetLabel == "Mac" {
		connecting["resolve_ms"] = resolveMS
	}
	_ = pg.send(session.JSONFrame(TypeConnecting, connecting))

	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.DialTimeout)
	dialStart := time.Now()
	addr := net.JoinHostPort(ip.String(), strconv.Itoa(s.cfg.Port))
	conn, err := s.cfg.Dial(ctx, addr)
	dialMS := time.Since(dialStart).Milliseconds()
	cancel()
	if err != nil {
		code := CodeOffline
		switch {
		case errors.Is(err, syscall.ECONNREFUSED), isRefused(err):
			code = CodeRefused
		case errors.Is(err, context.DeadlineExceeded), isTimeout(err):
			code = CodeTimeout
		}
		log.Info("remote relay: could not reach host", "target", s.cfg.TargetLabel, "peer", ip.String(), "port", s.cfg.Port, "code", code)
		pg.fail(code, fmt.Sprintf("could not reach the %s", s.cfg.TargetLabel))
		return
	}
	defer conn.Close()
	connected := map[string]any{"ip": ip.String()}
	if s.cfg.TargetLabel == "Mac" {
		connected["dial_ms"] = dialMS
	}
	_ = pg.send(session.JSONFrame(TypeConnected, connected))

	// 4. Introduce ourselves and read the answer.
	// With an account and password the host checks them first, in every state it is in.
	verify := first.Account != "" && first.Password != ""
	hello := map[string]any{"version": s.cfg.ProtocolVersion, "name": first.Name}
	if first.Audio {
		hello["audio"] = true
	}
	if first.Files {
		hello["files"] = true
	}
	if first.Privacy != nil {
		hello["privacy"] = *first.Privacy
	}
	if verify {
		hello["verify"] = true
	}
	if d := first.Display; d != nil && d.W >= 320 && d.W <= 4096 && d.H >= 320 && d.H <= 4096 {
		hello["display"] = d
	}
	if len(first.VideoProtocol) > 0 {
		var vp []int
		for _, v := range first.VideoProtocol {
			if (v == remotevideo.ProtocolV1 || v == remotevideo.ProtocolV2) && len(vp) < remotevideo.MaxFrameVersions {
				vp = append(vp, v)
			}
		}
		if len(vp) > 0 {
			hello["video_protocol"] = vp
		}
	}
	out := session.JSONFrame(session.TypeHello, hello).Encode()
	if verify {
		vf := session.JSONFrame(session.TypeVerify, map[string]string{"account": first.Account, "password": first.Password})
		out = append(out, vf.Encode()...)
		for i := range vf.Payload {
			vf.Payload[i] = 0
		}
	}
	_, werr := conn.Write(out)
	for i := range out {
		out[i] = 0
	}
	if werr != nil {
		pg.fail(CodeOffline, "the Mac closed the connection")
		return
	}
	// A freshly logged-in Mac (especially a VM) can take >60s for the desktop, guard and capture
	// process to come up; keep this below the page's 120s HANDOVER_GIVE_UP_MS so normal handovers
	// are not cut off prematurely.
	_ = conn.SetReadDeadline(time.Now().Add(110 * time.Second))
	answer, err := session.ReadFrame(conn, func(byte) int { return 1 << 20 })
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		pg.fail(CodeOffline, "the Mac did not answer")
		return
	}
	if err := pg.send(answer); err != nil {
		return
	}
	if answer.Type != session.TypeReady {
		return // busy or a refusal: the page has the reason, the Mac hangs up
	}
	var ready struct {
		Mode string `json:"mode"`
	}
	_ = json.Unmarshal(answer.Payload, &ready)
	if ready.Mode == "login" {
		s.serveLogin(pg, ws, conn, first, answer.Payload)
		return
	}
	heard := newHeardConn(conn)
	ended := make(chan struct{})
	defer close(ended)
	go s.watch(heard, addr, ended)
	s.pipe(pg, ws, heard)
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// relayQueue is a bounded FIFO queue between the Mac TCP stream and the local WebSocket page.
// Droppable frames (video, audio, cursor, stats) are refused when full; non-droppable control
// frames atomically evict queued droppable frames first so a burst of video during WebView
// fullscreen startup never tears down the session with CodeTooSlow.
type relayQueue struct {
	mu     sync.Mutex
	frames []session.Frame
	cap    int
	closed bool
	notify chan struct{}
}

func newRelayQueue(capacity int) *relayQueue {
	return &relayQueue{
		frames: make([]session.Frame, 0, capacity),
		cap:    capacity,
		notify: make(chan struct{}, 1),
	}
}

func isDroppableRelayFrame(t byte) bool {
	switch t {
	case session.TypeVideo, session.TypeVideoV2, session.TypeAudio, session.TypeCursor, session.TypeStats:
		return true
	default:
		return false
	}
}

func (q *relayQueue) signal() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

func (q *relayQueue) push(f session.Frame) (ok bool, evictedVideo bool) {
	droppable := isDroppableRelayFrame(f.Type)
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false, false
	}
	if f.Type == session.TypeVideoConfig {
		// Proactively clear stale video frames from prior generations without flagging congestion.
		kept := q.frames[:0]
		for _, item := range q.frames {
			if item.Type == session.TypeVideo || item.Type == session.TypeVideoV2 {
				continue
			}
			kept = append(kept, item)
		}
		clear(q.frames[len(kept):])
		q.frames = kept
	}
	if len(q.frames) >= q.cap {
		if droppable {
			return false, false
		}
		kept := q.frames[:0]
		for _, item := range q.frames {
			if isDroppableRelayFrame(item.Type) {
				if item.Type == session.TypeVideo || item.Type == session.TypeVideoV2 {
					evictedVideo = true
				}
				continue
			}
			kept = append(kept, item)
		}
		clear(q.frames[len(kept):])
		q.frames = kept
		if len(q.frames) >= q.cap {
			return false, evictedVideo
		}
	}
	q.frames = append(q.frames, f)
	q.signal()
	return true, evictedVideo
}

func (q *relayQueue) pop() (session.Frame, bool) {
	for {
		q.mu.Lock()
		if len(q.frames) > 0 {
			f := q.frames[0]
			copy(q.frames, q.frames[1:])
			q.frames[len(q.frames)-1] = session.Frame{}
			q.frames = q.frames[:len(q.frames)-1]
			q.mu.Unlock()
			return f, true
		}
		if q.closed {
			q.mu.Unlock()
			return session.Frame{}, false
		}
		q.mu.Unlock()
		<-q.notify
	}
}

func (q *relayQueue) close() {
	q.mu.Lock()
	if !q.closed {
		q.closed = true
		q.signal()
	}
	q.mu.Unlock()
}

// pipe passes frames both ways until one side ends.
func (s *Service) pipe(pg *page, ws *websocket.Conn, conn net.Conn) {
	// Only the writer and the page reader report; the Mac reader ends by closing the queue, so the
	// writer first passes on everything the Mac sent (its last words included).
	done := make(chan struct{}, 2)
	var once sync.Once
	stop := func() { once.Do(func() { ws.Close(); conn.Close() }) }
	defer stop()

	// Mac to page. The queue between the two decouples the Mac's pace from the page's: video the
	// page cannot take is dropped until the next key frame; control frames evict queued video/audio/
	// cursor/stats before concluding the page is stuck.
	queue := newRelayQueue(queueDepth)
	go func() {
		needKey := false
		var lastAsk time.Time
		askKey := func() {
			needKey = true
			if time.Since(lastAsk) > time.Second {
				lastAsk = time.Now()
				_, _ = conn.Write(session.Frame{Type: session.TypeKeyframe}.Encode())
			}
		}
		for {
			f, err := session.ReadFrame(conn, func(byte) int { return 16 << 20 })
			if err != nil {
				queue.close()
				return
			}
			if f.Type == session.TypeVideoConfig {
				// Reset congestion keyframe gate and proactively evict old queued video frames.
				needKey = false
				ok, _ := queue.push(f)
				if !ok {
					pg.fail(CodeTooSlow, "the page cannot keep up")
					queue.close()
					return
				}
				continue
			}
			if f.Type == session.TypeVideo || f.Type == session.TypeVideoV2 {
				minLen := remotevideo.V1HeaderSize
				if f.Type == session.TypeVideoV2 {
					minLen = remotevideo.V2HeaderSize
				}
				if len(f.Payload) < minLen {
					continue
				}
				key := f.Payload[16]&1 == 1
				if needKey && !key {
					continue
				}
				if ok, _ := queue.push(f); ok {
					if key {
						needKey = false
					}
				} else {
					askKey()
				}
				continue
			}
			if isDroppableRelayFrame(f.Type) {
				// Audio, cursor and stats that do not fit are dropped like pictures, never the reason to end the session.
				queue.push(f)
				continue
			}
			ok, evictedVideo := queue.push(f)
			if evictedVideo {
				askKey()
			}
			if !ok {
				pg.fail(CodeTooSlow, "the page cannot keep up")
				queue.close()
				return
			}
		}
	}()
	go func() {
		defer func() { done <- struct{}{} }()
		for {
			f, ok := queue.pop()
			if !ok {
				return
			}
			if err := pg.send(f); err != nil {
				return
			}
		}
	}()

	// Page to remote host.
	go func() {
		defer func() { done <- struct{}{} }()
		for {
			f, err := readFromPageWithLimit(ws, s.cfg.ControllerLimit)
			if err != nil {
				if errors.Is(err, errFromPage) {
					pg.fail(CodeProtocol, err.Error())
				}
				return
			}
			out := f.Encode()
			_, werr := conn.Write(out)
			if f.Type == session.TypeUnlock || f.Type == session.TypeVerify {
				// The password has gone out; do not keep it in memory.
				for i := range f.Payload {
					f.Payload[i] = 0
				}
				for i := range out {
					out[i] = 0
				}
			}
			if werr != nil {
				return
			}
		}
	}()
	<-done // either side ending ends the session; stop() closes the other
}

// errFromPage marks a page frame that breaks the rules, as opposed to the connection ending.
var errFromPage = errors.New("not allowed from the page")

// readFromPage reads the page's next frame: one of a type and size a controller may send. The
// WebSocket is read as one stream of bytes, not message by message, and each frame's own header
// says where it ends. A browser may send a large message as several WebSocket fragments,
// and read message by message
// each piece would look like a broken frame.
func readFromPage(r io.Reader) (session.Frame, error) {
	return readFromPageWithLimit(r, session.ControllerLimit)
}

func readFromPageWithLimit(r io.Reader, limitFn func(byte) int) (session.Frame, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return session.Frame{}, err
	}
	t, n := hdr[0], int(binary.BigEndian.Uint32(hdr[1:]))
	if t == session.TypeHello {
		return session.Frame{}, fmt.Errorf("%w: the daemon introduces itself, not the page", errFromPage)
	}
	if limitFn == nil {
		limitFn = session.ControllerLimit
	}
	if limit := limitFn(t); limit < 0 || n > limit {
		return session.Frame{}, fmt.Errorf("%w: frame type %d (%d bytes)", errFromPage, t, n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return session.Frame{}, err
	}
	return session.Frame{Type: t, Payload: payload}, nil
}

// parseFromPage checks that msg is exactly one frame a controller may send.
func parseFromPage(msg []byte) (session.Frame, error) {
	r := bytes.NewReader(msg)
	f, err := readFromPage(r)
	if err == nil && r.Len() != 0 {
		err = errors.New("bytes after the frame")
	}
	return f, err
}

// isRefused recognises a refused connection however the dialer words it: the mesh's own network
// stack does not return the operating system's error value.
func isRefused(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "refused")
}
