package relay

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"log/slog"
	"net"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"github.com/calabinet/calabi/apps/client/internal/macremote/rfb"
	"github.com/calabinet/calabi/apps/client/internal/macremote/session"
)

const testToken = "local-token"

var loopback = netip.MustParseAddr("127.0.0.1")

// fakeMac is a listener standing in for port 17403 of a Mac.
type fakeMac struct {
	ln    net.Listener
	conns chan net.Conn
}

func newFakeMac(t *testing.T) *fakeMac {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m := &fakeMac{ln: ln, conns: make(chan net.Conn, 4)}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			m.conns <- c
		}
	}()
	return m
}

// accept waits for the relay's connection and reads its hello.
func (m *fakeMac) accept(t *testing.T) (net.Conn, map[string]any) {
	t.Helper()
	select {
	case c := <-m.conns:
		t.Cleanup(func() { c.Close() })
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		f, err := session.ReadFrame(c, func(byte) int { return 1 << 20 })
		if err != nil || f.Type != session.TypeHello {
			t.Fatalf("no hello: %v type %d", err, f.Type)
		}
		_ = c.SetReadDeadline(time.Time{})
		var v map[string]any
		_ = json.Unmarshal(f.Payload, &v)
		return c, v
	case <-time.After(5 * time.Second):
		t.Fatal("the relay never connected to the Mac")
		return nil, nil
	}
}

