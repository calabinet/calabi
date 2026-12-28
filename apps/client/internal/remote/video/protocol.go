package video

import "slices"

// Video protocol versions (independent of outer session ProtocolVersion).
const (
	ProtocolV1 = 1
	ProtocolV2 = 2
)

// Frozen Phase 1 wire frame types.
// Chosen to avoid 1..18, Windows reserved 19, 101..115, 201..205, and 240..243.
const (
	TypeVideoCapabilities byte = 20  // Controller -> Daemon, flat JSON, <= 8192 B, non-droppable
	TypeVideoReady        byte = 21  // Controller -> Daemon, flat JSON, <= 1024 B, non-droppable
	TypeVideoFallback     byte = 22  // Controller -> Daemon, flat JSON, <= 1024 B, non-droppable
	TypeVideoFeedback     byte = 23  // Controller -> Daemon, flat JSON, <= 1024 B, droppable/log-only
	TypeVideoSelect       byte = 24  // Daemon -> Capture ONLY, flat JSON, <= 2048 B (rejected from controller)
	TypeVideoConfig       byte = 116 // Capture -> Daemon -> Controller, flat JSON, <= 4096 B, non-droppable + evicts old video
	TypeVideoV2           byte = 117 // Capture -> Daemon -> Controller, binary >= 24 B, <= 16 MiB, droppable
)

// Payload byte limits per frame type.
const (
	MaxCapabilitiesBytes = 8192
	MaxReadyBytes        = 1024
	MaxFallbackBytes     = 1024
	MaxFeedbackBytes     = 1024
	MaxSelectBytes       = 2048
	MaxConfigBytes       = 4096
	MaxVideoV2Bytes      = 16 << 20
)

// Canonical codec names (flat snake_case strings).
const (
	CodecH264 = "h264"
	CodecHEVC = "hevc"
	CodecAV1  = "av1"
)

// Binary codec_id values in the V2 video header (offset 17, u8).
const (
	CodecIDUnknown uint8 = 0
	CodecIDH264    uint8 = 1
	CodecIDHEVC    uint8 = 2
	CodecIDAV1     uint8 = 3
)

// Canonical profile names (Phase 1: SDR 8-bit 4:2:0).
const (
	ProfileMain = "main"
	ProfileHigh = "high"
)

// Canonical preference values.
const (
	PrefAuto = "auto"
	PrefH264 = CodecH264
	PrefHEVC = CodecHEVC
	PrefAV1  = CodecAV1
)

// Canonical acceleration values.
const (
	AccelHardware = "hardware"
	AccelSoftware = "software"
	AccelUnknown  = "unknown"
)

// Canonical chroma subsampling values.
const (
	Chroma420 = "420"
	Chroma422 = "422"
	Chroma444 = "444"
)

// Rejection error code when policy blocks the only compatible codec.
const CodeCodecPolicy = "codec_policy"

// Fixed TypeVideoFallback reason enum values.
const (
	ReasonCodecUnsupported      = "codec_unsupported"
	ReasonProfileUnsupported    = "profile_unsupported"
	ReasonResolutionUnsupported = "resolution_unsupported"
	ReasonEncoderBusy           = "encoder_busy"
	ReasonEncoderInitFailed     = "encoder_init_failed"
	ReasonDecoderInitFailed     = "decoder_init_failed"
	ReasonHardwareLost          = "hardware_lost"
	ReasonDriverReset           = "driver_reset"
	ReasonFirstFrameTimeout     = "first_frame_timeout"
	ReasonDecodeError           = "decode_error"
	ReasonPerformanceDegraded   = "performance_degraded"
)

var validFallbackReasons = map[string]bool{
	ReasonCodecUnsupported:      true,
	ReasonProfileUnsupported:    true,
	ReasonResolutionUnsupported: true,
	ReasonEncoderBusy:           true,
	ReasonEncoderInitFailed:     true,
	ReasonDecoderInitFailed:     true,
	ReasonHardwareLost:          true,
	ReasonDriverReset:           true,
	ReasonFirstFrameTimeout:     true,
	ReasonDecodeError:           true,
	ReasonPerformanceDegraded:   true,
}

