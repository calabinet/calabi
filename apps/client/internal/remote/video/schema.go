package video

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Frozen Phase 1 array and numeric bounds.
const (
	MaxDecoders      = 8
	MaxEncoders      = 8
	MaxProfiles      = 8
	MaxBitDepths     = 4
	MaxChromaEntries = 4
	MaxModes         = 16
	MaxFrameVersions = 4

	MinWidthHeight = 64
	MaxWidthHeight = 16384
	MinFPS         = 1
	MaxFPS         = 240

	MinBitrate         = 200_000
	MaxBitrate         = 50_000_000
	MinMaxEdge         = 320
	MaxMaxEdge         = 7680
	MinKeyframeSeconds = 0.5
	MaxKeyframeSeconds = 300.0
	MaxFirstFrameMs    = 600_000
	MaxFeedbackIntMs   = 60_000
)

var (
	ErrPayloadTooLarge = errors.New("video control payload exceeds limit")
	ErrInvalidSchema   = errors.New("invalid video control schema")
)

// Mode represents a sustainable (width, height, fps) combination.
// A 4K@30 mode and a 1080p@60 mode MUST NOT be combined into 4K@60.
type Mode struct {
	Width  int `json:"width"`
	Height int `json:"height"`
	FPS    int `json:"fps"`
}

func (m Mode) Validate() error {
	if m.Width < MinWidthHeight || m.Width > MaxWidthHeight {
		return fmt.Errorf("%w: mode width %d out of [%d, %d]", ErrInvalidSchema, m.Width, MinWidthHeight, MaxWidthHeight)
	}
	if m.Height < MinWidthHeight || m.Height > MaxWidthHeight {
		return fmt.Errorf("%w: mode height %d out of [%d, %d]", ErrInvalidSchema, m.Height, MinWidthHeight, MaxWidthHeight)
	}
	if m.FPS < MinFPS || m.FPS > MaxFPS {
		return fmt.Errorf("%w: mode fps %d out of [%d, %d]", ErrInvalidSchema, m.FPS, MinFPS, MaxFPS)
	}
	return nil
}

// CodecCapability describes either a decoder (TypeVideoCapabilities.decoders) or
// an encoder (CaptureHello.video_encoders) using identical flat snake_case fields.
type CodecCapability struct {
	Codec        string   `json:"codec"`
	Profiles     []string `json:"profiles"`
	BitDepths    []int    `json:"bit_depths"`
	Chroma       []string `json:"chroma"`
	Acceleration string   `json:"acceleration"`
	LowLatency   bool     `json:"low_latency"`
	Modes        []Mode   `json:"modes"`
}