type env struct {
	svc  *Service
	srv  *httptest.Server
	mac  *fakeMac
	logs *syncBuffer
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func newEnv(t *testing.T, mut func(*Config)) *env {
	t.Helper()
	e := &env{mac: newFakeMac(t), logs: &syncBuffer{}}
	cfg := Config{
		Token:   func(s string) bool { return s == testToken },
		Resolve: func(string) (netip.Addr, error) { return loopback, nil },
		Dial: func(ctx context.Context, addr string) (net.Conn, error) {
			return net.Dial("tcp", e.mac.ln.Addr().String())
		},
		Logger:       slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		WriteTimeout: 3 * time.Second,
		PictureEvery: 20 * time.Millisecond,
	}
	if mut != nil {
		mut(&cfg)
	}
	e.svc = New(cfg)
	e.srv = httptest.NewServer(e.svc.Handler())
	t.Cleanup(e.srv.Close)
	return e
}

// dial opens the WebSocket as the page would.
func (e *env) dial(t *testing.T) *websocket.Conn {
	t.Helper()
	host := strings.TrimPrefix(e.srv.URL, "http://")
	ws, err := websocket.Dial("ws://"+host+"/", "", "http://"+host)
	if err != nil {
		t.Fatalf("websocket: %v", err)
	}
	t.Cleanup(func() { ws.Close() })
	return ws
}

func (e *env) open(t *testing.T, first firstMessage) *websocket.Conn {
	t.Helper()
	ws := e.dial(t)
	b, _ := json.Marshal(first)
	if err := websocket.Message.Send(ws, b); err != nil {
		t.Fatal(err)
	}
	return ws
}

func good() firstMessage {
	return firstMessage{Token: testToken, Peer: "100.64.0.38", Name: "test page"}
}

// next reads one frame the daemon sends to the page.
func next(t *testing.T, ws *websocket.Conn) session.Frame {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	var msg []byte
	if err := websocket.Message.Receive(ws, &msg); err != nil {
		t.Fatalf("receive: %v", err)
	}
	if len(msg) < 5 {
		t.Fatalf("short message %v", msg)
	}
	return session.Frame{Type: msg[0], Payload: msg[5:]}
}

func expect(t *testing.T, ws *websocket.Conn, typ byte) session.Frame {
	t.Helper()
	f := next(t, ws)
	if f.Type != typ {
		t.Fatalf("expected frame type %d, got %d (%s)", typ, f.Type, f.Payload)
	}
	return f
}

func failure(t *testing.T, ws *websocket.Conn) map[string]string {
	t.Helper()
	for {
		f := next(t, ws)
		if f.Type == TypeFailed {
			var v map[string]string
			_ = json.Unmarshal(f.Payload, &v)
			return v
		}
	}
}

func closed(t *testing.T, ws *websocket.Conn) {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	var msg []byte
	if err := websocket.Message.Receive(ws, &msg); err == nil {
		t.Fatalf("expected the connection to close, got %v", msg)
	}
}

func sendFrame(t *testing.T, ws *websocket.Conn, f session.Frame) {
	t.Helper()
	if err := websocket.Message.Send(ws, f.Encode()); err != nil {
		t.Fatal(err)
	}
}

func macRead(t *testing.T, c net.Conn) session.Frame {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	f, err := session.ReadFrame(c, func(byte) int { return 16 << 20 })
	if err != nil {
		t.Fatalf("Mac side read: %v", err)
	}
	return f
}

func macSend(t *testing.T, c net.Conn, f session.Frame) {
	t.Helper()
	if _, err := c.Write(f.Encode()); err != nil {
		t.Fatal(err)
	}
}

func video(seq uint32, key bool, size int) session.Frame {
	p := make([]byte, 17+size)
	binary.BigEndian.PutUint32(p[4:8], seq)
	if key {
		p[16] = 1
	}
	return session.Frame{Type: session.TypeVideo, Payload: p}
}

func ready() session.Frame {
	return session.JSONFrame(session.TypeReady, map[string]any{"version": 1, "displays": []any{}})
}

func TestOnlyTheDaemonsOwnOriginMayConnect(t *testing.T) {
	e := newEnv(t, nil)
	host := strings.TrimPrefix(e.srv.URL, "http://")
	for _, origin := range []string{"http://evil.example", "http://127.0.0.1:1", "ftp://" + host} {
		if ws, err := websocket.Dial("ws://"+host+"/", "", origin); err == nil {
			ws.Close()
			t.Fatalf("origin %q was let in", origin)
		}
	}
}

func TestWrongTokenIsRefusedAndNothingIsDialled(t *testing.T) {
	e := newEnv(t, nil)
	first := good()
	first.Token = "guess"
	ws := e.open(t, first)
	if v := failure(t, ws); v["code"] != CodeUnauthorized {
		t.Fatalf("got %v", v)
	}
	select {
	case <-e.mac.conns:
		t.Fatal("the Mac was dialled without a valid token")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestADeviceThatIsNotYourMacIsRefused(t *testing.T) {
	e := newEnv(t, func(c *Config) {
		c.Resolve = func(string) (netip.Addr, error) { return netip.Addr{}, ErrNotOwnDevice }
	})
	ws := e.open(t, good())
	if v := failure(t, ws); v["code"] != CodeNotOwnDevice {
		t.Fatalf("got %v", v)
	}
	select {
	case <-e.mac.conns:
		t.Fatal("dialled a device that is not the user's Mac")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestMeshNotReady(t *testing.T) {
	e := newEnv(t, func(c *Config) {
		c.Resolve = func(string) (netip.Addr, error) { return netip.Addr{}, errors.New("mesh is down") }
	})
	if v := failure(t, e.open(t, good())); v["code"] != CodeOffline {
		t.Fatalf("got %v", v)
	}
}

func TestDialFailuresHaveTheirOwnCodes(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		code string
	}{
		"refused": {fmt.Errorf("dial: %w", syscall.ECONNREFUSED), CodeRefused},
		"timeout": {context.DeadlineExceeded, CodeTimeout},
		"other":   {errors.New("no route to host"), CodeOffline},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, func(c *Config) {
				c.Dial = func(context.Context, string) (net.Conn, error) { return nil, tc.err }
			})
			if v := failure(t, e.open(t, good())); v["code"] != tc.code {
				t.Fatalf("got %v, want %s", v, tc.code)
			}
		})
	}
}

func TestFramesGoBothWaysUnchanged(t *testing.T) {
	e := newEnv(t, nil)
	first := good()
	first.Display = &displaySize{W: 2560, H: 1440, Hz: 120, Scale: 150}
	ws := e.open(t, first)
	mac, hello := e.mac.accept(t)
	d, _ := hello["display"].(map[string]any)
	if d["hz"] != float64(120) || d["scale"] != float64(150) || d["w"] != float64(2560) || d["h"] != float64(1440) {
		t.Fatalf("display lost: %v", hello)
	}
	if hello["name"] != "test page" || hello["version"] != float64(session.ProtocolVersion) {
		t.Fatalf("hello: %v", hello)
	}
	macSend(t, mac, ready())
	for _, stage := range []struct {
		kind byte
		key  string
	}{{TypeConnecting, "resolve_ms"}, {TypeConnected, "dial_ms"}} {
		f := expect(t, ws, stage.kind)
		var data map[string]any
		if err := json.Unmarshal(f.Payload, &data); err != nil {
			t.Fatal(err)
		}
		if ms, ok := data[stage.key].(float64); !ok || ms < 0 {
			t.Fatalf("missing %s: %s", stage.key, f.Payload)
		}
		if stage.kind == TypeConnected && !strings.Contains(string(f.Payload), "127.0.0.1") {
			t.Fatalf("connected: %s", f.Payload)
		}
	}
	expect(t, ws, session.TypeReady)

	v := video(7, true, 1000)
	macSend(t, mac, v)
	got := expect(t, ws, session.TypeVideo)
	if !bytes.Equal(got.Payload, v.Payload) {
		t.Fatal("a video frame was changed on the way")
	}

	input := session.Frame{Type: session.TypeInput, Payload: []byte{1, 0, 0, 0, 1, 0x10, 0x00, 0x20, 0x00}}
	sendFrame(t, ws, input)
	if f := macRead(t, mac); f.Type != session.TypeInput || !bytes.Equal(f.Payload, input.Payload) {
		t.Fatalf("input frame arrived as %v", f)
	}
	sendFrame(t, ws, session.Frame{Type: session.TypePing})
	if f := macRead(t, mac); f.Type != session.TypePing {
		t.Fatalf("ping arrived as %v", f)
	}
}

// Clipboard text goes both ways unchanged, up to the full limit in one page message.
func TestClipboardTextAtTheLimitGoesBothWays(t *testing.T) {
	e := newEnv(t, nil)
	ws := e.open(t, good())
	mac, _ := e.mac.accept(t)
	macSend(t, mac, ready())
	expect(t, ws, TypeConnecting)
	expect(t, ws, TypeConnected)
	expect(t, ws, session.TypeReady)

	text := bytes.Repeat([]byte("剪"), session.ClipboardLimit/3)
	text = append(text, bytes.Repeat([]byte("x"), session.ClipboardLimit-len(text))...)
	sendFrame(t, ws, session.Frame{Type: session.TypeClipboard, Payload: text})
	if f := macRead(t, mac); f.Type != session.TypeClipboard || !bytes.Equal(f.Payload, text) {
		t.Fatalf("clipboard text arrived as type %d, %d bytes", f.Type, len(f.Payload))
	}
	back := session.Frame{Type: session.TypeCaptureClipboard, Payload: []byte("from the Mac\n")}
	macSend(t, mac, back)
	if f := expect(t, ws, session.TypeCaptureClipboard); !bytes.Equal(f.Payload, back.Payload) {
		t.Fatalf("clipboard text from the Mac was changed: %q", f.Payload)
	}
	if _, err := parseFromPage(session.Frame{Type: session.TypeClipboard, Payload: make([]byte, session.ClipboardLimit+1)}.Encode()); err == nil {
		t.Fatal("oversized clipboard text was accepted")
	}
	if _, err := parseFromPage(session.Frame{Type: session.TypeCaptureClipboard, Payload: []byte("x")}.Encode()); err == nil {
		t.Fatal("the page may send the Mac's own clipboard frame")
	}
}

func TestWhatThePageMayNotSendClosesTheSession(t *testing.T) {
	cases := map[string][]byte{
		"hello":        session.JSONFrame(session.TypeHello, map[string]any{"version": 1}).Encode(),
		"unknown type": session.Frame{Type: 77}.Encode(),
		"capture type": session.Frame{Type: session.TypeVideo, Payload: []byte{1}}.Encode(),
		"too big":      session.Frame{Type: session.TypeUnlock, Payload: make([]byte, 257)}.Encode(),
		// A frame split over several messages, or a message ending inside a frame, is no longer
		// a violation: the page's frames are read as a stream (TestFragmentedPageMessagesArriveWhole).
	}
	for name, msg := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, nil)
			ws := e.open(t, good())
			mac, _ := e.mac.accept(t)
			macSend(t, mac, ready())
			expect(t, ws, TypeConnecting)
			expect(t, ws, TypeConnected)
			expect(t, ws, session.TypeReady)
			if err := websocket.Message.Send(ws, msg); err != nil {
				t.Fatal(err)
			}
			if v := failure(t, ws); v["code"] != CodeProtocol {
				t.Fatalf("got %v", v)
			}
			// The Mac sees the connection go: a controller ends a session by hanging up.
			_ = mac.SetReadDeadline(time.Now().Add(3 * time.Second))
			if _, err := session.ReadFrame(mac, func(byte) int { return 1 << 20 }); err == nil {
				t.Fatal("the Mac still got a frame from a bad page")
			}
		})
	}
}

