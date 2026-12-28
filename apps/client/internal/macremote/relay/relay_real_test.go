package relay

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"github.com/calabinet/calabi/apps/client/internal/macremote/session"
)

// TestRealMac is not a unit test: it runs the relay against a real Mac on the mesh, with the
// test acting as the page.
//
//	CALABI_RELAY_ADDR=100.64.0.38 go test -run RealMac -v ./apps/client/internal/macremote/relay/
//
// It covers the Mac's screen with the overlay and locks it again at the end, as every remote
// control session does. CALABI_RELAY_ACCOUNT and CALABI_RELAY_PW (typed at the person's own
// terminal, never logged) are needed when the Mac sits at its login window; with
// CALABI_RELAY_LOGIN=1 the test then logs in (types the password and presses Return) and waits
// for the desktop session.
func TestRealMac(t *testing.T) {
	addr := os.Getenv("CALABI_RELAY_ADDR")
	if addr == "" {
		t.Skip("CALABI_RELAY_ADDR is not set")
	}
	ip := netip.MustParseAddr(addr)
	svc := New(Config{
		Token:   func(s string) bool { return s == testToken },
		Resolve: func(string) (netip.Addr, error) { return ip, nil },
	})
	srv := httptest.NewServer(svc.Handler())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	account, password := os.Getenv("CALABI_RELAY_ACCOUNT"), os.Getenv("CALABI_RELAY_PW")
	logIn := os.Getenv("CALABI_RELAY_LOGIN") == "1"
	start := time.Now()
	since := func() time.Duration { return time.Since(start).Round(10 * time.Millisecond) }

	// open connects as the page would and returns the first frame that is not a progress notice.
	open := func(first firstMessage) (*websocket.Conn, func(time.Duration) (session.Frame, error), session.Frame) {
		ws, err := websocket.Dial("ws://"+host+"/", "", "http://"+host)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(first)
		if err := websocket.Message.Send(ws, b); err != nil {
			t.Fatal(err)
		}
		read := func(d time.Duration) (session.Frame, error) {
			_ = ws.SetReadDeadline(time.Now().Add(d))
			var msg []byte
			if err := websocket.Message.Receive(ws, &msg); err != nil {
				return session.Frame{}, err
			}
			return session.Frame{Type: msg[0], Payload: msg[5:]}, nil
		}
		for {
			f, err := read(60 * time.Second)
			if err != nil {
				t.Fatalf("no answer: %v", err)
			}
			if f.Type == TypeConnecting || f.Type == TypeConnected {
				continue
			}
			return ws, read, f
		}
	}

	first := firstMessage{Token: testToken, Peer: addr, Name: "relay-real-test", Account: account, Password: password}
	ws, read, f := open(first)
	defer ws.Close()
	if f.Type != session.TypeReady {
		t.Fatalf("%v: turned away: frame %d %s", since(), f.Type, f.Payload)
	}
	var ready struct {
		Mode string `json:"mode"`
	}
	_ = json.Unmarshal(f.Payload, &ready)
	t.Logf("%v: ready %s", since(), f.Payload)

	if ready.Mode == "login" {
		loginWindow(t, ws, read, start, logIn, password)
		if !logIn {
			return
		}
		// The password went in; the page reconnects until the desktop session is up.
		ws.Close()
		first.Account, first.Password = "", ""
		deadline := time.Now().Add(90 * time.Second)
		for time.Now().Before(deadline) {
			ws2, read2, f := open(first)
			if f.Type == session.TypeReady && !strings.Contains(string(f.Payload), `"login"`) {
				t.Logf("%v after the password went in: desktop session ready %s", since(), f.Payload)
				time.Sleep(3 * time.Second)
				ws2.Close()
				return
			}
			_ = read2
			t.Logf("%v: not yet: frame %d %s", since(), f.Type, f.Payload)
			ws2.Close()
			time.Sleep(300 * time.Millisecond)
		}
		t.Fatal("no desktop session after logging in")
	}

	// A normal session: count the video for a while and time ping round trips through the relay.
	_ = websocket.Message.Send(ws, session.Frame{Type: session.TypeKeyframe}.Encode())
	frames, keys, size := 0, 0, 0
	var rtts []time.Duration
	var pingAt time.Time
	nextPing := time.Now().Add(300 * time.Millisecond)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if pingAt.IsZero() && time.Now().After(nextPing) {
			pingAt = time.Now()
			_ = websocket.Message.Send(ws, session.Frame{Type: session.TypePing}.Encode())
		}
		f, err := read(2 * time.Second)
		if err != nil {
			continue
		}
		switch f.Type {
		case session.TypeVideo:
			frames++
			size += len(f.Payload)
			if len(f.Payload) > 16 && f.Payload[16]&1 == 1 {
				keys++
			}
		case session.TypePong:
			if !pingAt.IsZero() {
				rtts = append(rtts, time.Since(pingAt))
				pingAt = time.Time{}
				nextPing = time.Now().Add(100 * time.Millisecond)
			}
		case session.TypeEnd:
			t.Fatalf("the Mac ended the session: %s", f.Payload)
		}
	}
	sort.Slice(rtts, func(i, j int) bool { return rtts[i] < rtts[j] })
	t.Logf("10 s: %d video frames (%d key), %d bytes; %d ping round trips", frames, keys, size, len(rtts))
	if len(rtts) > 0 {
		t.Logf("ping through the relay: min %v median %v max %v", rtts[0], rtts[len(rtts)/2], rtts[len(rtts)-1])
	}
	if frames == 0 || keys == 0 {
		t.Fatal("no picture arrived")
	}
}

