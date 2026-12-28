package video

import (
	"errors"
	"fmt"
	"slices"
)

const (
	// DefaultMaxFallbacks bounds runtime codec fallback attempts within a single session.
	DefaultMaxFallbacks = 3
)

var (
	ErrNoCommonCodec      = errors.New("no mutually supported allowed video codec")
	ErrDisallowedByPolicy = errors.New("requested codec disallowed by policy")
	ErrStaleGeneration    = errors.New("ignoring fallback for stale generation")
	ErrFallbackExhausted  = errors.New("video fallback attempts exhausted")
)

// Target describes the desired display dimensions and frame rate for selection.
type Target struct {
	Width  int
	Height int
	FPS    int
	// AllowSoftwareAV1Decode defaults to false (mobile and default paths do not use AV1 SW decode).
	AllowSoftwareAV1Decode bool
	// PreferAV1Auto enables selecting AV1 ahead of HEVC in auto mode when both sides
	// advertise hardware low-latency AV1.
	PreferAV1Auto bool
}

// Choice is the concrete encoder/decoder match picked by Selector.
type Choice struct {
	Codec      string
	Profile    string
	Width      int
	Height     int
	FPS        int
	BitDepth   int
	Chroma     string
	LowLatency bool
	// Reduced is true when the matched mode had to constrain width/height/fps below Target.
	Reduced bool
}

// Selector encapsulates Phase 1 codec selection and session-scoped fallback state.
type Selector struct {
	Policy       Policy
	Encoders     []CodecCapability
	Capabilities Capabilities
	Target       Target
	MaxFallbacks int

	excluded         map[string]bool
	transientRetried map[string]bool
	fallbacks        int
}

// NewSelector constructs a Selector for one V2 session.
func NewSelector(policy Policy, encoders []CodecCapability, caps Capabilities, target Target) *Selector {
	return &Selector{
		Policy:           policy,
		Encoders:         encoders,
		Capabilities:     caps,
		Target:           target,
		MaxFallbacks:     DefaultMaxFallbacks,
		excluded:         make(map[string]bool),
		transientRetried: make(map[string]bool),
	}
}

// Select picks the best allowed (codec, profile, mode) intersection for the current session state.
func (s *Selector) Select() (Choice, error) {
	if !s.Policy.AnyAllowed() {
		return Choice{}, ErrDisallowedByPolicy
	}

	type scored struct {
		choice Choice
		score  int
	}

	var candidates []scored
	pref := s.Capabilities.Preference
	if pref == "" {
		pref = PrefAuto
	}

	for _, enc := range s.Encoders {
		if !s.Policy.Allows(enc.Codec) || s.excluded[enc.Codec] {
			continue
		}
		// Phase 1: host must have 8-bit 4:2:0 support and never use AV1 software encode.
		if !hasInt(enc.BitDepths, 8) || !slices.Contains(enc.Chroma, Chroma420) {
			continue
		}
		if enc.Codec == CodecAV1 && enc.Acceleration != AccelHardware {
			continue
		}

		for _, dec := range s.Capabilities.Decoders {
			if dec.Codec != enc.Codec {
				continue
			}
			if !hasInt(dec.BitDepths, 8) || !slices.Contains(dec.Chroma, Chroma420) {
				continue
			}
			if dec.Codec == CodecAV1 && dec.Acceleration != AccelHardware && !s.Target.AllowSoftwareAV1Decode {
				continue
			}
			// In auto mode, AV1 requires both hardware encode and hardware decode.
			if pref == PrefAuto && dec.Codec == CodecAV1 && dec.Acceleration != AccelHardware {
				continue
			}

			profile := pickProfile(enc.Codec, enc.Profiles, dec.Profiles)
			if profile == "" {
				continue
			}

			w, h, fps, reduced, ok := matchJointMode(enc.Modes, dec.Modes, s.Target)
			if !ok {
				continue
			}

			choice := Choice{
				Codec:      enc.Codec,
				Profile:    profile,
				Width:      w,
				Height:     h,
				FPS:        fps,
				BitDepth:   8,
				Chroma:     Chroma420,
				LowLatency: enc.LowLatency && dec.LowLatency,
				Reduced:    reduced,
			}

			score := s.scoreCandidate(enc, dec, choice, pref)
			candidates = append(candidates, scored{choice: choice, score: score})
		}
	}

	if len(candidates) == 0 {
		if pref != PrefAuto && !s.Policy.Allows(pref) {
			return Choice{}, fmt.Errorf("%w: %s", ErrDisallowedByPolicy, pref)
		}
		return Choice{}, ErrNoCommonCodec
	}

	best := candidates[0]
	for _, c := range candidates[1:] {
		if c.score > best.score {
			best = c
		}
	}
	return best.choice, nil
}