func TestARefusalFromTheMacReachesThePageAndEnds(t *testing.T) {
	e := newEnv(t, nil)
	ws := e.open(t, good())
	mac, _ := e.mac.accept(t)
	macSend(t, mac, session.JSONFrame(session.TypeReject, map[string]string{"reason": "the Mac is logging in", "code": "login_in_progress"}))
	expect(t, ws, TypeConnecting)
	expect(t, ws, TypeConnected)
	f := expect(t, ws, session.TypeReject)
	if !strings.Contains(string(f.Payload), "login_in_progress") {
		t.Fatalf("reject: %s", f.Payload)
	}
	closed(t, ws)
}

func TestOnlyOneSessionAtATime(t *testing.T) {
	e := newEnv(t, nil)
	ws := e.open(t, good())
	mac, _ := e.mac.accept(t)
	macSend(t, mac, ready())
	expect(t, ws, TypeConnecting)
	expect(t, ws, TypeConnected)
	expect(t, ws, session.TypeReady)
	second := e.open(t, good())
	if v := failure(t, second); v["code"] != CodeBusy {
		t.Fatalf("got %v", v)
	}
	// After the first one ends, a new one can start.
	ws.Close()
	waitFor(t, func() bool { return !e.svc.active.Load() })
	third := e.open(t, good())
	mac2, _ := e.mac.accept(t)
	macSend(t, mac2, ready())
	expect(t, third, TypeConnecting)
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestEitherSideEndingEndsTheOther(t *testing.T) {
	t.Run("page hangs up", func(t *testing.T) {
		e := newEnv(t, nil)
		ws := e.open(t, good())
		mac, _ := e.mac.accept(t)
		macSend(t, mac, ready())
		expect(t, ws, TypeConnecting)
		expect(t, ws, TypeConnected)
		expect(t, ws, session.TypeReady)
		ws.Close()
		_ = mac.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, err := session.ReadFrame(mac, func(byte) int { return 1 << 20 }); err == nil {
			t.Fatal("the Mac was not told the controller left")
		}
	})
	t.Run("Mac says goodbye", func(t *testing.T) {
		e := newEnv(t, nil)
		ws := e.open(t, good())
		mac, _ := e.mac.accept(t)
		macSend(t, mac, ready())
		expect(t, ws, TypeConnecting)
		expect(t, ws, TypeConnected)
		expect(t, ws, session.TypeReady)
		macSend(t, mac, session.JSONFrame(session.TypeEnd, map[string]string{"reason": "the person at the Mac used the exit gesture"}))
		mac.Close()
		f := expect(t, ws, session.TypeEnd) // the last words still arrive
		if !strings.Contains(string(f.Payload), "exit gesture") {
			t.Fatalf("end: %s", f.Payload)
		}
		closed(t, ws)
	})
}

func TestThePasswordIsPassedOnAndNeverLogged(t *testing.T) {
	e := newEnv(t, nil)
	first := good()
	first.Account, first.Password = "alice", "hunter2-secret"
	ws := e.open(t, first)
	mac, hello := e.mac.accept(t)
	if hello["verify"] != true {
		t.Fatalf("the hello does not ask for the password check: %v", hello)
	}
	// With an account and password the Mac is given them right after the hello, to check first.
	if v := macRead(t, mac); v.Type != session.TypeVerify || !strings.Contains(string(v.Payload), "hunter2-secret") || !strings.Contains(string(v.Payload), "alice") {
		t.Fatalf("verify frame: %v", v)
	}
	macSend(t, mac, ready())
	expect(t, ws, TypeConnecting)
	expect(t, ws, TypeConnected)
	expect(t, ws, session.TypeReady)
	sendFrame(t, ws, session.Frame{Type: session.TypeUnlock, Payload: []byte("another-secret")})
	f := macRead(t, mac)
	if f.Type != session.TypeUnlock || string(f.Payload) != "another-secret" {
		t.Fatalf("unlock frame: %v", f)
	}
	result := session.JSONFrame(session.TypeUnlockResult, map[string]any{
		"ok": false, "reason": "focus-unconfirmed", "unlock_steps": []string{"ax_trusted", "field_missing"},
	})
	macSend(t, mac, result)
	if got := next(t, ws); got.Type != result.Type || !bytes.Equal(got.Payload, result.Payload) {
		t.Fatal("unlock diagnostics did not reach the page intact")
	}
	ws.Close()
	waitFor(t, func() bool { return !e.svc.active.Load() })
	for _, secret := range []string{"hunter2-secret", "another-secret", testToken} {
		if strings.Contains(e.logs.String(), secret) {
			t.Fatalf("%q is in the log:\n%s", secret, e.logs.String())
		}
	}
}

// Sound: the page's choice reaches the Mac's hello, and sound the page
// cannot keep up with is dropped instead of ending the session.
func TestSoundIsAskedForAndDroppedWhenThePageIsSlow(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.WriteTimeout = 20 * time.Second })
	first := good()
	first.Audio = true
	ws := e.open(t, first)
	mac, hello := e.mac.accept(t)
	if hello["audio"] != true {
		t.Fatalf("the hello does not ask for sound: %v", hello)
	}
	macSend(t, mac, ready())
	expect(t, ws, TypeConnecting)
	expect(t, ws, TypeConnected)
	expect(t, ws, session.TypeReady)

	// The page reads nothing while the Mac sends far more sound than the queue holds.
	unit := session.Frame{Type: session.TypeAudio, Payload: make([]byte, 8+4096)}
	for i := 0; i < 3*queueDepth+2000; i++ {
		_ = mac.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := mac.Write(unit.Encode()); err != nil {
			t.Fatalf("the relay stopped reading from the Mac after %d sound frames: %v", i, err)
		}
	}
	// Then the page catches up and a control frame still gets through.
	marker := session.Frame{Type: session.TypeCaptureClipboard, Payload: []byte("still here")}
	got := make(chan byte, 1<<14)
	go func() {
		for {
			_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
			var msg []byte
			if websocket.Message.Receive(ws, &msg) != nil || len(msg) == 0 {
				close(got)
				return
			}
			got <- msg[0]
		}
	}()
	time.Sleep(200 * time.Millisecond)
	macSend(t, mac, marker)
	for typ := range got {
		if typ == TypeFailed {
			t.Fatal("the session ended because the page fell behind on sound")
		}
		if typ == session.TypeCaptureClipboard {
			return
		}
	}
	t.Fatal("the page never got the frame after the sound")
}

