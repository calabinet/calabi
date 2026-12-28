package session

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/calabinet/calabi/apps/client/internal/remote/video"
)

// Wire frame types aligned with apps/client/internal/macremote/session/frames.go and
// apps/client/internal/remote/video/protocol.go.
const (
	// Controller or daemon -> host agent
	TypeConfig         byte = 1
	TypeSelectDisplay  byte = 2
	TypeKeyframe       byte = 3
	TypeInput          byte = 5
	TypeUnlock         byte = 6
	TypePing           byte = 7
	TypeBye            byte = 8
	TypeVerify         byte = 9
	TypeDisplayMode    byte = 10
	TypeVirtualDisplay byte = 11
	TypeClipboard      byte = 12
	TypeAudioOn        byte = 13
	TypeFileOffer      byte = 14
	TypeFileData       byte = 15
	TypeFileCancel     byte = 16
	TypeHostFileRead   byte = 17
	TypeFilesOn        byte = 18

	// Windows v2 system security action: {"action":"sas"|"lock"|"win_key"|"task_manager"}.
	TypeSystemAction byte = 19

	// Frozen Phase 1 unified video negotiation frames.
	TypeVideoCapabilities byte = video.TypeVideoCapabilities // 20: controller -> daemon
	TypeVideoReady        byte = video.TypeVideoReady        // 21: controller -> daemon
	TypeVideoFallback     byte = video.TypeVideoFallback     // 22: controller -> daemon
	TypeVideoFeedback     byte = video.TypeVideoFeedback     // 23: controller -> daemon
	TypeVideoSelect       byte = video.TypeVideoSelect       // 24: daemon -> agent ONLY
	TypeVideoConfig       byte = video.TypeVideoConfig       // 116: agent -> daemon -> controller
	TypeVideoV2           byte = video.TypeVideoV2           // 117: agent -> daemon -> controller

	// Bidirectional clipboard PNG image.
	TypeClipboardImage     byte = 25  // controller -> daemon -> agent
	TypeHostClipboardImage byte = 118 // agent -> daemon -> controller

	// Internal daemon -> agent only (rejected from controller): privacy shield & lock control.
	TypePrivacyControl byte = 26 // {"on":true|false,"lock_now":bool}

	// Host agent -> daemon (-> controller)
	TypeCaptureHello  byte = 101
	TypeDisplays      byte = 102
	TypeVideo         byte = 103 // legacy V1 H.264 (kept for V1 fallback if allowed by policy)
	TypeUnlockResult  byte = 104
	TypeError         byte = 105
	TypeStats         byte = 106
	TypeUserState     byte = 119 // desktop changes from capture, readiness from user helper
	TypeFocus         byte = 120 // daemon <-> focus helper, daemon -> controller: did a tap hit a text field
	TypePong          byte = 107
	TypeCursor        byte = 108
	TypeAudio         byte = 109
	TypeHostClipboard byte = 110
	TypeAudioState    byte = 111
	TypeFileRead      byte = 112
	TypeFileState     byte = 113
	TypeHostFileOffer byte = 114
	TypeHostFileData  byte = 115

	// Session handshake (daemon <-> controller only)
	TypeHello  byte = 201
	TypeReady  byte = 202
	TypeBusy   byte = 203
	TypeReject byte = 204
	TypeEnd    byte = 205
)

// ProtocolVersion is the calabi-remote v2 outer session version for Windows hosts.
const ProtocolVersion = 2

// Input subtypes inside TypeInput (5) payloads.
const (
	InputMove   byte = 1 // [1][display u32 BE][x u16 BE][y u16 BE] (9 bytes)
	InputButton byte = 2 // [2][display u32 BE][x u16 BE][y u16 BE][btn u8][down u8][clicks u8] (12 bytes)
	InputScroll byte = 3 // [3][dx i32 BE][dy i32 BE][pixels u8] (10 bytes)
	InputText   byte = 5 // [5][utf-8 bytes...] (<= 4096 bytes)
	InputKeyHID byte = 6 // [6][hid_usage u16 BE][down u8][modifiers u32 BE] (8 bytes)
)

const (
	ClipboardLimit      = 1 << 20
	ClipboardImageLimit = 8 << 20
	FileChunk           = 64 << 10
	maxFromAgent        = 16 << 20
)

// Frame is one wire protocol frame.
type Frame struct {
	Type    byte
	Payload []byte
}

// Encode serializes Frame to [type u8][len u32 BE][payload].
func (f Frame) Encode() []byte {
	out := make([]byte, 5+len(f.Payload))
	out[0] = f.Type
	binary.BigEndian.PutUint32(out[1:5], uint32(len(f.Payload)))
	copy(out[5:], f.Payload)
	return out
}

