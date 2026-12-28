package relay

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"log/slog"
	"net"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"github.com/calabinet/calabi/apps/client/internal/macremote/session"
	remotevideo "github.com/calabinet/calabi/apps/client/internal/remote/video"
	winsession "github.com/calabinet/calabi/apps/client/internal/winremote/session"
)

type relayFakeWinAgent struct {
	in     chan winsession.Frame
	out    chan winsession.Frame
	closed atomic.Bool
	once   sync.Once
}

func newRelayFakeWinAgent() *relayFakeWinAgent {
	return &relayFakeWinAgent{
		in:  make(chan winsession.Frame, 32),
		out: make(chan winsession.Frame, 32),
	}
}

func (a *relayFakeWinAgent) Frames() <-chan winsession.Frame { return a.in }
func (a *relayFakeWinAgent) Send(f winsession.Frame) error {
	if a.closed.Load() {
		return net.ErrClosed
	}
	a.out <- f
	return nil
}
func (a *relayFakeWinAgent) Close() error {
	a.once.Do(func() {
		a.closed.Store(true)
		close(a.in)
	})
	return nil
}

type relayFakeWinStarter struct {
	onStart func(context.Context, winsession.AgentStartOptions) (winsession.AgentLink, error)
}

func (s *relayFakeWinStarter) Start(ctx context.Context, opts winsession.AgentStartOptions) (winsession.AgentLink, error) {
	return s.onStart(ctx, opts)
}