// Files: the page's choice reaches the Mac's hello, a full file chunk
// fits through the WebSocket, and nothing is allowed unless ticked.
func TestFilesAreAskedForAndAFullChunkFits(t *testing.T) {
	e := newEnv(t, nil)
	first := good()
	first.Files = true
	ws := e.open(t, first)
	mac, hello := e.mac.accept(t)
	if hello["files"] != true {
		t.Fatalf("the hello does not allow files: %v", hello)
	}
	macSend(t, mac, ready())
	expect(t, ws, TypeConnecting)
	expect(t, ws, TypeConnected)
	expect(t, ws, session.TypeReady)
	chunk := make([]byte, 5+session.FileChunk)
	chunk[3] = 7
	sendFrame(t, ws, session.Frame{Type: session.TypeFileData, Payload: chunk})
	if f := macRead(t, mac); f.Type != session.TypeFileData || len(f.Payload) != len(chunk) || f.Payload[3] != 7 {
		t.Fatalf("file data at the Mac: type %d, %d bytes", f.Type, len(f.Payload))
	}
	macSend(t, mac, session.JSONFrame(session.TypeFileRead, map[string]any{"offer": "a1", "seq": 1, "index": 0, "offset": 0, "count": 3}))
	expect(t, ws, session.TypeFileRead)
}

