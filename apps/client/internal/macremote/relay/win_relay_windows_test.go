//go:build windows

package relay

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"github.com/calabinet/calabi/apps/client/internal/macremote/session"
	remotevideo "github.com/calabinet/calabi/apps/client/internal/remote/video"
	winsession "github.com/calabinet/calabi/apps/client/internal/winremote/session"
)

// TestRealWebSocketToWindowsRustAgentE2E exercises the complete-1 data plane on real hardware:
// WebSocket page -> Go Windows Relay -> TCP 17404 winremote/session.Manager -> Windows Named Pipe ->
// real calabi-win-remote-host.exe encoding real HEVC V2 on GPU -> hot fallback to H.264 V2!
func TestRealWebSocketToWindowsRustAgentE2E(t *testing.T) {
	exe := os.Getenv("CALABI_WIN_REMOTE_E2E_EXE")
	if exe == "" {
		t.Skip("CALABI_WIN_REMOTE_E2E_EXE not set; skipping real WS->Relay->Windows Rust E2E")
	}

	zero := 0
	winMgr := winsession.NewManager(winsession.Deps{
		Port:         &zero,
		IsOwnDevice:  func(netip.Addr) bool { return true },
		OverlayAddr:  func() (netip.Addr, bool) { return netip.MustParseAddr("127.0.0.1"), true },
		StartTimeout: 10 * time.Second,
		Agent: &winsession.NamedPipeAgentStarter{
			ExePath:           exe,
			UseConsoleSession: false,
			ExtraArgs:         []string{"--synthetic", "--width", "1280", "--height", "720"},
		},
	})
	if err := winMgr.Enable(); err != nil {
		t.Fatalf("winMgr.Enable: %v", err)
	}
	t.Cleanup(winMgr.Stop)

	svc := New(Config{
		Token:           func(s string) bool { return s == testToken },
		Resolve:         func(string) (netip.Addr, error) { return loopback, nil },
		Port:            winsession.Port,
		ProtocolVersion: winsession.ProtocolVersion,
		ControllerLimit: winsession.ControllerLimit,
		TargetLabel:     "Windows",
		Dial: func(ctx context.Context, addr string) (net.Conn, error) {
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
		Peer:          "100.64.0.88",
		Name:          "p2-1-e2e",
		Privacy:       &privacyOff,
		VideoProtocol: []int{1, 2},
	})
	if err := websocket.Message.Send(ws, first); err != nil {
		t.Fatal(err)
	}

	expect(t, ws, TypeConnecting)
	expect(t, ws, TypeConnected)
	readyF := expect(t, ws, session.TypeReady)
	t.Logf("WS->Relay->WinHost Ready: %s", string(readyF.Payload))

	mode := remotevideo.Mode{Width: 1920, Height: 1080, FPS: 60}
	caps := remotevideo.Capabilities{
		Version:       remotevideo.ProtocolV2,
		FrameVersions: []int{1, 2},
		Preference:    remotevideo.PrefAuto,
		Decoders: []remotevideo.CodecCapability{
			{
				Codec: remotevideo.CodecHEVC, Profiles: []string{remotevideo.ProfileMain},
				BitDepths: []int{8}, Chroma: []string{remotevideo.Chroma420},
				Acceleration: remotevideo.AccelHardware, LowLatency: true, Modes: []remotevideo.Mode{mode},
			},
			{
				Codec: remotevideo.CodecH264, Profiles: []string{remotevideo.ProfileMain, remotevideo.ProfileHigh},
				BitDepths: []int{8}, Chroma: []string{remotevideo.Chroma420},
				Acceleration: remotevideo.AccelHardware, LowLatency: true, Modes: []remotevideo.Mode{mode},
			},
		},
	}
	sendFrame(t, ws, session.JSONFrame(remotevideo.TypeVideoCapabilities, caps))

	var gen1Cfg remotevideo.Config
	gotKey1 := false
	for !gotKey1 {
		f := next(t, ws)
		switch f.Type {
		case remotevideo.TypeVideoConfig:
			cfg, err := remotevideo.ParseConfig(f.Payload)
			if err != nil {
				t.Fatalf("ParseConfig gen1: %v", err)
			}
			gen1Cfg = cfg
		case remotevideo.TypeVideoV2:
			hdr, data, err := remotevideo.DecodeV2Frame(f.Payload)
			if err != nil {
				t.Fatalf("DecodeV2Frame gen1: %v", err)
			}
			if hdr.Generation == 1 && hdr.Keyframe() && len(data) > 500 {
				gotKey1 = true
				t.Logf("WS->Relay->WinHost Gen1 Keyframe OK: codec=%s %dx%d seq=%d bytes=%d",
					gen1Cfg.Codec, gen1Cfg.Width, gen1Cfg.Height, hdr.Sequence, len(data))
			}
		case session.TypeError, session.TypeEnd, TypeFailed:
			t.Fatalf("unexpected error/end: type=%d payload=%s", f.Type, string(f.Payload))
		}
	}

	// Trigger hot fallback HEVC -> H.264 right across the WebSocket relay!
	if gen1Cfg.Codec == remotevideo.CodecHEVC {
		sendFrame(t, ws, session.JSONFrame(remotevideo.TypeVideoFallback, remotevideo.Fallback{
			Generation:  1,
			FailedCodec: remotevideo.CodecHEVC,
			Reason:      remotevideo.ReasonFirstFrameTimeout,
			Retryable:   true,
		}))
		gotKey2 := false
		for !gotKey2 {
			f := next(t, ws)
			if f.Type == remotevideo.TypeVideoV2 {
				hdr, data, err := remotevideo.DecodeV2Frame(f.Payload)
				if err == nil && hdr.Generation == 2 && hdr.CodecID == remotevideo.CodecIDH264 && hdr.Keyframe() && len(data) > 500 {
					gotKey2 = true
					t.Logf("WS->Relay->WinHost Gen2 H.264 Fallback Keyframe OK: seq=%d bytes=%d", hdr.Sequence, len(data))
				}
			}
		}
	}

	sendFrame(t, ws, session.Frame{Type: session.TypeBye})
}
