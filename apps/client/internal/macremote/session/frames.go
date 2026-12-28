package session

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/calabinet/calabi/apps/client/internal/remote/video"
)

// Frame types. The 1..8 and 101..107 ranges are the capture process protocol
// (tools/mac-remote-agent/Common/Frame.swift); the controller speaks the same framing.
const (
	// controller or daemon to capture
	TypeConfig        byte = 1
	TypeSelectDisplay byte = 2
	TypeKeyframe      byte = 3
	TypeExcludePid    byte = 4
	TypeInput         byte = 5
	TypeUnlock        byte = 6
	TypePing          byte = 7
	TypeBye           byte = 8
	// TypeDisplayMode asks for a display's "looks like" size: {"id":n,"w":n,"h":n}.
	TypeDisplayMode byte = 10
	// TypeVirtualDisplay asks for a made-up display of a size: {"w":n,"h":n,"scale":n} (pixels, percent) or {"off":true}.
	TypeVirtualDisplay byte = 11
	// TypeClipboard is text the controller copied, for the Mac's clipboard: UTF-8, at most
	// ClipboardLimit bytes. A controller sends it only to a Mac whose ready says "clipboard":true.
	TypeClipboard byte = 12
	// TypeAudioOn tells the capture process to send the Mac's sound and silence the Mac meanwhile:
	// {"on":true}. Only the daemon sends it, when the controller's hello asked for sound.
	TypeAudioOn byte = 13
	// Files copied on the controller, pasted on the Mac. Passed on only
	// when the controller's hello allowed files.
	// TypeFileOffer lists them: {"offer":"<id>","files":[{"name":"a.txt","size":12},...]}; no content.
	TypeFileOffer byte = 14
	// TypeFileData answers a TypeFileRead: u32 request number (big endian), u8 status (0 ok,
	// otherwise the read failed), then the bytes.
	TypeFileData byte = 15
	// TypeFileCancel stops receiving that offer: {"offer":"<id>"}.
	TypeFileCancel byte = 16
	// Files copied on the Mac, pasted on the controller, also only when
	// the hello allowed files. TypeMacFileRead asks the capture process for part of a file it
	// offered: {"offer":"<id>","seq":1,"index":0,"offset":0,"count":65536}.
	TypeMacFileRead byte = 17
	// TypeFilesOn tells the capture process that this session copies files: {"on":true}, so files
	// copied on the Mac are offered instead of their names going as text. Only the daemon sends it.
	TypeFilesOn byte = 18

	// Phase 1 unified video codec negotiation frames.
	TypeVideoCapabilities byte = video.TypeVideoCapabilities // 20: controller -> daemon
	TypeVideoReady        byte = video.TypeVideoReady        // 21: controller -> daemon
	TypeVideoFallback     byte = video.TypeVideoFallback     // 22: controller -> daemon
	TypeVideoFeedback     byte = video.TypeVideoFeedback     // 23: controller -> daemon
	TypeVideoSelect       byte = video.TypeVideoSelect       // 24: daemon -> capture ONLY
	TypeVideoConfig       byte = video.TypeVideoConfig       // 116: capture -> daemon -> controller
	TypeVideoV2           byte = video.TypeVideoV2           // 117: capture -> daemon -> controller

	// Bidirectional clipboard image (PNG bytes, up to ClipboardImageLimit).
	TypeClipboardImage        byte = 25  // controller -> daemon -> capture
	TypeCaptureClipboardImage byte = 118 // capture -> daemon -> controller

	// capture to daemon
	TypeCaptureHello byte = 101
	TypeDisplays     byte = 102
	TypeVideo        byte = 103
	TypeUnlockResult byte = 104
	TypeError        byte = 105
	TypeStats        byte = 106
	TypePong         byte = 107
	// TypeCursor is the pointer's shape, sent when it changes; the controller draws the pointer
	// itself (the picture leaves it out): u16 width, u16 height, u16 hot x, u16 hot y (pixels),
	// u16 pixels per point x 100, then width x height RGBA, big endian.
	TypeCursor byte = 108
	// TypeCaptureClipboard is text copied on the Mac, for the controller's clipboard: UTF-8, at
	// most ClipboardLimit bytes (109 is kept for sound).
	TypeCaptureClipboard byte = 110
	// TypeAudio is the Mac's sound: u64 time in microseconds (big endian), then one AAC-LC access
	// unit (48 kHz, stereo, 1024 samples). Dropped first when the controller falls behind.
	TypeAudio byte = 109
	// TypeAudioState says how the sound is going: {"state":"on","config":"1190","local_muted":true,...},
	// {"state":"unsupported"} (the Mac is older than macOS 13) or {"state":"failed","reason":"..."}.
	TypeAudioState byte = 111
	// TypeFileRead asks the controller for part of an offered file:
	// {"offer":"<id>","seq":1,"index":0,"offset":0,"count":65536}.
	TypeFileRead byte = 112
	// TypeFileState says how receiving an offer goes: {"offer":"<id>","state":"receiving"|"done"|
	// "failed"|"cancelled","done":<bytes>,"total":<bytes>,"reason":"..."}.
	TypeFileState byte = 113
	// TypeMacFileOffer lists files copied on the Mac: {"offer":"<id>","files":[{"name","size"}]};
	// {"refused":"folder"|"too_many"|"too_large"|"unreadable"} when they cannot go; {"clear":true}
	// when something else was copied after them.
	TypeMacFileOffer byte = 114
	// TypeMacFileData answers a TypeMacFileRead: u32 request number (big endian), u8 status (0 ok,
	// 1 the file changed or cannot be read, 2 the offer is gone), then the bytes.
	TypeMacFileData byte = 115

	// controller session (daemon <-> controller only)
	TypeHello  byte = 201 // controller to daemon: {"version":1,"name":"..."}
	TypeReady  byte = 202 // daemon to controller: {"displays":[...]}
	TypeBusy   byte = 203
	TypeReject byte = 204 // {"reason":"..."}
	TypeEnd    byte = 205 // {"reason":"..."}, sent right before the daemon closes

	// TypeVerify is sent by a controller right after a hello that says "verify":true:
	// {"account":"...","password":"..."}. The Mac checks the pair against its account directory
	// before anything is covered or captured and refuses with code "login_failed" when it is wrong.
	TypeVerify byte = 9
)

