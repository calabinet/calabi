package rfb

import (
	"compress/zlib"
	"errors"
	"fmt"
	"image"
	"io"
)

// feed hands one rectangle's compressed bytes to the connection-long zlib
// stream. It implements io.ByteReader so compress/flate never reads ahead
// into the next rectangle.
type feed struct{ b []byte }

func (f *feed) Read(p []byte) (int, error) {
	if len(f.b) == 0 {
		return 0, io.ErrUnexpectedEOF
	}
	n := copy(p, f.b)
	f.b = f.b[n:]
	return n, nil
}

func (f *feed) ReadByte() (byte, error) {
	if len(f.b) == 0 {
		return 0, io.ErrUnexpectedEOF
	}
	c := f.b[0]
	f.b = f.b[1:]
	return c, nil
}

// zrle decodes RFB ZRLE rectangles into an RGBA framebuffer. The pixel format
// is the one this probe requests: 32 bpp little-endian with 8-bit channels at
// shifts 16/8/0, so a CPIXEL is three bytes in B, G, R order.
type zrle struct {
	src *feed
	zr  io.Reader
	fb  *image.RGBA
}

func newZRLE(w, h int) *zrle { return &zrle{src: &feed{}, fb: image.NewRGBA(image.Rect(0, 0, w, h))} }

func (z *zrle) rect(x, y, w, h int, data []byte) error {
	// The sync-flush marker ending the previous rectangle is read lazily, so
	// keep whatever it left behind in front of the new bytes.
	z.src.b = append(z.src.b, data...)
	if z.zr == nil {
		zr, err := zlib.NewReader(z.src)
		if err != nil {
			return err
		}
		z.zr = zr
	}
	buf := make([]byte, 0, 64*64*3)
	need := func(n int) ([]byte, error) {
		if cap(buf) < n {
			buf = make([]byte, n)
		}
		buf = buf[:n]
		_, err := io.ReadFull(z.zr, buf)
		return buf, err
	}
	one := func() (byte, error) {
		b, err := need(1)
		if err != nil {
			return 0, err
		}
		return b[0], nil
	}
	cpixel := func() ([4]byte, error) {
		b, err := need(3)
		if err != nil {
			return [4]byte{}, err
		}
		return [4]byte{b[2], b[1], b[0], 255}, nil
	}
	runLen := func() (int, error) {
		n := 1
		for {
			c, err := one()
			if err != nil {
				return 0, err
			}
			n += int(c)
			if c != 255 {
				return n, nil
			}
		}
	}
	put := func(px, py int, c [4]byte) {
		o := z.fb.PixOffset(px, py)
		copy(z.fb.Pix[o:o+4], c[:])
	}

	for ty := 0; ty < h; ty += 64 {
		th := min(64, h-ty)
		for tx := 0; tx < w; tx += 64 {
			tw := min(64, w-tx)
			sub, err := one()
			if err != nil {
				return err
			}
			at := func(i int) (int, int) { return x + tx + i%tw, y + ty + i/tw }
			switch {
			case sub == 0:
				for i := 0; i < tw*th; i++ {
					c, err := cpixel()
					if err != nil {
						return err
					}
					px, py := at(i)
					put(px, py, c)
				}
			case sub == 1:
				c, err := cpixel()
				if err != nil {
					return err
				}
				for i := 0; i < tw*th; i++ {
					px, py := at(i)
					put(px, py, c)
				}
			case sub >= 2 && sub <= 16:
				pal := make([][4]byte, sub)
				for i := range pal {
					if pal[i], err = cpixel(); err != nil {
						return err
					}
				}
				bits := 4
				if sub == 2 {
					bits = 1
				} else if sub <= 4 {
					bits = 2
				}
				rowBytes := (tw*bits + 7) / 8
				for row := 0; row < th; row++ {
					packed, err := need(rowBytes)
					if err != nil {
						return err
					}
					for col := 0; col < tw; col++ {
						shift := 8 - bits*(col%(8/bits)+1)
						idx := int(packed[col*bits/8]>>shift) & (1<<bits - 1)
						if idx >= len(pal) {
							return fmt.Errorf("palette index %d out of range", idx)
						}
						put(x+tx+col, y+ty+row, pal[idx])
					}
				}
			case sub == 128:
				for i := 0; i < tw*th; {
					c, err := cpixel()
					if err != nil {
						return err
					}
					n, err := runLen()
					if err != nil {
						return err
					}
					for ; n > 0 && i < tw*th; n-- {
						px, py := at(i)
						put(px, py, c)
						i++
					}
				}
			case sub >= 130:
				pal := make([][4]byte, sub-128)
				for i := range pal {
					if pal[i], err = cpixel(); err != nil {
						return err
					}
				}
				for i := 0; i < tw*th; {
					idx, err := one()
					if err != nil {
						return err
					}
					n := 1
					if idx&0x80 != 0 {
						if n, err = runLen(); err != nil {
							return err
						}
					}
					c := int(idx & 0x7f)
					if c >= len(pal) {
						return errors.New("palette RLE index out of range")
					}
					for ; n > 0 && i < tw*th; n-- {
						px, py := at(i)
						put(px, py, pal[c])
						i++
					}
				}
			default:
				return fmt.Errorf("invalid ZRLE subencoding %d", sub)
			}
		}
	}
	if len(z.src.b) > 16 {
		return fmt.Errorf("%d unread bytes left in ZRLE rectangle", len(z.src.b))
	}
	return nil
}

// raw copies a Raw rectangle (32 bpp, B G R x byte order) into the framebuffer.
func (z *zrle) raw(x, y, w, h int, data []byte) {
	for row := 0; row < h; row++ {
		for col := 0; col < w; col++ {
			o := (row*w + col) * 4
			p := z.fb.PixOffset(x+col, y+row)
			z.fb.Pix[p], z.fb.Pix[p+1], z.fb.Pix[p+2], z.fb.Pix[p+3] = data[o+2], data[o+1], data[o], 255
		}
	}
}

// copyRect moves a block already on screen; rows run in the order that is safe
// when the source and destination overlap.
func (z *zrle) copyRect(x, y, w, h, sx, sy int) {
	step, row := 1, 0
	if sy < y {
		step, row = -1, h-1
	}
	for i := 0; i < h; i, row = i+1, row+step {
		so := z.fb.PixOffset(sx, sy+row)
		do := z.fb.PixOffset(x, y+row)
		copy(z.fb.Pix[do:do+w*4], z.fb.Pix[so:so+w*4])
	}
}

// lit reports the fraction of sampled pixels that are not near-black, to tell a
// real desktop from a blank (asleep or capture-blocked) screen.
func (z *zrle) lit() float64 {
	b := z.fb.Bounds()
	n, on := 0, 0
	for y := 0; y < b.Dy(); y += 8 {
		for x := 0; x < b.Dx(); x += 8 {
			c := z.fb.RGBAAt(x, y)
			n++
			if c.R > 12 || c.G > 12 || c.B > 12 {
				on++
			}
		}
	}
	return float64(on) / float64(n)
}

// fingerprint is a cheap hash of sampled pixels, to see whether the picture
// changes over time.
func (z *zrle) fingerprint() uint32 {
	b := z.fb.Bounds()
	h := uint32(2166136261)
	for y := 0; y < b.Dy(); y += 7 {
		for x := 0; x < b.Dx(); x += 7 {
			c := z.fb.RGBAAt(x, y)
			h = (h ^ uint32(c.R)) * 16777619
			h = (h ^ uint32(c.G)) * 16777619
			h = (h ^ uint32(c.B)) * 16777619
		}
	}
	return h
}