// openRaw is open with the TCP connection under the WebSocket kept, so a test can write frames the
// way a browser does and the Go client never does.
func (e *env) openRaw(t *testing.T, first firstMessage) (*websocket.Conn, net.Conn) {
	t.Helper()
	host := strings.TrimPrefix(e.srv.URL, "http://")
	raw, err := net.Dial("tcp", host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	cfg, err := websocket.NewConfig("ws://"+host+"/", "http://"+host)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := websocket.NewClient(cfg, raw)
	if err != nil {
		t.Fatalf("websocket: %v", err)
	}
	b, _ := json.Marshal(first)
	if err := websocket.Message.Send(ws, b); err != nil {
		t.Fatal(err)
	}
	return ws, raw
}

// sendFragmented sends msg as one binary WebSocket message split into fragments of at most
// piece bytes (a first frame, then continuation frames), masked as a client must.
func sendFragmented(t *testing.T, raw net.Conn, msg []byte, piece int) {
	t.Helper()
	mask := [4]byte{0x12, 0x34, 0x56, 0x78}
	for off := 0; off < len(msg); off += piece {
		part := msg[off:min(off+piece, len(msg))]
		var hdr []byte
		op := byte(0) // continuation
		if off == 0 {
			op = 2 // binary
		}
		if off+piece >= len(msg) {
			op |= 0x80 // FIN
		}
		hdr = append(hdr, op)
		switch n := len(part); {
		case n < 126:
			hdr = append(hdr, 0x80|byte(n))
		case n < 1<<16:
			hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
		default:
			hdr = append(hdr, 0x80|127, 0, 0, 0, 0, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
		}
		hdr = append(hdr, mask[:]...)
		body := make([]byte, len(part))
		for i := range part {
			body[i] = part[i] ^ mask[i%4]
		}
		if _, err := raw.Write(append(hdr, body...)); err != nil {
			t.Fatal(err)
		}
	}
}

// A browser sends a large message as several WebSocket fragments (Chromium does past 64 KiB): a
// whole file part must still reach the Mac as one frame, and the session go on.
func TestFragmentedPageMessagesArriveWhole(t *testing.T) {
	e := newEnv(t, nil)
	first := good()
	first.Files = true
	ws, raw := e.openRaw(t, first)
	mac, _ := e.mac.accept(t)
	macSend(t, mac, ready())
	expect(t, ws, TypeConnecting)
	expect(t, ws, TypeConnected)
	expect(t, ws, session.TypeReady)
	chunk := make([]byte, 5+session.FileChunk)
	for i := range chunk {
		chunk[i] = byte(i * 7)
	}
	sendFragmented(t, raw, session.Frame{Type: session.TypeFileData, Payload: chunk}.Encode(), 65536)
	f := macRead(t, mac)
	if f.Type != session.TypeFileData || !bytes.Equal(f.Payload, chunk) {
		t.Fatalf("file data at the Mac: type %d, %d bytes, same=%v", f.Type, len(f.Payload), bytes.Equal(f.Payload, chunk))
	}
	// Even a small frame in odd pieces, and the frame after it on its own.
	sendFragmented(t, raw, session.Frame{Type: session.TypeClipboard, Payload: []byte("hello")}.Encode(), 3)
	sendFragmented(t, raw, session.Frame{Type: session.TypePing}.Encode(), 100)
	if f := macRead(t, mac); f.Type != session.TypeClipboard || string(f.Payload) != "hello" {
		t.Fatalf("clipboard at the Mac: %d %q", f.Type, f.Payload)
	}
	if f := macRead(t, mac); f.Type != session.TypePing {
		t.Fatalf("ping at the Mac: %d", f.Type)
	}
	// The rules still hold for a stream: a frame type the page may not send ends it.
	sendFragmented(t, raw, session.Frame{Type: session.TypeCaptureClipboard, Payload: []byte("x")}.Encode(), 100)
	if v := failure(t, ws); v["code"] != CodeProtocol {
		t.Fatalf("failure: %v", v)
	}
}

func TestNoFilesUnlessAllowed(t *testing.T) {
	e := newEnv(t, nil)
	_ = e.open(t, good())
	_, hello := e.mac.accept(t)
	if _, ok := hello["files"]; ok {
		t.Fatalf("the hello allows files nobody ticked: %v", hello)
	}
}

func TestNoSoundUnlessAsked(t *testing.T) {
	e := newEnv(t, nil)
	_ = e.open(t, good())
	_, hello := e.mac.accept(t)
	if _, ok := hello["audio"]; ok {
		t.Fatalf("the hello asks for sound nobody ticked: %v", hello)
	}
}

// A page that stops reading must not make the daemon grow: video is dropped, a key frame is
// asked for, and the picture comes back at the next key frame.
func TestASlowPageLosesVideoAndAsksForAKeyFrame(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.WriteTimeout = 20 * time.Second })
	ws := e.open(t, good())
	mac, _ := e.mac.accept(t)
	macSend(t, mac, ready())
	expect(t, ws, TypeConnecting)
	expect(t, ws, TypeConnected)
	expect(t, ws, session.TypeReady)

	asked := make(chan struct{})
	go func() {
		for {
			f, err := session.ReadFrame(mac, func(byte) int { return 1 << 20 })
			if err != nil {
				return
			}
			if f.Type == session.TypeKeyframe {
				close(asked)
				return
			}
		}
	}()
	sent := 0
	stop := time.After(15 * time.Second)
flood:
	for seq := uint32(1); ; seq++ {
		select {
		case <-asked:
			break flood
		case <-stop:
			t.Fatal("no key frame request although the page never read")
		default:
		}
		_ = mac.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if _, err := mac.Write(video(seq, false, 64<<10).Encode()); err != nil {
			select {
			case <-asked:
				break flood
			default:
				t.Fatalf("the relay stopped reading from the Mac: %v", err)
			}
		}
		sent++
	}
	// The Mac answers with key frames (it repeats them while the picture is stuck); the page
	// starts reading again and gets one as soon as the queue has room.
	_ = mac.SetWriteDeadline(time.Time{})
	stopKeys := make(chan struct{})
	defer close(stopKeys)
	go func() {
		for seq := uint32(100000); ; seq++ {
			select {
			case <-stopKeys:
				return
			case <-time.After(20 * time.Millisecond):
				if _, err := mac.Write(video(seq, true, 10).Encode()); err != nil {
					return
				}
			}
		}
	}()
	got, sawKey := 0, false
	for !sawKey {
		f := expect(t, ws, session.TypeVideo)
		got++
		sawKey = f.Payload[16]&1 == 1
	}
	if got >= sent {
		t.Fatalf("no frame was dropped (%d sent, %d received)", sent, got)
	}
}