func (c CodecCapability) Validate() error {
	if !IsKnownCodec(c.Codec) {
		return fmt.Errorf("%w: unknown codec %q", ErrInvalidSchema, c.Codec)
	}
	if len(c.Profiles) == 0 || len(c.Profiles) > MaxProfiles {
		return fmt.Errorf("%w: profiles count %d out of [1, %d]", ErrInvalidSchema, len(c.Profiles), MaxProfiles)
	}
	for _, p := range c.Profiles {
		if !ValidProfile(c.Codec, p) {
			return fmt.Errorf("%w: invalid profile %q for codec %q", ErrInvalidSchema, p, c.Codec)
		}
	}
	if len(c.BitDepths) == 0 || len(c.BitDepths) > MaxBitDepths {
		return fmt.Errorf("%w: bit_depths count %d out of [1, %d]", ErrInvalidSchema, len(c.BitDepths), MaxBitDepths)
	}
	for _, bd := range c.BitDepths {
		if bd != 8 && bd != 10 && bd != 12 {
			return fmt.Errorf("%w: invalid bit_depth %d", ErrInvalidSchema, bd)
		}
	}
	if len(c.Chroma) == 0 || len(c.Chroma) > MaxChromaEntries {
		return fmt.Errorf("%w: chroma count %d out of [1, %d]", ErrInvalidSchema, len(c.Chroma), MaxChromaEntries)
	}
	for _, ch := range c.Chroma {
		if !ValidChroma(ch) {
			return fmt.Errorf("%w: invalid chroma %q", ErrInvalidSchema, ch)
		}
	}
	if !ValidAcceleration(c.Acceleration) {
		return fmt.Errorf("%w: invalid acceleration %q", ErrInvalidSchema, c.Acceleration)
	}
	if len(c.Modes) == 0 || len(c.Modes) > MaxModes {
		return fmt.Errorf("%w: modes count %d out of [1, %d]", ErrInvalidSchema, len(c.Modes), MaxModes)
	}
	for _, m := range c.Modes {
		if err := m.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// Capabilities is the payload of TypeVideoCapabilities (20), controller -> daemon.
type Capabilities struct {
	Version       int               `json:"version"`
	FrameVersions []int             `json:"frame_versions"`
	Preference    string            `json:"preference"`
	Decoders      []CodecCapability `json:"decoders"`
}

func (c Capabilities) Validate() error {
	if c.Version != ProtocolV2 {
		return fmt.Errorf("%w: capabilities version %d != %d", ErrInvalidSchema, c.Version, ProtocolV2)
	}
	if len(c.FrameVersions) == 0 || len(c.FrameVersions) > MaxFrameVersions {
		return fmt.Errorf("%w: frame_versions count %d out of [1, %d]", ErrInvalidSchema, len(c.FrameVersions), MaxFrameVersions)
	}
	hasV2 := false
	for _, fv := range c.FrameVersions {
		if fv != ProtocolV1 && fv != ProtocolV2 {
			return fmt.Errorf("%w: unsupported frame_version %d", ErrInvalidSchema, fv)
		}
		if fv == ProtocolV2 {
			hasV2 = true
		}
	}
	if !hasV2 {
		return fmt.Errorf("%w: frame_versions must include 2", ErrInvalidSchema)
	}
	if !ValidPreference(c.Preference) {
		return fmt.Errorf("%w: invalid preference %q", ErrInvalidSchema, c.Preference)
	}
	if len(c.Decoders) > MaxDecoders {
		return fmt.Errorf("%w: decoders count %d exceeds %d", ErrInvalidSchema, len(c.Decoders), MaxDecoders)
	}
	for _, d := range c.Decoders {
		if err := d.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// Select is the payload of TypeVideoSelect (24), daemon -> capture ONLY.
type Select struct {
	Codec           string  `json:"codec"`
	Profile         string  `json:"profile"`
	MinGeneration   uint32  `json:"min_generation"`
	FPS             int     `json:"fps"`
	Bitrate         int     `json:"bitrate"`
	MaxEdge         int     `json:"max_edge"`
	KeyframeSeconds float64 `json:"keyframe_seconds"`
	LowLatency      bool    `json:"low_latency"`
}

func (s Select) Validate() error {
	if !IsKnownCodec(s.Codec) {
		return fmt.Errorf("%w: unknown codec %q", ErrInvalidSchema, s.Codec)
	}
	if !ValidProfile(s.Codec, s.Profile) {
		return fmt.Errorf("%w: invalid profile %q for codec %q", ErrInvalidSchema, s.Profile, s.Codec)
	}
	if s.MinGeneration == 0 {
		return fmt.Errorf("%w: min_generation must be >= 1", ErrInvalidSchema)
	}
	if s.FPS < MinFPS || s.FPS > MaxFPS {
		return fmt.Errorf("%w: fps %d out of [%d, %d]", ErrInvalidSchema, s.FPS, MinFPS, MaxFPS)
	}
	if s.Bitrate < MinBitrate || s.Bitrate > MaxBitrate {
		return fmt.Errorf("%w: bitrate %d out of [%d, %d]", ErrInvalidSchema, s.Bitrate, MinBitrate, MaxBitrate)
	}
	if s.MaxEdge != 0 && (s.MaxEdge < MinMaxEdge || s.MaxEdge > MaxMaxEdge) {
		return fmt.Errorf("%w: max_edge %d out of [%d, %d]", ErrInvalidSchema, s.MaxEdge, MinMaxEdge, MaxMaxEdge)
	}
	if s.KeyframeSeconds < MinKeyframeSeconds || s.KeyframeSeconds > MaxKeyframeSeconds {
		return fmt.Errorf("%w: keyframe_seconds %v out of [%v, %v]", ErrInvalidSchema, s.KeyframeSeconds, MinKeyframeSeconds, MaxKeyframeSeconds)
	}
	return nil
}

// Config is the payload of TypeVideoConfig (116), capture -> daemon -> controller.
type Config struct {
	Generation uint32 `json:"generation"`
	Codec      string `json:"codec"`
	CodecID    uint8  `json:"codec_id"`
	Profile    string `json:"profile"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	FPS        int    `json:"fps"`
	Bitrate    int    `json:"bitrate"`
	BitDepth   int    `json:"bit_depth"`
	Chroma     string `json:"chroma"`
	LowLatency bool   `json:"low_latency"`
}

func (c Config) Validate() error {
	if c.Generation == 0 {
		return fmt.Errorf("%w: generation must be >= 1", ErrInvalidSchema)
	}
	if !IsKnownCodec(c.Codec) {
		return fmt.Errorf("%w: unknown codec %q", ErrInvalidSchema, c.Codec)
	}
	if c.CodecID != CodecID(c.Codec) {
		return fmt.Errorf("%w: codec_id %d does not match codec %q", ErrInvalidSchema, c.CodecID, c.Codec)
	}
	if !ValidProfile(c.Codec, c.Profile) {
		return fmt.Errorf("%w: invalid profile %q for codec %q", ErrInvalidSchema, c.Profile, c.Codec)
	}
	if c.Width < MinWidthHeight || c.Width > MaxWidthHeight {
		return fmt.Errorf("%w: width %d out of [%d, %d]", ErrInvalidSchema, c.Width, MinWidthHeight, MaxWidthHeight)
	}
	if c.Height < MinWidthHeight || c.Height > MaxWidthHeight {
		return fmt.Errorf("%w: height %d out of [%d, %d]", ErrInvalidSchema, c.Height, MinWidthHeight, MaxWidthHeight)
	}
	if c.FPS < MinFPS || c.FPS > MaxFPS {
		return fmt.Errorf("%w: fps %d out of [%d, %d]", ErrInvalidSchema, c.FPS, MinFPS, MaxFPS)
	}
	if c.Bitrate < MinBitrate || c.Bitrate > MaxBitrate {
		return fmt.Errorf("%w: bitrate %d out of [%d, %d]", ErrInvalidSchema, c.Bitrate, MinBitrate, MaxBitrate)
	}
	if c.BitDepth != 8 && c.BitDepth != 10 && c.BitDepth != 12 {
		return fmt.Errorf("%w: invalid bit_depth %d", ErrInvalidSchema, c.BitDepth)
	}
	if !ValidChroma(c.Chroma) {
		return fmt.Errorf("%w: invalid chroma %q", ErrInvalidSchema, c.Chroma)
	}
	return nil
}

// Ready is the payload of TypeVideoReady (21), controller -> daemon.
type Ready struct {
	Generation   uint32 `json:"generation"`
	Codec        string `json:"codec"`
	Acceleration string `json:"acceleration"`
	FirstFrameMs int    `json:"first_frame_ms"`
}

func (r Ready) Validate() error {
	if r.Generation == 0 {
		return fmt.Errorf("%w: generation must be >= 1", ErrInvalidSchema)
	}
	if !IsKnownCodec(r.Codec) {
		return fmt.Errorf("%w: unknown codec %q", ErrInvalidSchema, r.Codec)
	}
	if !ValidAcceleration(r.Acceleration) {
		return fmt.Errorf("%w: invalid acceleration %q", ErrInvalidSchema, r.Acceleration)
	}
	if r.FirstFrameMs < 0 || r.FirstFrameMs > MaxFirstFrameMs {
		return fmt.Errorf("%w: first_frame_ms %d out of [0, %d]", ErrInvalidSchema, r.FirstFrameMs, MaxFirstFrameMs)
	}
	return nil
}

// Fallback is the payload of TypeVideoFallback (22), controller -> daemon.
type Fallback struct {
	Generation  uint32 `json:"generation"`
	FailedCodec string `json:"failed_codec"`
	Reason      string `json:"reason"`
	Retryable   bool   `json:"retryable"`
}

func (f Fallback) Validate() error {
	if f.Generation == 0 {
		return fmt.Errorf("%w: generation must be >= 1", ErrInvalidSchema)
	}
	if !IsKnownCodec(f.FailedCodec) {
		return fmt.Errorf("%w: unknown failed_codec %q", ErrInvalidSchema, f.FailedCodec)
	}
	if !ValidFallbackReason(f.Reason) {
		return fmt.Errorf("%w: invalid fallback reason %q", ErrInvalidSchema, f.Reason)
	}
	return nil
}

// Feedback is the payload of TypeVideoFeedback (23), controller -> daemon.
// In Phase 1 it is used for logging and diagnostics only (not automatic codec switching).
type Feedback struct {
	Generation     uint32 `json:"generation"`
	IntervalMs     int    `json:"interval_ms"`
	ReceivedFrames int    `json:"received_frames"`
	DecodedFrames  int    `json:"decoded_frames"`
	RenderedFrames int    `json:"rendered_frames"`
	DecodeP95Us    int    `json:"decode_p95_us"`
	QueueDepth     int    `json:"queue_depth"`
	DroppedFrames  int    `json:"dropped_frames"`
}

func (f Feedback) Validate() error {
	if f.Generation == 0 {
		return fmt.Errorf("%w: generation must be >= 1", ErrInvalidSchema)
	}
	if f.IntervalMs < 1 || f.IntervalMs > MaxFeedbackIntMs {
		return fmt.Errorf("%w: interval_ms %d out of [1, %d]", ErrInvalidSchema, f.IntervalMs, MaxFeedbackIntMs)
	}
	if f.ReceivedFrames < 0 || f.DecodedFrames < 0 || f.RenderedFrames < 0 ||
		f.DecodeP95Us < 0 || f.QueueDepth < 0 || f.DroppedFrames < 0 {
		return fmt.Errorf("%w: feedback counters must be >= 0", ErrInvalidSchema)
	}
	return nil
}

func parseJSON[T interface{ Validate() error }](raw []byte, maxBytes int) (T, error) {
	var zero T
	if len(raw) > maxBytes {
		return zero, fmt.Errorf("%w: %d > %d", ErrPayloadTooLarge, len(raw), maxBytes)
	}
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		return zero, fmt.Errorf("%w: %v", ErrInvalidSchema, err)
	}
	if err := v.Validate(); err != nil {
		return zero, err
	}
	return v, nil
}

func ParseCapabilities(raw []byte) (Capabilities, error) {
	return parseJSON[Capabilities](raw, MaxCapabilitiesBytes)
}

func ParseSelect(raw []byte) (Select, error) {
	return parseJSON[Select](raw, MaxSelectBytes)
}

func ParseConfig(raw []byte) (Config, error) {
	return parseJSON[Config](raw, MaxConfigBytes)
}

func ParseReady(raw []byte) (Ready, error) {
	return parseJSON[Ready](raw, MaxReadyBytes)
}

func ParseFallback(raw []byte) (Fallback, error) {
	return parseJSON[Fallback](raw, MaxFallbackBytes)
}

func ParseFeedback(raw []byte) (Feedback, error) {
	return parseJSON[Feedback](raw, MaxFeedbackBytes)
}
