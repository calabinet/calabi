package server

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"

	"rsc.io/qr"
)

// encodeQRDataURL encodes text as a scaled black-on-white QR code PNG data URI
// with a 4-module white quiet zone so mobile cameras scan it reliably in both
// light and dark themes.
func encodeQRDataURL(text string) (string, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	const (
		quiet = 4
		scale = 5
	)
	modules := code.Size + 2*quiet
	dim := modules * scale
	img := image.NewPaletted(image.Rect(0, 0, dim, dim), color.Palette{
		color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff},
		color.RGBA{R: 0x00, G: 0x00, B: 0x00, A: 0xff},
	})
	for my := 0; my < code.Size; my++ {
		for mx := 0; mx < code.Size; mx++ {
			if !code.Black(mx, my) {
				continue
			}
			px := (mx + quiet) * scale
			py := (my + quiet) * scale
			for dy := 0; dy < scale; dy++ {
				row := (py+dy)*img.Stride + px
				for dx := 0; dx < scale; dx++ {
					img.Pix[row+dx] = 1
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}