func TestParseFromPage(t *testing.T) {
	if _, err := parseFromPage(session.Frame{Type: session.TypeInput, Payload: make([]byte, 4096)}.Encode()); err != nil {
		t.Fatalf("a full-size input frame was refused: %v", err)
	}
	if _, err := parseFromPage(session.Frame{Type: session.TypeInput, Payload: make([]byte, 4097)}.Encode()); err == nil {
		t.Fatal("an oversized input frame was accepted")
	}
}

// ---- login window mode ----

type fakeScreen struct {
	mu       sync.Mutex
	w, h     int
	changed  chan struct{}
	err      error
	fp       uint32
	pointers [][3]int
	keys     []string
	typed    []string
	closedC  chan struct{}
}

func newFakeScreen(w, h int) *fakeScreen {
	return &fakeScreen{w: w, h: h, changed: make(chan struct{}, 1), fp: 1, closedC: make(chan struct{})}
}
func (s *fakeScreen) Size() (int, int)         { return s.w, s.h }
func (s *fakeScreen) Changed() <-chan struct{} { return s.changed }
func (s *fakeScreen) Err() error               { s.mu.Lock(); defer s.mu.Unlock(); return s.err }
func (s *fakeScreen) Fingerprint() uint32      { s.mu.Lock(); defer s.mu.Unlock(); return s.fp }
func (s *fakeScreen) Close()                   { close(s.closedC) }
func (s *fakeScreen) Image() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, s.w, s.h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = 200, 100, 50, 255
	}
	return img
}
func (s *fakeScreen) Key(sym uint32, down bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys = append(s.keys, fmt.Sprintf("%x/%v", sym, down))
	return nil
}
func (s *fakeScreen) Pointer(b byte, x, y int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pointers = append(s.pointers, [3]int{int(b), x, y})
	return nil
}
func (s *fakeScreen) Tap(sym uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys = append(s.keys, fmt.Sprintf("tap %x", sym))
	return nil
}
func (s *fakeScreen) Type(text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.typed = append(s.typed, text)
	return nil
}
func (s *fakeScreen) fail(err error) { s.mu.Lock(); s.err = err; s.mu.Unlock() }

func loginReady() session.Frame {
	return session.JSONFrame(session.TypeReady, map[string]any{"version": 1, "mode": "login"})
}

func TestLoginWindowNeedsTheAccount(t *testing.T) {
	e := newEnv(t, nil)
	ws := e.open(t, good()) // no account
	mac, _ := e.mac.accept(t)
	macSend(t, mac, loginReady())
	expect(t, ws, TypeConnecting)
	expect(t, ws, TypeConnected)
	expect(t, ws, session.TypeReady)
	if v := failure(t, ws); v["code"] != CodeAccountNeeded {
		t.Fatalf("got %v", v)
	}
}

func TestLoginWindowPicturesAndInput(t *testing.T) {
	scr := newFakeScreen(3000, 1000)
	var gotUser, gotPass string
	e := newEnv(t, func(c *Config) {
		c.DialScreen = func(conn net.Conn, user, pass string) (Screen, error) {
			gotUser, gotPass = user, pass
			return scr, nil
		}
	})
	first := good()
	first.Account, first.Password = "alice", "pw"
	ws := e.open(t, first)
	mac, _ := e.mac.accept(t)
	macSend(t, mac, loginReady())
	expect(t, ws, TypeConnecting)
	expect(t, ws, TypeConnected)
	expect(t, ws, session.TypeReady)

	pic := expect(t, ws, TypePicture)
	if gotUser != "alice" || gotPass != "pw" {
		t.Fatalf("the screen sharing got %q/%q", gotUser, gotPass)
	}
	if w, h := binary.BigEndian.Uint16(pic.Payload[0:2]), binary.BigEndian.Uint16(pic.Payload[2:4]); w != 3000 || h != 1000 {
		t.Fatalf("picture header says %dx%d", w, h)
	}
	img, err := jpeg.Decode(bytes.NewReader(pic.Payload[4:]))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 1500 || b.Dy() != 500 {
		t.Fatalf("picture is %dx%d, want 1500x500", b.Dx(), b.Dy())
	}

	// Input: move to the middle, press, release; a key; text.
	move := []byte{1, 0, 0, 0, 1, 0x80, 0x00, 0x80, 0x00}
	sendFrame(t, ws, session.Frame{Type: session.TypeInput, Payload: move})
	btn := []byte{2, 0, 0, 0, 1, 0x80, 0x00, 0x80, 0x00, 0, 1, 1}
	sendFrame(t, ws, session.Frame{Type: session.TypeInput, Payload: btn})
	btn[10] = 0
	sendFrame(t, ws, session.Frame{Type: session.TypeInput, Payload: btn})
	sendFrame(t, ws, session.Frame{Type: session.TypeInput, Payload: []byte{4, 0, 36, 1, 0, 0, 0, 0, 0, 0, 0, 0}}) // Return down
	sendFrame(t, ws, session.Frame{Type: session.TypeInput, Payload: append([]byte{5}, "ab"...)})
	waitFor(t, func() bool { scr.mu.Lock(); defer scr.mu.Unlock(); return len(scr.typed) == 1 })
	scr.mu.Lock()
	defer scr.mu.Unlock()
	wantX, wantY := 0x8000*2999/65535, 0x8000*999/65535
	want := [][3]int{{0, wantX, wantY}, {1, wantX, wantY}, {0, wantX, wantY}}
	if fmt.Sprint(scr.pointers) != fmt.Sprint(want) {
		t.Fatalf("pointer events %v, want %v", scr.pointers, want)
	}
	if fmt.Sprint(scr.keys) != "[ff0d/true]" || fmt.Sprint(scr.typed) != "[ab]" {
		t.Fatalf("keys %v typed %v", scr.keys, scr.typed)
	}
}