// JSONFrame marshals v into a Frame.
func JSONFrame(t byte, v any) Frame {
	b, err := json.Marshal(v)
	if err != nil {
		b = []byte("{}")
	}
	return Frame{Type: t, Payload: b}
}

var errFrameTooLarge = errors.New("frame too large or disallowed")

// ReadFrame reads a single frame enforcing per-type maximum payload limits.
func ReadFrame(r io.Reader, limit func(byte) int) (Frame, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	n := int(binary.BigEndian.Uint32(hdr[1:5]))
	if max := limit(hdr[0]); max < 0 || n > max {
		return Frame{}, fmt.Errorf("%w: type %d, %d bytes", errFrameTooLarge, hdr[0], n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return Frame{}, err
	}
	return Frame{Type: hdr[0], Payload: payload}, nil
}

// ControllerLimit returns the maximum payload size accepted from a controller, or -1 if disallowed.
func ControllerLimit(t byte) int {
	switch t {
	case TypeHello:
		return 1024
	case TypeInput:
		return 4096
	case TypeUnlock:
		return 256
	case TypeVerify:
		return 512
	case TypeSystemAction:
		return 256
	case TypeSelectDisplay, TypeConfig, TypeDisplayMode, TypeVirtualDisplay:
		return 1024
	case TypeClipboard:
		return ClipboardLimit
	case TypeClipboardImage:
		return ClipboardImageLimit
	case TypeFileOffer:
		return 32 << 10
	case TypeFileData:
		return 5 + FileChunk
	case TypeFileCancel:
		return 256
	case TypeHostFileRead:
		return 512
	case TypeKeyframe, TypePing, TypePong, TypeBye:
		return 0
	case TypePrivacyControl:
		return -1
	}
	if limit, handled := video.ControllerLimit(t); handled {
		return limit
	}
	return -1
}

// AgentLimit returns the maximum payload size accepted from the Windows host agent, or -1 if disallowed.
func AgentLimit(t byte) int {
	switch t {
	case TypeCaptureHello, TypeDisplays, TypeUnlockResult, TypeError, TypeStats, TypeUserState:
		return 64 << 10
	case TypeVideo:
		return maxFromAgent
	case TypeCursor:
		return 10 + 128*128*4
	case TypeHostClipboard:
		return ClipboardLimit
	case TypeHostClipboardImage:
		return ClipboardImageLimit
	case TypeAudio:
		return 8 << 10
	case TypeAudioState:
		return 4 << 10
	case TypeFocus:
		return 256
	case TypeFileRead:
		return 512
	case TypeFileState:
		return 4 << 10
	case TypeHostFileOffer:
		return 32 << 10
	case TypeHostFileData:
		return 5 + FileChunk
	case TypePong:
		return 0
	}
	if limit, handled := video.CaptureLimit(t); handled {
		return limit
	}
	return -1
}

type captureConfig struct {
	FPS       *int     `json:"fps,omitempty"`
	Bitrate   *int     `json:"bitrate,omitempty"`
	MaxEdge   *int     `json:"max_edge,omitempty"`
	KeyFrames *float64 `json:"keyframe_seconds,omitempty"`
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func sanitizeConfig(raw []byte) ([]byte, error) {
	var in captureConfig
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	if in.FPS != nil {
		v := clampInt(*in.FPS, 1, maxStreamFPS)
		in.FPS = &v
	}
	if in.Bitrate != nil {
		v := clampInt(*in.Bitrate, video.MinBitrate, video.MaxBitrate)
		in.Bitrate = &v
	}
	if in.MaxEdge != nil {
		v := clampInt(*in.MaxEdge, video.MinMaxEdge, video.MaxMaxEdge)
		in.MaxEdge = &v
	}
	if in.KeyFrames != nil {
		v := *in.KeyFrames
		if v < video.MinKeyframeSeconds {
			v = video.MinKeyframeSeconds
		}
		if v > 30 {
			v = 30
		}
		in.KeyFrames = &v
	}
	return json.Marshal(in)
}

// ValidateInputPayload performs lightweight structural validation on TypeInput frames before forwarding.
func ValidateInputPayload(p []byte) bool {
	if len(p) == 0 {
		return false
	}
	switch p[0] {
	case InputMove:
		return len(p) == 9
	case InputButton:
		return len(p) == 12 && p[9] <= 4 && p[10] <= 1
	case InputScroll:
		return len(p) == 10
	case InputText:
		return len(p) > 1 && len(p) <= 4096
	case InputKeyHID:
		return len(p) == 8 && p[3] <= 1
	default:
		return false
	}
}

// SystemActionPayload is the JSON body of TypeSystemAction (19).
type SystemActionPayload struct {
	Action string `json:"action"`
}

// ValidSystemAction checks the frozen Windows v2 system action enum.
func ValidSystemAction(action string) bool {
	switch action {
	case "sas", "lock", "win_key", "task_manager":
		return true
	default:
		return false
	}
}