// loginWindow collects pictures of the login window for a while; with logIn it then sends the
// password as an unlock frame and waits for the hand-over notice.
func loginWindow(t *testing.T, ws *websocket.Conn, read func(time.Duration) (session.Frame, error), start time.Time, logIn bool, password string) {
	pics, bytes := 0, 0
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		f, err := read(5 * time.Second)
		if err != nil {
			break
		}
		if f.Type != TypePicture {
			continue
		}
		pics++
		bytes += len(f.Payload)
		if path := os.Getenv("CALABI_RELAY_SHOT"); path != "" {
			_ = os.WriteFile(path, f.Payload[4:], 0o600) // the latest picture, as a JPEG
		}
		if pics == 1 {
			t.Logf("first picture after %v: %d bytes, screen %dx%d", time.Since(start).Round(time.Millisecond), len(f.Payload),
				int(f.Payload[0])<<8|int(f.Payload[1]), int(f.Payload[2])<<8|int(f.Payload[3]))
		}
	}
	t.Logf("login window: %d pictures, %d bytes", pics, bytes)
	if pics == 0 {
		t.Fatal("no picture of the login window")
	}
	if !logIn {
		return
	}
	sent := time.Now()
	if err := websocket.Message.Send(ws, session.Frame{Type: session.TypeUnlock, Payload: []byte(password)}.Encode()); err != nil {
		t.Fatal(err)
	}
	t.Logf("password sent as an unlock frame")
	for {
		f, err := read(30 * time.Second)
		if err != nil {
			t.Fatalf("no hand-over notice: %v", err)
		}
		if f.Type == TypeFailed {
			t.Logf("%v after the unlock frame: %s", time.Since(sent).Round(10*time.Millisecond), f.Payload)
			return
		}
		if f.Type == session.TypeUnlockResult {
			t.Fatalf("the unlock was refused: %s", f.Payload)
		}
	}
}

// TestServeForPage serves the built page (the daemon UI's dist folder) and the relay on one local
// origin, so the page can be tried against a real Mac without a daemon that has the relay:
//
//	CALABI_RELAY_ADDR=100.64.0.38 CALABI_RELAY_PAGE_DIR=<built dist> CALABI_RELAY_PORT=17999 \
//	  go test -run ServeForPage -timeout 60m ./apps/client/internal/macremote/relay/
//
// then open http://127.0.0.1:17999/mac-session?peer=100.64.0.38&name=Mac. It runs until the
// timeout (or until the process is stopped).
func TestServeForPage(t *testing.T) {
	addr, dir, port := os.Getenv("CALABI_RELAY_ADDR"), os.Getenv("CALABI_RELAY_PAGE_DIR"), os.Getenv("CALABI_RELAY_PORT")
	if addr == "" || dir == "" || port == "" {
		t.Skip("CALABI_RELAY_ADDR, CALABI_RELAY_PAGE_DIR and CALABI_RELAY_PORT are not all set")
	}
	ip := netip.MustParseAddr(addr)
	const token = "page-test-token"
	svc := New(Config{
		Token:   func(s string) bool { return s == token },
		Resolve: func(string) (netip.Addr, error) { return ip, nil },
	})
	mux := http.NewServeMux()
	mux.Handle("/v1/mac-remote/connect", svc.Handler())
	mux.HandleFunc("/v1/local-token", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"token": token})
	})
	files := http.FileServer(http.Dir(dir))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/assets/") || r.URL.Path == "/index.html" {
			files.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(dir, "index.html"))
	})
	srv := &http.Server{Addr: "127.0.0.1:" + port, Handler: mux}
	t.Logf("serving on http://127.0.0.1:%s/", port)
	if err := srv.ListenAndServe(); err != nil {
		t.Fatal(err)
	}
}