// In the login window mode an unlock frame types the password and presses Return.
func TestUnlockInTheLoginWindowTypesThePasswordAndPressesReturn(t *testing.T) {
	scr := newFakeScreen(800, 600)
	e := newEnv(t, func(c *Config) {
		c.DialScreen = func(net.Conn, string, string) (Screen, error) { return scr, nil }
	})
	first := good()
	first.Account, first.Password = "alice", "pw"
	ws := e.open(t, first)
	mac, _ := e.mac.accept(t)
	macSend(t, mac, loginReady())
	expect(t, ws, TypeConnecting)
	expect(t, ws, TypeConnected)
	expect(t, ws, session.TypeReady)
	expect(t, ws, TypePicture)
	sendFrame(t, ws, session.Frame{Type: session.TypeUnlock, Payload: []byte("Secret-Pass1!")})
	waitFor(t, func() bool { scr.mu.Lock(); defer scr.mu.Unlock(); return len(scr.keys) >= 4 })
	scr.mu.Lock()
	typed, keys := fmt.Sprint(scr.typed), fmt.Sprint(scr.keys)
	scr.mu.Unlock()
	if typed != "[Secret-Pass1!]" || keys != "[ffeb/true tap 61 ffeb/false tap ff0d]" {
		t.Fatalf("typed %s, keys %s", typed, keys)
	}
	// The page learns that the keys went out, for the automatic login's steps.
	var res session.Frame
	for res.Type != session.TypeUnlockResult {
		res = next(t, ws)
	}
	if !strings.Contains(string(res.Payload), `"typed"`) {
		t.Fatalf("unlock result: %s", res.Payload)
	}
	ws.Close()
	waitFor(t, func() bool { return !e.svc.active.Load() })
	if strings.Contains(e.logs.String(), "Secret-Pass1!") {
		t.Fatal("the password is in the log")
	}
}

// A password with characters that cannot be typed key by key is not typed at all.
func TestUnlockWithAnUntypablePasswordTypesNothing(t *testing.T) {
	for name, pw := range map[string]string{"non-ASCII": "pass\u00e9word", "empty": "", "control": "pass\tword"} {
		t.Run(name, func(t *testing.T) {
			scr := newFakeScreen(800, 600)
			e := newEnv(t, func(c *Config) {
				c.DialScreen = func(net.Conn, string, string) (Screen, error) { return scr, nil }
			})
			first := good()
			first.Account, first.Password = "alice", "pw"
			ws := e.open(t, first)
			mac, _ := e.mac.accept(t)
			macSend(t, mac, loginReady())
			expect(t, ws, TypeConnecting)
			expect(t, ws, TypeConnected)
			expect(t, ws, session.TypeReady)
			expect(t, ws, TypePicture)
			sendFrame(t, ws, session.Frame{Type: session.TypeUnlock, Payload: []byte(pw)})
			var res session.Frame
			for res.Type != session.TypeUnlockResult {
				res = next(t, ws)
			}
			if !strings.Contains(string(res.Payload), "unsupported_characters") {
				t.Fatalf("unlock result: %s", res.Payload)
			}
			scr.mu.Lock()
			defer scr.mu.Unlock()
			if len(scr.typed) != 0 || len(scr.keys) != 0 {
				t.Fatalf("something was typed: %v %v", scr.typed, scr.keys)
			}
		})
	}
}

func TestLoginWindowEndsWithAHandoverNotice(t *testing.T) {
	scr := newFakeScreen(800, 600)
	e := newEnv(t, func(c *Config) {
		c.DialScreen = func(net.Conn, string, string) (Screen, error) { return scr, nil }
	})
	first := good()
	first.Account, first.Password = "alice", "pw"
	ws := e.open(t, first)
	mac, _ := e.mac.accept(t)
	macSend(t, mac, loginReady())
	expect(t, ws, TypeConnecting)
	expect(t, ws, TypeConnected)
	expect(t, ws, session.TypeReady)
	expect(t, ws, TypePicture)
	scr.fail(errors.New("the Mac hung up"))
	if v := failure(t, ws); v["code"] != CodeLoginHandover {
		t.Fatalf("got %v", v)
	}
	closed(t, ws)
	select {
	case <-scr.closedC:
	case <-time.After(3 * time.Second):
		t.Fatal("the screen sharing client was not closed")
	}
}

