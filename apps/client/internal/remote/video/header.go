package video

import (
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	// V1HeaderSize is the legacy 17-byte header for TypeVideo (103):
	//   [0..4]  display_id (u32 BE)
	//   [4..8]  sequence   (u32 BE)
	//   [8..16] pts_us     (u64 BE)
	//   [16]    flags      (u8, bit 0 = keyframe, bits 1..7 must be 0)
	V1HeaderSize = 17

	// V2HeaderSize is the 24-byte header for TypeVideoV2 (117):
	//   [0..4]   display_id (u32 BE)
	//   [4..8]   sequence   (u32 BE)
	//   [8..16]  pts_us     (u64 BE)
	//   [16]     flags      (u8, bit 0 = keyframe, bits 1..7 must be 0)
	//   [17]     codec_id   (u8, 1=h264, 2=hevc, 3=av1)
	//   [18..20] reserved   (u16 BE, must be 0 when sent)
	//   [20..24] generation (u32 BE, >= 1)
	V2HeaderSize = 24

	// FlagKeyframe is bit 0 of the flags byte in both V1 and V2 headers.
	FlagKeyframe uint8 = 0x01
)

var (
	ErrShortFrame      = errors.New("video frame shorter than header")
	ErrInvalidFlags    = errors.New("video header has non-zero reserved flag bits")
	ErrInvalidCodecID  = errors.New("video V2 header has invalid codec_id")
	ErrInvalidReserved = errors.New("video V2 header has non-zero reserved field")
	ErrInvalidGen      = errors.New("video V2 header generation must be >= 1")
)

// V1Header is the parsed 17-byte header of TypeVideo (103).
type V1Header struct {
	DisplayID uint32
	Sequence  uint32
	PTSUs     uint64
	Flags     uint8
}

// Keyframe reports whether bit 0 of Flags is set.
func (h V1Header) Keyframe() bool {
	return (h.Flags & FlagKeyframe) != 0
}

// Validate checks that reserved flag bits are zero.
func (h V1Header) Validate() error {
	if h.Flags & ^FlagKeyframe != 0 {
		return fmt.Errorf("%w: 0x%02x", ErrInvalidFlags, h.Flags)
	}
	return nil
}

// EncodeV1Header writes the 17-byte big-endian V1 header into dst (len >= 17).
func EncodeV1Header(dst []byte, h V1Header) error {
	if len(dst) < V1HeaderSize {
		return fmt.Errorf("%w: need %d bytes, got %d", ErrShortFrame, V1HeaderSize, len(dst))
	}
	if err := h.Validate(); err != nil {
		return err
	}
	binary.BigEndian.PutUint32(dst[0:4], h.DisplayID)
	binary.BigEndian.PutUint32(dst[4:8], h.Sequence)
	binary.BigEndian.PutUint64(dst[8:16], h.PTSUs)
	dst[16] = h.Flags
	return nil
}

// DecodeV1Header parses a 17-byte big-endian V1 header.
func DecodeV1Header(src []byte) (V1Header, error) {
	if len(src) < V1HeaderSize {
		return V1Header{}, fmt.Errorf("%w: need %d bytes, got %d", ErrShortFrame, V1HeaderSize, len(src))
	}
	h := V1Header{
		DisplayID: binary.BigEndian.Uint32(src[0:4]),
		Sequence:  binary.BigEndian.Uint32(src[4:8]),
		PTSUs:     binary.BigEndian.Uint64(src[8:16]),
		Flags:     src[16],
	}
	if err := h.Validate(); err != nil {
		return V1Header{}, err
	}
	return h, nil
}

// EncodeV1Frame builds a TypeVideo (103) payload: 17-byte header + encoded data.
func EncodeV1Frame(h V1Header, data []byte) ([]byte, error) {
	out := make([]byte, V1HeaderSize+len(data))
	if err := EncodeV1Header(out[:V1HeaderSize], h); err != nil {
		return nil, err
	}
	copy(out[V1HeaderSize:], data)
	return out, nil
}

// DecodeV1Frame parses a TypeVideo (103) payload into its header and remaining slice.
func DecodeV1Frame(payload []byte) (V1Header, []byte, error) {
	h, err := DecodeV1Header(payload)
	if err != nil {
		return V1Header{}, nil, err
	}
	return h, payload[V1HeaderSize:], nil
}

