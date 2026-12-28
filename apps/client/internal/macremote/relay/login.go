package relay

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"net"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"

	"github.com/calabinet/calabi/apps/client/internal/macremote/rfb"
	"github.com/calabinet/calabi/apps/client/internal/macremote/session"
)

// Screen is the screen sharing client of the login window mode.
type Screen interface {
	Size() (int, int)
	Image() *image.RGBA
	Changed() <-chan struct{}
	Err() error
	Fingerprint() uint32
	Key(sym uint32, down bool) error
	Pointer(buttons byte, x, y int) error
	Type(text string) error
	Tap(sym uint32) error
	Close()
}

func dialRFB(conn net.Conn, user, pass string) (Screen, error) {
	c, err := rfb.Dial(conn, user, pass)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// typable says whether the screen sharing client can type every character of a password.
func typable(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r > 0x7e {
			return false
		}
	}
	return true
}

// loginNet tells the page how the pictures are arriving, so that it does not take a slow line for
// a screen that stays dark. Sizes and times only.
type loginNet struct {
	Bytes     int64 `json:"bytes"`
	Updates   int   `json:"updates"`
	Receiving bool  `json:"receiving"`
	IdleMS    int64 `json:"idle_ms"`
	Size      int64 `json:"size"` // of the update being received, else of the last one
	TookMS    int64 `json:"took_ms"`
}

func progressOf(scr Screen) (rfb.Progress, bool) {
	p, ok := scr.(interface{ Progress() rfb.Progress })
	if !ok {
		return rfb.Progress{}, false
	}
	return p.Progress(), true
}

// loginNetEvery is how often the page hears about a picture that is still arriving.
const loginNetEvery = time.Second

// maxPictureEdge is the longest side of a login window picture sent to the page.
const maxPictureEdge = 1920

// serveLogin runs the login window mode: pictures of the Mac's login window out, keys and the
// pointer in. The page keeps using the Mac's input frames; the daemon turns them into screen
// sharing events. The Mac ends the stream when the password goes in, and the page then
// reconnects for the desktop.
func (s *Service) serveLogin(pg *page, ws *websocket.Conn, conn net.Conn, first firstMessage, ready []byte) {
	if first.Account == "" || first.Password == "" {
		pg.fail(CodeAccountNeeded, "the login window needs the Mac account and its password")
		return
	}
	// The screen sharing greets with its own banner, not with our frames.
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	scr, err := s.cfg.DialScreen(conn, first.Account, first.Password)
	_ = conn.SetDeadline(time.Time{})
	first.Password = ""
	if err != nil {
		code := CodeProtocol
		if strings.Contains(strings.ToLower(err.Error()), "authentication") {
			code = CodeLoginFailed
		}
		s.cfg.Logger.Info("mac remote: login window screen sharing did not open", "code", code)
		pg.fail(code, "could not open the login window")
		return
	}
	defer scr.Close()

	// The page shows only the main display, where the login window is, when the Mac's display
	// arrangement says where it is in the picture of all displays (layout.go).
	screens := screensOf(ready)
	area := func() image.Rectangle {
		w, h := scr.Size()
		if r, ok := mainRegion(w, h, screens); ok {
			return r
		}
		return image.Rect(0, 0, w, h)
	}

	var once sync.Once
	stop := func() { once.Do(func() { ws.Close(); conn.Close() }) }
	defer stop()
	done := make(chan struct{}, 2)

	// Page to screen sharing.
	go func() {
		defer func() { done <- struct{}{} }()
		in := newInput(scr, area)
		for {
			f, err := readFromPage(ws)
			if err != nil {
				if errors.Is(err, errFromPage) {
					pg.fail(CodeProtocol, err.Error())
				}
				return
			}
			switch f.Type {
			case session.TypeInput:
				in.handle(f.Payload)
			case session.TypeUnlock:
				// Unlock means: type this password into the login window and press Return. The
				// password has to be typable key by key; otherwise nothing is typed (a half typed
				// password must not be submitted).
				pw := string(f.Payload)
				for i := range f.Payload {
					f.Payload[i] = 0
				}
				if !typable(pw) {
					_ = pg.send(session.JSONFrame(session.TypeUnlockResult, map[string]any{"ok": false, "reason": "unsupported_characters"}))
					continue
				}
				// The secure field can retain a partial password after a disconnect.
				// Select it before typing so the new value replaces it.
				err := selectLoginText(scr)
				if err == nil {
					err = scr.Type(pw)
				}
				if err == nil {
					time.Sleep(150 * time.Millisecond)
					err = scr.Tap(rfb.KeyReturn)
				}
				if err != nil {
					// Shown on the page with the automatic login's steps (never the password).
					s.cfg.Logger.Info("mac remote: typing into the login window failed", "err", err)
					_ = pg.send(session.JSONFrame(session.TypeUnlockResult, map[string]any{"ok": false, "reason": "typing_failed"}))
				} else {
					_ = pg.send(session.JSONFrame(session.TypeUnlockResult, map[string]any{"ok": true, "reason": "typed"}))
				}
			}
		}
	}()

	// Screen sharing to page: a picture when something changed, at most every PictureEvery.
	go func() {
		defer func() { done <- struct{}{} }()
		var lastFP uint32
		sent := false
		tick := time.NewTicker(s.cfg.PictureEvery)
		defer tick.Stop()
		changed := scr.Changed()
		dirty := true
		lastChange := time.Now()
		lastRefresh := time.Now()
		var lastNet time.Time
		told := rfb.Progress{Updates: -1}
		// Before the picture itself, so the page knows what it took by the time it shows it.
		tellNet := func() (receiving, ok bool) {
			p, known := progressOf(scr)
			if !known {
				return false, true
			}
			if p.Updates == told.Updates && p.Receiving == told.Receiving && (!p.Receiving || time.Since(lastNet) < loginNetEvery) {
				return p.Receiving, true
			}
			told, lastNet = p, time.Now()
			err := pg.send(session.JSONFrame(TypeLoginNet, loginNet{Bytes: p.Bytes, Updates: p.Updates, Receiving: p.Receiving,
				IdleMS: p.Idle.Milliseconds(), Size: p.Size, TookMS: p.Took.Milliseconds()}))
			return p.Receiving, err == nil
		}
		for {
			select {
			case <-changed:
				dirty = true
				lastChange = time.Now()
			case <-tick.C:
				if err := scr.Err(); err != nil {
					// The password went in: the Mac hangs up the stream, and the desktop follows.
					pg.fail(CodeLoginHandover, "the login window closed")
					return
				}
				receiving, ok := tellNet()
				if !ok {
					return
				}
				if !dirty {
					// macOS Screen Sharing on a waking/VM display often answers the initial
					// request with a black frame and never sends an incremental update once
					// the login window paints. Ask for a full refresh periodically while idle.
					// Never while an update is arriving: over a slow line every request would
					// queue one more full picture behind it.
					if !receiving && time.Since(lastChange) >= 2*time.Second && time.Since(lastRefresh) >= 2*time.Second {
						lastRefresh = time.Now()
						if ref, ok := scr.(interface{ Refresh() error }); ok {
							_ = ref.Refresh()
						}
					}
					continue
				}
				dirty = false
				fp := scr.Fingerprint()
				if sent && fp == lastFP {
					continue
				}
				img := scr.Image()
				a := area()
				if img != nil && a != img.Bounds() && a.In(img.Bounds()) {
					img = img.SubImage(a).(*image.RGBA)
				}
				data, err := encodePicture(img, a.Dx(), a.Dy())
				if err != nil {
					continue
				}
				if pg.send(session.Frame{Type: TypePicture, Payload: data}) != nil {
					return
				}
				lastFP, sent = fp, true
			}
		}
	}()
	<-done
}

