package video

import (
	"os"
	"strings"
)

// EnvAllowedCodecs overrides the default codec allowlist for regression testing
// and policy enforcement (e.g. "hevc,av1" to disable H.264, or "none" to disable all).
const EnvAllowedCodecs = "CALABI_REMOTE_ALLOWED_CODECS"

// Policy governs which codecs are permitted on this endpoint.
// Policy has the highest priority: neither manual preference, legacy V1 fallback,
// nor runtime fallback may bypass a disabled codec.
type Policy struct {
	AllowedCodecs map[string]bool
}

// DefaultPolicy allows all three Phase 1 codecs (h264, hevc, av1).
func DefaultPolicy() Policy {
	return Policy{
		AllowedCodecs: map[string]bool{
			CodecH264: true,
			CodecHEVC: true,
			CodecAV1:  true,
		},
	}
}

// PolicyFromAllowed builds a Policy permitting only the listed known codecs.
func PolicyFromAllowed(codecs ...string) Policy {
	allowed := make(map[string]bool, len(codecs))
	for _, c := range codecs {
		name := strings.ToLower(strings.TrimSpace(c))
		if IsKnownCodec(name) {
			allowed[name] = true
		}
	}
	return Policy{AllowedCodecs: allowed}
}

// ParseAllowedCodecs parses a comma-separated list such as "hevc,av1" or "none".
// Unknown tokens are ignored (never fail open).
func ParseAllowedCodecs(raw string) Policy {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "none") {
		return Policy{AllowedCodecs: map[string]bool{}}
	}
	parts := strings.Split(trimmed, ",")
	return PolicyFromAllowed(parts...)
}

// PolicyFromEnv returns DefaultPolicy() when CALABI_REMOTE_ALLOWED_CODECS is unset,
// or ParseAllowedCodecs(val) when set (including empty string / "none").
func PolicyFromEnv() Policy {
	raw, ok := os.LookupEnv(EnvAllowedCodecs)
	if !ok {
		return DefaultPolicy()
	}
	return ParseAllowedCodecs(raw)
}

// Allows reports whether codec is permitted by this policy.
// A zero-value Policy with a nil AllowedCodecs map defaults to DefaultPolicy().
func (p Policy) Allows(codec string) bool {
	if !IsKnownCodec(codec) {
		return false
	}
	if p.AllowedCodecs == nil {
		return true
	}
	return p.AllowedCodecs[codec]
}

// AllowsH264 reports whether legacy V1 / H.264 is permitted.
func (p Policy) AllowsH264() bool {
	return p.Allows(CodecH264)
}

// AnyAllowed reports whether at least one known codec is permitted.
func (p Policy) AnyAllowed() bool {
	return p.Allows(CodecH264) || p.Allows(CodecHEVC) || p.Allows(CodecAV1)
}

// ProtocolVersions returns the video_protocol list this endpoint should advertise
// in Hello or CaptureHello given whether it implements V2.
// When H.264 is disallowed by policy, V1 is omitted (advertising [2] only).
func (p Policy) ProtocolVersions(supportsV2 bool) []int {
	var out []int
	if p.AllowsH264() {
		out = append(out, ProtocolV1)
	}
	if supportsV2 && p.AnyAllowed() {
		out = append(out, ProtocolV2)
	}
	return out
}