func TestLoginWindowRefusedAccount(t *testing.T) {
	e := newEnv(t, func(c *Config) {
		c.DialScreen = func(net.Conn, string, string) (Screen, error) {
			return nil, errors.New("authentication failed: wrong password")
		}
	})
	first := good()
	first.Account, first.Password = "alice", "wrong"
	ws := e.open(t, first)
	mac, _ := e.mac.accept(t)
	macSend(t, mac, loginReady())
	expect(t, ws, TypeConnecting)
	expect(t, ws, TypeConnected)
	expect(t, ws, session.TypeReady)
	if v := failure(t, ws); v["code"] != CodeLoginFailed {
		t.Fatalf("got %v", v)
	}
}

func TestKeysymTable(t *testing.T) {
	for code, want := range map[uint16]uint32{0: 'a', 36: 0xff0d, 49: ' ', 51: 0xff08, 126: 0xff52, 56: 0xffe1} {
		if got, ok := keysym(code); !ok || got != want {
			t.Fatalf("key %d: %x %v, want %x", code, got, ok, want)
		}
	}
	if _, ok := keysym(200); ok {
		t.Fatal("an unknown key code was mapped")
	}
}

func TestScaleDownKeepsSmallPicturesAndAveragesBigOnes(t *testing.T) {
	small := image.NewRGBA(image.Rect(0, 0, 100, 50))
	if scaleDown(small, 1920) != small {
		t.Fatal("a small picture was copied")
	}
	big := image.NewRGBA(image.Rect(0, 0, 4800, 1896))
	for i := 0; i < len(big.Pix); i += 4 {
		big.Pix[i], big.Pix[i+1], big.Pix[i+2], big.Pix[i+3] = 10, 20, 30, 255
	}
	out := scaleDown(big, 1920)
	if out.Bounds().Dx() != 1600 || out.Bounds().Dy() != 632 {
		t.Fatalf("scaled to %v", out.Bounds())
	}
	if p := out.Pix[:4]; p[0] != 10 || p[1] != 20 || p[2] != 30 {
		t.Fatalf("average changed the colour: %v", p)
	}
}

func TestRelayQueueEvictsDroppableForControlFrames(t *testing.T) {
	q := newRelayQueue(4)
	q.push(session.Frame{Type: session.TypeVideo})
	q.push(session.Frame{Type: session.TypeDisplays})
	q.push(session.Frame{Type: session.TypeCursor})
	q.push(session.Frame{Type: session.TypeStats})

	// Droppable frames are refused when full without touching existing items.
	if ok, _ := q.push(session.Frame{Type: session.TypeCursor}); ok {
		t.Fatal("droppable cursor should be refused when queue is full")
	}

	// Non-droppable control frame evicts queued video/cursor/stats and preserves control FIFO.
	ok, evictedVideo := q.push(session.Frame{Type: session.TypePing})
	if !ok {
		t.Fatal("control frame should succeed after evicting droppable frames")
	}
	if !evictedVideo {
		t.Fatal("expected evictedVideo=true when video was evicted")
	}
	q.close()

	var got []byte
	for {
		f, ok := q.pop()
		if !ok {
			break
		}
		got = append(got, f.Type)
	}
	if len(got) != 2 || got[0] != session.TypeDisplays || got[1] != session.TypePing {
		t.Fatalf("queue order = %v, want [%d %d]", got, session.TypeDisplays, session.TypePing)
	}
}

// slowScreen reports how its pictures arrive and counts the requests for a full one.
type slowScreen struct {
	*fakeScreen
	pmu       sync.Mutex
	p         rfb.Progress
	refreshes int
}

func (s *slowScreen) Progress() rfb.Progress { s.pmu.Lock(); defer s.pmu.Unlock(); return s.p }
func (s *slowScreen) Refresh() error         { s.pmu.Lock(); s.refreshes++; s.pmu.Unlock(); return nil }
func (s *slowScreen) set(p rfb.Progress) int {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	s.p = p
	return s.refreshes
}

// While a picture is arriving no further one is asked for, and the page is told; once nothing is
// arriving the picture is asked for again.
func TestLoginWindowDoesNotAskAgainWhileAPictureArrives(t *testing.T) {
	scr := &slowScreen{fakeScreen: newFakeScreen(800, 600), p: rfb.Progress{Bytes: 54, Updates: 1, Size: 54}}
	e := newEnv(t, func(c *Config) {
		c.DialScreen = func(net.Conn, string, string) (Screen, error) { return scr, nil }
	})
	first := good()
	first.Account, first.Password = "alice", "pw"
	ws := e.open(t, first)
	mac, _ := e.mac.accept(t)
	macSend(t, mac, loginReady())
	expect(t, ws, TypeConnecting)
	expect(t, ws, TypeConnected)
	expect(t, ws, session.TypeReady)
	if f := expect(t, ws, TypeLoginNet); !strings.Contains(string(f.Payload), `"receiving":false`) {
		t.Fatalf("first report %s", f.Payload)
	}
	expect(t, ws, TypePicture)
	scr.set(rfb.Progress{Bytes: 2000, Updates: 1, Receiving: true, Size: 1946, Took: time.Second})
	for i := 0; i < 3; i++ { // about one a second for as long as it arrives
		if f := expect(t, ws, TypeLoginNet); !strings.Contains(string(f.Payload), `"receiving":true`) {
			t.Fatalf("report %s", f.Payload)
		}
	}
	time.Sleep(300 * time.Millisecond)
	if n := scr.set(rfb.Progress{Bytes: 9000, Updates: 2, Size: 8946}); n != 0 {
		t.Fatalf("asked for %d more pictures while one was arriving", n)
	}
	waitFor(t, func() bool { scr.pmu.Lock(); defer scr.pmu.Unlock(); return scr.refreshes > 0 })
}