// CodecID returns the wire codec_id for a canonical codec name, or CodecIDUnknown (0).
func CodecID(name string) uint8 {
	switch name {
	case CodecH264:
		return CodecIDH264
	case CodecHEVC:
		return CodecIDHEVC
	case CodecAV1:
		return CodecIDAV1
	default:
		return CodecIDUnknown
	}
}

// CodecName returns the canonical codec name for a wire codec_id, or "".
func CodecName(id uint8) string {
	switch id {
	case CodecIDH264:
		return CodecH264
	case CodecIDHEVC:
		return CodecHEVC
	case CodecIDAV1:
		return CodecAV1
	default:
		return ""
	}
}

// IsKnownCodec reports whether name is one of h264, hevc, or av1.
func IsKnownCodec(name string) bool {
	return CodecID(name) != CodecIDUnknown
}

// ValidProfile reports whether profile is valid for the given codec in Phase 1.
func ValidProfile(codec, profile string) bool {
	switch codec {
	case CodecH264:
		return profile == ProfileMain || profile == ProfileHigh
	case CodecHEVC:
		return profile == ProfileMain
	case CodecAV1:
		return profile == ProfileMain
	default:
		return false
	}
}

// ValidPreference reports whether pref is one of auto, h264, hevc, or av1.
func ValidPreference(pref string) bool {
	return pref == PrefAuto || IsKnownCodec(pref)
}

// ValidAcceleration reports whether accel is hardware, software, or unknown.
func ValidAcceleration(accel string) bool {
	return accel == AccelHardware || accel == AccelSoftware || accel == AccelUnknown
}

// ValidChroma reports whether chroma is a recognized subsampling label.
func ValidChroma(chroma string) bool {
	return chroma == Chroma420 || chroma == Chroma422 || chroma == Chroma444
}

// ValidFallbackReason reports whether reason is in the frozen Phase 1 reason enum.
func ValidFallbackReason(reason string) bool {
	return validFallbackReasons[reason]
}

// ControllerLimit returns the maximum payload size accepted from a controller for a V2
// video frame type, or -1 if the controller is not allowed to send that frame type.
// Returns (limit, handled) where handled is true for frame types defined by this package.
func ControllerLimit(t byte) (int, bool) {
	switch t {
	case TypeVideoCapabilities:
		return MaxCapabilitiesBytes, true
	case TypeVideoReady:
		return MaxReadyBytes, true
	case TypeVideoFallback:
		return MaxFallbackBytes, true
	case TypeVideoFeedback:
		return MaxFeedbackBytes, true
	case TypeVideoSelect, TypeVideoConfig, TypeVideoV2:
		return -1, true
	default:
		return -1, false
	}
}

// CaptureLimit returns the maximum payload size accepted from the capture process for a V2
// video frame type, or -1 if the capture process is not allowed to send that frame type.
func CaptureLimit(t byte) (int, bool) {
	switch t {
	case TypeVideoConfig:
		return MaxConfigBytes, true
	case TypeVideoV2:
		return MaxVideoV2Bytes, true
	case TypeVideoCapabilities, TypeVideoReady, TypeVideoFallback, TypeVideoFeedback, TypeVideoSelect:
		return -1, true
	default:
		return -1, false
	}
}

// NegotiateProtocol selects the highest mutually supported video protocol version (2 or 1).
// An empty slice means legacy peer (implicitly supports [1] only).
// Returns 0 if there is no common protocol version (for example, controller sent [2] because
// H.264 is disabled, while host only supports [1]).
func NegotiateProtocol(controllerVersions, hostVersions []int) int {
	if len(controllerVersions) == 0 {
		controllerVersions = []int{ProtocolV1}
	}
	if len(hostVersions) == 0 {
		hostVersions = []int{ProtocolV1}
	}
	if slices.Contains(controllerVersions, ProtocolV2) && slices.Contains(hostVersions, ProtocolV2) {
		return ProtocolV2
	}
	if slices.Contains(controllerVersions, ProtocolV1) && slices.Contains(hostVersions, ProtocolV1) {
		return ProtocolV1
	}
	return 0
}