// ProtocolVersion is the controller protocol version this daemon speaks.
const ProtocolVersion = 1

// ClipboardLimit bounds the clipboard text either side may send.
const ClipboardLimit = 1 << 20

// ClipboardImageLimit bounds one PNG screenshot/image synced over clipboard.
const ClipboardImageLimit = 8 << 20

// FileChunk is the most file content one TypeFileData carries.
const FileChunk = 64 << 10

// maxFromCapture bounds what the capture process may send (key frames of a large display).
const maxFromCapture = 16 << 20

// Frame is one protocol frame.
type Frame struct {
	Type    byte
	Payload []byte
}

// Encode returns the wire form: type, 4 byte big endian length, payload.
func (f Frame) Encode() []byte {
	out := make([]byte, 5+len(f.Payload))
	out[0] = f.Type
	binary.BigEndian.PutUint32(out[1:5], uint32(len(f.Payload)))
	copy(out[5:], f.Payload)
	return out
}

// JSONFrame builds a frame with a JSON payload.
func JSONFrame(t byte, v any) Frame {
	b, err := json.Marshal(v)
	if err != nil {
		b = []byte("{}")
	}
	return Frame{Type: t, Payload: b}
}

var errFrameTooLarge = errors.New("frame too large")

// ReadFrame reads one frame; limit(type) is the largest payload accepted for that type, so a
// peer cannot make the daemon allocate more than the type needs.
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

// controllerLimit is what a controller may send, by type; -1 means the type is not allowed.
func controllerLimit(t byte) int {
	switch t {
	case TypeHello:
		return 1024
	case TypeInput:
		return 4096
	case TypeUnlock:
		return 256
	case TypeVerify:
		return 512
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
	case TypeMacFileRead:
		return 512
	case TypeKeyframe, TypePing, TypePong:
		return 0
	}
	if limit, handled := video.ControllerLimit(t); handled {
		return limit
	}
	return -1
}

// ControllerLimit is what a controller may send to a Mac, by type; -1 means the type is not
// allowed. The relay in front of a controller applies the same rule.
func ControllerLimit(t byte) int { return controllerLimit(t) }

// captureLimit is what the capture process may send, by type.
func captureLimit(t byte) int {
	switch t {
	case TypeCaptureHello, TypeDisplays, TypeUnlockResult, TypeError, TypeStats:
		return 64 << 10
	case TypeVideo:
		return maxFromCapture
	case TypeCursor:
		return 10 + 128*128*4
	case TypeCaptureClipboard:
		return ClipboardLimit
	case TypeCaptureClipboardImage:
		return ClipboardImageLimit
	case TypeAudio:
		return 8 << 10
	case TypeAudioState:
		return 4 << 10
	case TypeFileRead:
		return 512
	case TypeFileState:
		return 4 << 10
	case TypeMacFileOffer:
		return 32 << 10
	case TypeMacFileData:
		return 5 + FileChunk
	case TypePong:
		return 0
	}
	if limit, handled := video.CaptureLimit(t); handled {
		return limit
	}
	return -1
}

// Capture settings a controller may ask for; anything outside is clamped, unknown keys dropped.
type captureConfig struct {
	FPS       *int     `json:"fps,omitempty"`
	Bitrate   *int     `json:"bitrate,omitempty"`
	MaxEdge   *int     `json:"max_edge,omitempty"`
	KeyFrames *float64 `json:"keyframe_seconds,omitempty"`
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// sanitizeConfig turns a controller's request into one the capture process will accept.
func sanitizeConfig(raw []byte) ([]byte, error) {
	var in captureConfig
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	if in.FPS != nil {
		v := clamp(*in.FPS, 1, 120)
		in.FPS = &v
	}
	if in.Bitrate != nil {
		v := clamp(*in.Bitrate, 200_000, 50_000_000)
		in.Bitrate = &v
	}
	if in.MaxEdge != nil {
		v := clamp(*in.MaxEdge, 320, 7680)
		in.MaxEdge = &v
	}
	if in.KeyFrames != nil {
		v := *in.KeyFrames
		if v < 0.5 {
			v = 0.5
		}
		if v > 10 {
			v = 10
		}
		in.KeyFrames = &v
	}
	return json.Marshal(in)
}