// V2Header is the parsed 24-byte header of TypeVideoV2 (117).
type V2Header struct {
	DisplayID  uint32
	Sequence   uint32
	PTSUs      uint64
	Flags      uint8
	CodecID    uint8
	Reserved   uint16
	Generation uint32
}

// Keyframe reports whether bit 0 of Flags is set.
func (h V2Header) Keyframe() bool {
	return (h.Flags & FlagKeyframe) != 0
}

// Codec returns the canonical codec name for CodecID, or "".
func (h V2Header) Codec() string {
	return CodecName(h.CodecID)
}

// Validate checks all frozen Phase 1 invariants on a V2 header.
func (h V2Header) Validate() error {
	if h.Flags & ^FlagKeyframe != 0 {
		return fmt.Errorf("%w: 0x%02x", ErrInvalidFlags, h.Flags)
	}
	if CodecName(h.CodecID) == "" {
		return fmt.Errorf("%w: %d", ErrInvalidCodecID, h.CodecID)
	}
	if h.Reserved != 0 {
		return fmt.Errorf("%w: 0x%04x", ErrInvalidReserved, h.Reserved)
	}
	if h.Generation == 0 {
		return ErrInvalidGen
	}
	return nil
}

// EncodeV2Header writes the 24-byte big-endian V2 header into dst (len >= 24).
// Reserved is always validated to be zero.
func EncodeV2Header(dst []byte, h V2Header) error {
	if len(dst) < V2HeaderSize {
		return fmt.Errorf("%w: need %d bytes, got %d", ErrShortFrame, V2HeaderSize, len(dst))
	}
	if err := h.Validate(); err != nil {
		return err
	}
	binary.BigEndian.PutUint32(dst[0:4], h.DisplayID)
	binary.BigEndian.PutUint32(dst[4:8], h.Sequence)
	binary.BigEndian.PutUint64(dst[8:16], h.PTSUs)
	dst[16] = h.Flags
	dst[17] = h.CodecID
	binary.BigEndian.PutUint16(dst[18:20], 0)
	binary.BigEndian.PutUint32(dst[20:24], h.Generation)
	return nil
}

// DecodeV2Header parses a 24-byte big-endian V2 header and validates Phase 1 invariants.
func DecodeV2Header(src []byte) (V2Header, error) {
	if len(src) < V2HeaderSize {
		return V2Header{}, fmt.Errorf("%w: need %d bytes, got %d", ErrShortFrame, V2HeaderSize, len(src))
	}
	h := V2Header{
		DisplayID:  binary.BigEndian.Uint32(src[0:4]),
		Sequence:   binary.BigEndian.Uint32(src[4:8]),
		PTSUs:      binary.BigEndian.Uint64(src[8:16]),
		Flags:      src[16],
		CodecID:    src[17],
		Reserved:   binary.BigEndian.Uint16(src[18:20]),
		Generation: binary.BigEndian.Uint32(src[20:24]),
	}
	if err := h.Validate(); err != nil {
		return V2Header{}, err
	}
	return h, nil
}

// EncodeV2Frame builds a TypeVideoV2 (117) payload: 24-byte header + encoded data.
func EncodeV2Frame(h V2Header, data []byte) ([]byte, error) {
	if V2HeaderSize+len(data) > MaxVideoV2Bytes {
		return nil, fmt.Errorf("video V2 payload %d exceeds limit %d", V2HeaderSize+len(data), MaxVideoV2Bytes)
	}
	out := make([]byte, V2HeaderSize+len(data))
	if err := EncodeV2Header(out[:V2HeaderSize], h); err != nil {
		return nil, err
	}
	copy(out[V2HeaderSize:], data)
	return out, nil
}

// DecodeV2Frame parses a TypeVideoV2 (117) payload into its header and remaining slice.
func DecodeV2Frame(payload []byte) (V2Header, []byte, error) {
	if len(payload) > MaxVideoV2Bytes {
		return V2Header{}, nil, fmt.Errorf("video V2 payload %d exceeds limit %d", len(payload), MaxVideoV2Bytes)
	}
	h, err := DecodeV2Header(payload)
	if err != nil {
		return V2Header{}, nil, err
	}
	return h, payload[V2HeaderSize:], nil
}
