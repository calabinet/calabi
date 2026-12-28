package rfb

import (
	"bytes"
	"compress/zlib"
	"testing"
)

// Two rectangles share one zlib stream, each ended by a sync flush, as the
// server sends them. Covers solid, packed-palette and plain-RLE tiles.
func TestZRLEConsecutiveRects(t *testing.T) {
	var out bytes.Buffer
	zw := zlib.NewWriter(&out)
	rect := func(raw []byte) []byte {
		out.Reset()
		zw.Write(raw)
		zw.Flush()
		return append([]byte(nil), out.Bytes()...)
	}
	// 4x2 rect: palette of 2 (red, blue), 1 bit per pixel, rows padded to bytes.
	first := rect([]byte{2, 0, 0, 255, 255, 0, 0, 0b0101_0000, 0b1010_0000})
	// 3x1 rect: plain RLE, one green run of 3.
	second := rect([]byte{128, 0, 255, 0, 2})
	// 2x2 solid white.
	third := rect([]byte{1, 255, 255, 255})

	z := newZRLE(8, 8)
	if err := z.rect(0, 0, 4, 2, first); err != nil {
		t.Fatal(err)
	}
	if err := z.rect(4, 4, 3, 1, second); err != nil {
		t.Fatal(err)
	}
	if err := z.rect(6, 6, 2, 2, third); err != nil {
		t.Fatal(err)
	}
	px := func(x, y int) [3]byte {
		c := z.fb.RGBAAt(x, y)
		return [3]byte{c.R, c.G, c.B}
	}
	if px(0, 0) != [3]byte{255, 0, 0} || px(1, 0) != [3]byte{0, 0, 255} || px(0, 1) != [3]byte{0, 0, 255} || px(1, 1) != [3]byte{255, 0, 0} {
		t.Fatalf("palette tile wrong: %v %v %v %v", px(0, 0), px(1, 0), px(0, 1), px(1, 1))
	}
	if px(4, 4) != [3]byte{0, 255, 0} || px(6, 4) != [3]byte{0, 255, 0} {
		t.Fatalf("RLE tile wrong: %v %v", px(4, 4), px(6, 4))
	}
	if px(7, 7) != [3]byte{255, 255, 255} {
		t.Fatalf("solid tile wrong: %v", px(7, 7))
	}
}
