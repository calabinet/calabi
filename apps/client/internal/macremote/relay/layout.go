package relay

import (
	"encoding/json"
	"image"
	"math"
)

// screenLayout is one physical display as the Mac arranges them (session's LoginLayout): its
// place and size in points and its size in pixels.
type screenLayout struct {
	Main bool    `json:"main"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
	PW   int     `json:"pw"`
	PH   int     `json:"ph"`
}

// screensOf reads the displays from a login window ready frame; nil when there are none.
func screensOf(ready []byte) []screenLayout {
	var v struct {
		Screens []screenLayout `json:"screens"`
	}
	if json.Unmarshal(ready, &v) != nil {
		return nil
	}
	return v.Screens
}

// mainRegion finds the main display, where the login window is, in the picture the system's
// Screen Sharing sends: every display at its own pixel size, placed as the displays are arranged.
// How points turn into the picture's pixels is not documented: on a real Mac (2026-12-15, a 2×
// built-in display at the origin, a 1× one to its right 96 points higher) the picture was
// 4800×1896, so across by the built-in display's 2 and up and down by 1. Every whole scale up to
// 3 is tried on each axis; the main display is cut out only when the arrangement it gives fills
// the picture exactly without overlaps, and every arrangement that does agrees on where the main
// display is. Otherwise the whole picture is shown, as before.
func mainRegion(fbW, fbH int, screens []screenLayout) (image.Rectangle, bool) {
	if len(screens) < 2 || fbW <= 0 || fbH <= 0 {
		return image.Rectangle{}, false
	}
	main := -1
	for i, s := range screens {
		if s.PW <= 0 || s.PH <= 0 {
			return image.Rectangle{}, false
		}
		if s.Main {
			if main >= 0 {
				return image.Rectangle{}, false
			}
			main = i
		}
	}
	if main < 0 {
		return image.Rectangle{}, false
	}
	var found image.Rectangle
	matches := 0
	rects := make([]image.Rectangle, len(screens))
	for sx := 1; sx <= 3; sx++ {
		for sy := 1; sy <= 3; sy++ {
			for i, s := range screens {
				x, y := int(math.Round(s.X*float64(sx))), int(math.Round(s.Y*float64(sy)))
				rects[i] = image.Rect(x, y, x+s.PW, y+s.PH)
			}
			union := rects[0]
			for _, r := range rects[1:] {
				union = union.Union(r)
			}
			if union.Dx() != fbW || union.Dy() != fbH || overlaps(rects) {
				continue
			}
			r := rects[main].Sub(union.Min)
			if matches > 0 && r != found {
				return image.Rectangle{}, false
			}
			found = r
			matches++
		}
	}
	return found, matches > 0
}

func overlaps(rects []image.Rectangle) bool {
	for i := range rects {
		for j := i + 1; j < len(rects); j++ {
			if rects[i].Overlaps(rects[j]) {
				return true
			}
		}
	}
	return false
}