func selectLoginText(scr Screen) error {
	command, _ := keysym(55)
	if err := scr.Key(command, true); err != nil {
		return err
	}
	err := scr.Tap('a')
	release := scr.Key(command, false)
	if err != nil {
		return err
	}
	return release
}

// encodePicture scales the picture down so its longest side is at most maxPictureEdge and
// returns u16 width, u16 height of the real screen followed by a JPEG.
func encodePicture(img *image.RGBA, w, h int) ([]byte, error) {
	if img == nil || w <= 0 || h <= 0 || w > 0xffff || h > 0xffff {
		return nil, errors.New("no picture")
	}
	small := scaleDown(img, maxPictureEdge)
	var buf bytes.Buffer
	var hdr [4]byte
	binary.BigEndian.PutUint16(hdr[0:2], uint16(w))
	binary.BigEndian.PutUint16(hdr[2:4], uint16(h))
	buf.Write(hdr[:])
	if err := jpeg.Encode(&buf, small, &jpeg.Options{Quality: 70}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// scaleDown averages blocks of pixels; a picture already small enough is returned as it is.
func scaleDown(src *image.RGBA, maxEdge int) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	long := w
	if h > long {
		long = h
	}
	if long <= maxEdge {
		return src
	}
	// Integer factor, rounded up, keeps every output pixel a plain average of a square block.
	f := (long + maxEdge - 1) / maxEdge
	ow, oh := (w+f-1)/f, (h+f-1)/f
	dst := image.NewRGBA(image.Rect(0, 0, ow, oh))
	for y := 0; y < oh; y++ {
		for x := 0; x < ow; x++ {
			var r, g, bl, n int
			for dy := 0; dy < f; dy++ {
				sy := y*f + dy
				if sy >= h {
					break
				}
				row := src.Pix[sy*src.Stride:]
				for dx := 0; dx < f; dx++ {
					sx := x*f + dx
					if sx >= w {
						break
					}
					p := row[sx*4:]
					r += int(p[0])
					g += int(p[1])
					bl += int(p[2])
					n++
				}
			}
			o := dst.Pix[y*dst.Stride+x*4:]
			o[0], o[1], o[2], o[3] = uint8(r/n), uint8(g/n), uint8(bl/n), 255
		}
	}
	return dst
}
