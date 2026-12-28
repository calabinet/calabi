package relay

import (
	"testing"

	"github.com/calabinet/calabi/apps/client/internal/macremote/session"
	remotevideo "github.com/calabinet/calabi/apps/client/internal/remote/video"
)

func TestRelayV2ForwardsVideoProtocolAndValidatesDirections(t *testing.T) {
	e := newEnv(t, nil)
	first := good()
	first.VideoProtocol = []int{1, 2}
	ws := e.open(t, first)
	expect(t, ws, TypeConnecting)
	mac, hello := e.mac.accept(t)
	expect(t, ws, TypeConnected)

	// Hello forwarded to Mac MUST include video_protocol: [1, 2].
	rawVP, ok := hello["video_protocol"].([]any)
	if !ok || len(rawVP) != 2 || int(rawVP[0].(float64)) != 1 || int(rawVP[1].(float64)) != 2 {
		t.Fatalf("hello video_protocol = %#v, want [1, 2]", hello["video_protocol"])
	}

	// Mac sends Ready with video_protocol: 2.
	macSend(t, mac, session.JSONFrame(session.TypeReady, map[string]any{
		"version":        session.ProtocolVersion,
		"displays":       []any{},
		"video_protocol": 2,
	}))
	expect(t, ws, session.TypeReady)

	// Page sends TypeVideoCapabilities (20) -> forwarded to Mac.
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
	sendFrame(t, ws, session.JSONFrame(session.TypeVideoCapabilities, caps))
	got := macRead(t, mac)
	if got.Type != session.TypeVideoCapabilities {
		t.Fatalf("Mac received frame type %d, want %d", got.Type, session.TypeVideoCapabilities)
	}

	// Mac sends TypeVideoConfig (116) + short invalid V2 (<24 B) + valid TypeVideoV2 (117).
	cfg := remotevideo.Config{
		Generation: 1, Codec: remotevideo.CodecHEVC, CodecID: remotevideo.CodecIDHEVC, Profile: remotevideo.ProfileMain,
		Width: 1920, Height: 1080, FPS: 60, Bitrate: 5_000_000, BitDepth: 8, Chroma: remotevideo.Chroma420, LowLatency: true,
	}
	macSend(t, mac, session.JSONFrame(session.TypeVideoConfig, cfg))
	macSend(t, mac, session.Frame{Type: session.TypeVideoV2, Payload: make([]byte, 23)})
	v2Raw, _ := remotevideo.EncodeV2Frame(remotevideo.V2Header{
		DisplayID: 1, Sequence: 1, PTSUs: 100, Flags: remotevideo.FlagKeyframe, CodecID: remotevideo.CodecIDHEVC, Generation: 1,
	}, []byte{0x00, 0x00, 0x00, 0x01, 0x26})
	macSend(t, mac, session.Frame{Type: session.TypeVideoV2, Payload: v2Raw})

	expect(t, ws, session.TypeVideoConfig)
	gotV2 := expect(t, ws, session.TypeVideoV2)
	if len(gotV2.Payload) != len(v2Raw) {
		t.Fatalf("forwarded V2 payload len = %d, want %d", len(gotV2.Payload), len(v2Raw))
	}

	// Page sends TypeVideoSelect (24) -> MUST be rejected with CodeProtocol.
	sendFrame(t, ws, session.JSONFrame(session.TypeVideoSelect, map[string]any{"codec": "h264"}))
	body := failure(t, ws)
	if body["code"] != CodeProtocol {
		t.Fatalf("TypeVideoSelect from page gave code=%q, want %q", body["code"], CodeProtocol)
	}
}

func TestRelayQueueVideoV2DroppableAndConfigEvictsOldVideo(t *testing.T) {
	q := newRelayQueue(3)
	if ok, ev := q.push(session.Frame{Type: session.TypeVideoV2, Payload: make([]byte, 24)}); !ok || ev {
		t.Fatalf("push V2 #1 failed")
	}
	if ok, ev := q.push(session.Frame{Type: session.TypePong}); !ok || ev {
		t.Fatalf("push pong failed")
	}
	// Pushing TypeVideoConfig proactively evicts queued TypeVideoV2 without returning evictedVideo=true.
	if ok, ev := q.push(session.Frame{Type: session.TypeVideoConfig, Payload: []byte("{}")}); !ok || ev {
		t.Fatalf("push TypeVideoConfig: ok=%v ev=%v, want (true, false)", ok, ev)
	}
	f1, _ := q.pop()
	f2, _ := q.pop()
	if f1.Type != session.TypePong || f2.Type != session.TypeVideoConfig {
		t.Fatalf("unexpected queue order after TypeVideoConfig: [%d, %d]", f1.Type, f2.Type)
	}

	// Fill with TypeVideoV2 -> extra V2 refused; control frame evicts V2 and reports evictedVideo=true.
	for i := 0; i < 3; i++ {
		if ok, _ := q.push(session.Frame{Type: session.TypeVideoV2, Payload: make([]byte, 24)}); !ok {
			t.Fatalf("fill %d failed", i)
		}
	}
	if ok, _ := q.push(session.Frame{Type: session.TypeVideoV2, Payload: make([]byte, 24)}); ok {
		t.Fatalf("extra TypeVideoV2 should be refused when full")
	}
	if ok, ev := q.push(session.Frame{Type: session.TypePong}); !ok || !ev {
		t.Fatalf("control frame on full V2 queue: ok=%v ev=%v, want (true, true)", ok, ev)
	}
}
