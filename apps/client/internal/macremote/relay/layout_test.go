package relay

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/jpeg"
	"net"
	"testing"

	"github.com/calabinet/calabi/apps/client/internal/macremote/session"
)

// The test Mac on 2026-12-15: a 2× built-in display at the origin, a 1080p display to its right
// 96 points higher; Screen Sharing sent 4800×1896 with the built-in display 96 pixels down.
var realMac = []screenLayout{
	{Main: true, X: 0, Y: 0, W: 1440, H: 900, PW: 2880, PH: 1800},
	{X: 1440, Y: -96, W: 1920, H: 1080, PW: 1920, PH: 1080},
}

func TestMainRegionOfTheRealMac(t *testing.T) {
	r, ok := mainRegion(4800, 1896, realMac)
	if !ok || r != image.Rect(0, 96, 2880, 1896) {
		t.Fatalf("main region %v %v", r, ok)
	}
}

func TestMainRegionFindsTheMainDisplayOnTheRight(t *testing.T) {
	screens := []screenLayout{
		{Main: true, X: 0, Y: 0, W: 1920, H: 1080, PW: 1920, PH: 1080},
		{X: -1440, Y: 0, W: 1440, H: 900, PW: 1440, PH: 900},
	}
	r, ok := mainRegion(3360, 1080, screens)
	if !ok || r != image.Rect(1440, 0, 3360, 1080) {
		t.Fatalf("main region %v %v", r, ok)
	}
}

// Anything that does not add up shows the whole picture, as before.
func TestMainRegionFallsBackToTheWholePicture(t *testing.T) {
	for name, c := range map[string]struct {
		w, h    int
		screens []screenLayout
	}{
		"one display":     {2880, 1800, realMac[:1]},
		"size mismatch":   {4000, 1896, realMac},
		"no main":         {4800, 1896, []screenLayout{realMac[1], {X: 0, Y: 0, PW: 2880, PH: 1800}}},
		"two mains":       {4800, 1896, []screenLayout{realMac[0], {Main: true, X: 1440, Y: -96, PW: 1920, PH: 1080}}},
		"no pixel size":   {4800, 1896, []screenLayout{realMac[0], {X: 1440, Y: -96}}},
		"nothing at all":  {4800, 1896, nil},
		"no picture size": {0, 0, realMac},
	} {
		if r, ok := mainRegion(c.w, c.h, c.screens); ok {
			t.Errorf("%s: cut out %v", name, r)
		}
	}
}

// The page gets only the main display, and its positions land on the main display.
func TestLoginWindowShowsOnlyTheMainDisplay(t *testing.T) {
	scr := newFakeScreen(4800, 1896)
	e := newEnv(t, func(c *Config) {
		c.DialScreen = func(net.Conn, string, string) (Screen, error) { return scr, nil }
	})
	first := good()
	first.Account, first.Password = "alice", "pw"
	ws := e.open(t, first)
	mac, _ := e.mac.accept(t)
	macSend(t, mac, session.JSONFrame(session.TypeReady, map[string]any{"version": 1, "mode": "login", "screens": realMac}))
	expect(t, ws, TypeConnecting)
	expect(t, ws, TypeConnected)
	expect(t, ws, session.TypeReady)
	pic := expect(t, ws, TypePicture)
	if w, h := binary.BigEndian.Uint16(pic.Payload[0:2]), binary.BigEndian.Uint16(pic.Payload[2:4]); w != 2880 || h != 1800 {
		t.Fatalf("picture header says %dx%d, want the main display's 2880x1800", w, h)
	}
	img, err := jpeg.Decode(bytes.NewReader(pic.Payload[4:]))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 1440 || b.Dy() != 900 {
		t.Fatalf("picture is %dx%d, want 1440x900", b.Dx(), b.Dy())
	}
	sendFrame(t, ws, session.Frame{Type: session.TypeInput, Payload: []byte{1, 0, 0, 0, 1, 0, 0, 0, 0}})
	sendFrame(t, ws, session.Frame{Type: session.TypeInput, Payload: []byte{1, 0, 0, 0, 1, 0xff, 0xff, 0xff, 0xff}})
	waitFor(t, func() bool { scr.mu.Lock(); defer scr.mu.Unlock(); return len(scr.pointers) == 2 })
	scr.mu.Lock()
	defer scr.mu.Unlock()
	if got, want := fmt.Sprint(scr.pointers), fmt.Sprint([][3]int{{0, 0, 96}, {0, 2879, 1895}}); got != want {
		t.Fatalf("pointer events %s, want %s", got, want)
	}
}