func TestWindowsRelayForwardsV2VideoSystemActionAndRejectsInternalFrames(t *testing.T) {
	agent := newRelayFakeWinAgent()
	var sasCalls atomic.Int32
	zero := 0
	winMgr := winsession.NewManager(winsession.Deps{
		Port:        &zero,
		IsOwnDevice: func(netip.Addr) bool { return true },
		OverlayAddr: func() (netip.Addr, bool) { return netip.MustParseAddr("127.0.0.1"), true },
		SendSAS: func() error {
			sasCalls.Add(1)
			return nil
		},
		Agent: &relayFakeWinStarter{
			onStart: func(ctx context.Context, opts winsession.AgentStartOptions) (winsession.AgentLink, error) {
				if opts.Privacy {
					t.Errorf("expected privacy=false forwarded through relay")
				}
				mode := remotevideo.Mode{Width: 1920, Height: 1080, FPS: 60}
				agent.in <- winsession.JSONFrame(winsession.TypeCaptureHello, map[string]any{
					"privacy":        "none",
					"video_protocol": []int{1, 2},
					"video_encoders": []remotevideo.CodecCapability{{
						Codec: remotevideo.CodecHEVC, Profiles: []string{remotevideo.ProfileMain},
						BitDepths: []int{8}, Chroma: []string{remotevideo.Chroma420},
						Acceleration: remotevideo.AccelHardware, LowLatency: true,
						Modes: []remotevideo.Mode{mode},
					}},
				})
				agent.in <- winsession.JSONFrame(winsession.TypeDisplays, map[string]any{
					"displays": []map[string]any{{"id": 1, "w": 1920, "h": 1080, "scale": 1.0, "main": true}},
					"virtual":  false,
				})
				return agent, nil
			},
		},
	})
	if err := winMgr.Enable(); err != nil {
		t.Fatalf("winMgr.Enable: %v", err)
	}
	t.Cleanup(winMgr.Stop)

	var dialedAddr string
	svc := New(Config{
		Token:           func(s string) bool { return s == testToken },
		Resolve:         func(string) (netip.Addr, error) { return loopback, nil },
		Port:            winsession.Port,
		ProtocolVersion: winsession.ProtocolVersion,
		ControllerLimit: winsession.ControllerLimit,
		TargetLabel:     "Windows",
		Dial: func(ctx context.Context, addr string) (net.Conn, error) {
			dialedAddr = addr
			return net.Dial("tcp", winMgr.ListenAddr())
		},
		Logger: slog.Default(),
	})
	srv := httptest.NewServer(svc.Handler())
	t.Cleanup(srv.Close)

	host := strings.TrimPrefix(srv.URL, "http://")
	ws, err := websocket.Dial("ws://"+host+"/", "", "http://"+host)
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	t.Cleanup(func() { ws.Close() })

	privacyOff := false
	first, _ := json.Marshal(firstMessage{
		Token:         testToken,
		Peer:          "100.64.0.77",
		Name:          "win-relay-test",
		Privacy:       &privacyOff,
		VideoProtocol: []int{1, 2},
	})
	if err := websocket.Message.Send(ws, first); err != nil {
		t.Fatal(err)
	}

	expect(t, ws, TypeConnecting)
	expect(t, ws, TypeConnected)
	if dialedAddr != "127.0.0.1:17404" {
		t.Fatalf("relay dialed %q, want 127.0.0.1:17404", dialedAddr)
	}
	readyF := expect(t, ws, session.TypeReady)
	var ready map[string]any
	if err := json.Unmarshal(readyF.Payload, &ready); err != nil {
		t.Fatal(err)
	}
	if ready["os"] != "windows" || ready["protocol_version"] != float64(2) || ready["video_protocol"] != float64(2) {
		t.Fatalf("unexpected Windows Ready through relay: %v", ready)
	}

	// Send TypeVideoCapabilities(20) through WS -> Relay -> winremote Manager -> agent receives TypeVideoSelect(24).
	caps := remotevideo.Capabilities{
		Version:       remotevideo.ProtocolV2,
		FrameVersions: []int{1, 2},
		Preference:    remotevideo.PrefAuto,
		Decoders: []remotevideo.CodecCapability{{
			Codec: remotevideo.CodecHEVC, Profiles: []string{remotevideo.ProfileMain},
			BitDepths: []int{8}, Chroma: []string{remotevideo.Chroma420},
			Acceleration: remotevideo.AccelHardware, LowLatency: true,
			Modes: []remotevideo.Mode{{Width: 1920, Height: 1080, FPS: 60}},
		}},
	}
	sendFrame(t, ws, session.JSONFrame(remotevideo.TypeVideoCapabilities, caps))

	gotSelect := false
	deadline := time.After(2 * time.Second)
	for !gotSelect {
		select {
		case f := <-agent.out:
			if f.Type == winsession.TypeVideoSelect {
				gotSelect = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for TypeVideoSelect through Windows relay")
		}
	}

	// Forward TypeVideoConfig + TypeVideoV2 keyframe back to WebSocket page.
	agent.in <- winsession.JSONFrame(winsession.TypeVideoConfig, remotevideo.Config{
		Generation: 1, Codec: remotevideo.CodecHEVC, CodecID: remotevideo.CodecIDHEVC,
		Profile: remotevideo.ProfileMain, Width: 1920, Height: 1080, FPS: 60,
		Bitrate: 6_000_000, BitDepth: 8, Chroma: remotevideo.Chroma420, LowLatency: true,
	})
	v2Key, _ := remotevideo.EncodeV2Frame(remotevideo.V2Header{
		DisplayID: 1, Sequence: 1, PTSUs: 1000, Flags: remotevideo.FlagKeyframe,
		CodecID: remotevideo.CodecIDHEVC, Generation: 1,
	}, []byte{0, 0, 0, 1, 0x40, 0x01})
	agent.in <- winsession.Frame{Type: winsession.TypeVideoV2, Payload: v2Key}

	for {
		f := next(t, ws)
		if f.Type == session.TypePing {
			continue
		}
		if f.Type != remotevideo.TypeVideoConfig {
			t.Fatalf("expected TypeVideoConfig, got %d", f.Type)
		}
		break
	}
	for {
		f := next(t, ws)
		if f.Type == session.TypePing {
			continue
		}
		if f.Type != remotevideo.TypeVideoV2 {
			t.Fatalf("expected TypeVideoV2, got %d", f.Type)
		}
		break
	}

	// Send key_hid (subtype 6) and TypeSystemAction(19) ("sas") through Windows relay.
	keyHID := make([]byte, 8)
	keyHID[0] = winsession.InputKeyHID
	binary.BigEndian.PutUint16(keyHID[1:3], 0x04)
	keyHID[3] = 1
	sendFrame(t, ws, session.Frame{Type: session.TypeInput, Payload: keyHID})
	sendFrame(t, ws, session.JSONFrame(winsession.TypeSystemAction, winsession.SystemActionPayload{Action: "sas"}))

	gotInput := false
	deadline = time.After(2 * time.Second)
	for !gotInput {
		select {
		case f := <-agent.out:
			if f.Type == winsession.TypeInput && len(f.Payload) == 8 && f.Payload[0] == winsession.InputKeyHID {
				gotInput = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for key_hid input via Windows relay")
		}
	}
	for i := 0; i < 30 && sasCalls.Load() == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if sasCalls.Load() != 1 {
		t.Fatalf("expected SendSAS called once via TypeSystemAction(19), got %d", sasCalls.Load())
	}

	// Disallowed internal frame TypePrivacyControl(26) from page MUST be rejected with CodeProtocol!
	sendFrame(t, ws, session.JSONFrame(winsession.TypePrivacyControl, map[string]any{"on": false}))
	if v := failure(t, ws); v["code"] != CodeProtocol {
		t.Fatalf("expected CodeProtocol for disallowed TypePrivacyControl from page, got %v", v)
	}
}