// HandleFallback processes a controller TypeVideoFallback against the active generation.
// Stale or mismatched fallbacks (fb.Generation != activeGen) are ignored with ErrStaleGeneration.
func (s *Selector) HandleFallback(fb Fallback, activeGen uint32) (Choice, error) {
	if err := fb.Validate(); err != nil {
		return Choice{}, err
	}
	if activeGen > 0 && fb.Generation != activeGen {
		return Choice{}, fmt.Errorf("%w: got %d != active %d", ErrStaleGeneration, fb.Generation, activeGen)
	}
	maxFB := s.MaxFallbacks
	if maxFB <= 0 {
		maxFB = DefaultMaxFallbacks
	}
	if s.fallbacks >= maxFB {
		return Choice{}, ErrFallbackExhausted
	}
	s.fallbacks++

	// Transient hardware/resource errors may retry the same codec at most once if retryable;
	// all other failures (or a second failure) exclude the codec for this session.
	transient := fb.Retryable && (fb.Reason == ReasonEncoderBusy || fb.Reason == ReasonDriverReset || fb.Reason == ReasonHardwareLost)
	if transient && !s.transientRetried[fb.FailedCodec] {
		s.transientRetried[fb.FailedCodec] = true
	} else {
		s.excluded[fb.FailedCodec] = true
	}

	return s.Select()
}

// Exclude marks a codec as unavailable for the remainder of the session (e.g. host encoder init failed).
func (s *Selector) Exclude(codec string) {
	s.excluded[codec] = true
}

// ResetExclusions clears session exclusions (for example after an explicit environment change or user retry).
func (s *Selector) ResetExclusions() {
	clear(s.excluded)
	clear(s.transientRetried)
	s.fallbacks = 0
}

func (s *Selector) scoreCandidate(enc, dec CodecCapability, ch Choice, pref string) int {
	score := 0

	// 1. Explicit allowed user preference gets top priority (never overrides policy, already filtered).
	if pref != PrefAuto && ch.Codec == pref {
		score += 1_000_000
	}

	// 2. Full target mode coverage beats reduced resolution/fps.
	if !ch.Reduced {
		score += 100_000
	} else {
		// Among reduced modes, prefer larger pixel*fps throughput.
		score += min(50_000, (ch.Width*ch.Height/10_000)*ch.FPS)
	}

	// 3. Hardware acceleration beats unknown/software on both sides.
	score += accelScore(enc.Acceleration) * 10_000
	score += accelScore(dec.Acceleration) * 5_000

	// 4. Low latency preference.
	if ch.LowLatency {
		score += 3_000
	} else if enc.LowLatency || dec.LowLatency {
		score += 1_000
	}

	// 5. Auto-mode codec tier ranking:
	//    HEVC is the default primary when hardware+low-latency; AV1 beats HEVC when
	//    PreferAV1Auto is set and both sides have hardware AV1; H.264 is the compatibility baseline.
	bothHW := enc.Acceleration == AccelHardware && dec.Acceleration == AccelHardware
	switch ch.Codec {
	case CodecAV1:
		if bothHW && s.Target.PreferAV1Auto {
			score += 2_500
		} else if bothHW {
			score += 1_500
		} else {
			score += 100
		}
	case CodecHEVC:
		if bothHW {
			score += 2_000
		} else {
			score += 500
		}
	case CodecH264:
		score += 1_000
	}

	return score
}

func accelScore(accel string) int {
	switch accel {
	case AccelHardware:
		return 3
	case AccelUnknown:
		return 2
	case AccelSoftware:
		return 1
	default:
		return 0
	}
}

func pickProfile(codec string, encProfiles, decProfiles []string) string {
	// Prefer main first for consistency with Phase 1 SDR 8-bit 4:2:0 low-latency encoders.
	order := []string{ProfileMain, ProfileHigh}
	if codec != CodecH264 {
		order = []string{ProfileMain}
	}
	for _, want := range order {
		if slices.Contains(encProfiles, want) && slices.Contains(decProfiles, want) {
			return want
		}
	}
	return ""
}

// matchJointMode verifies whether a single encoder mode and a single decoder mode can jointly
// sustain Target without mixing width/height from one mode with fps from another.
// If no pair covers Target in full, it selects the highest sustainable intersection mode.
func matchJointMode(encModes, decModes []Mode, target Target) (w, h, fps int, reduced, ok bool) {
	wantW, wantH, wantFPS := target.Width, target.Height, target.FPS
	if wantW <= 0 {
		wantW = 1920
	}
	if wantH <= 0 {
		wantH = 1080
	}
	if wantFPS <= 0 {
		wantFPS = 60
	}

	var bestReducedW, bestReducedH, bestReducedFPS int
	var bestMetric int64

	for _, em := range encModes {
		for _, dm := range decModes {
			iw := min(em.Width, dm.Width)
			ih := min(em.Height, dm.Height)
			ifps := min(em.FPS, dm.FPS)
			if iw < MinWidthHeight || ih < MinWidthHeight || ifps < MinFPS {
				continue
			}
			// Exact/full coverage of Target by this single (em, dm) pair.
			if iw >= wantW && ih >= wantH && ifps >= wantFPS {
				return wantW, wantH, wantFPS, false, true
			}
			// Candidate reduced mode clamped to Target so we never exceed requested dimensions/fps.
			cw := min(iw, wantW)
			ch := min(ih, wantH)
			cfps := min(ifps, wantFPS)
			metric := int64(cw) * int64(ch) * int64(cfps)
			if metric > bestMetric {
				bestMetric = metric
				bestReducedW, bestReducedH, bestReducedFPS = cw, ch, cfps
			}
		}
	}

	if bestMetric > 0 {
		return bestReducedW, bestReducedH, bestReducedFPS, true, true
	}
	return 0, 0, 0, false, false
}

func hasInt(s []int, want int) bool {
	return slices.Contains(s, want)
}
