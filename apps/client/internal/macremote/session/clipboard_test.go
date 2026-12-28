package session

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Clipboard text: the Mac says it takes it, text reaches the capture
// process and the controller unchanged, anything that is not UTF-8 is dropped, nothing is logged.
func TestClipboardTextBothWays(t *testing.T) {
	e := newEnv(t)
	e.run()
	e.enable()
	c := e.dial()
	c.hello()
	var ready struct {
		Clipboard bool `json:"clipboard"`
	}
	if json.Unmarshal(c.next(TypeReady).Payload, &ready) != nil || !ready.Clipboard {
		t.Fatal("ready does not say the Mac takes clipboard text")
	}
	waitFor(t, "active", func() bool { return e.m.Status().State == "active" })
	link := e.capture.last()

	c.send(Frame{Type: TypeClipboard, Payload: []byte{0xff, 0xfe}})
	text := []byte("复制的文字\r\nsecond line")
	c.send(Frame{Type: TypeClipboard, Payload: text})
	waitFor(t, "clipboard forwarded", func() bool { return len(link.sentOfType(TypeClipboard)) >= 1 })
	time.Sleep(50 * time.Millisecond)
	if got := link.sentOfType(TypeClipboard); len(got) != 1 || !bytes.Equal(got[0].Payload, text) {
		t.Fatalf("clipboard to the Mac: %v", got)
	}

	link.frames <- Frame{Type: TypeCaptureClipboard, Payload: []byte{0xc3}}
	mac := []byte("copied on the Mac")
	link.frames <- Frame{Type: TypeCaptureClipboard, Payload: mac}
	if f := c.next(TypeCaptureClipboard); !bytes.Equal(f.Payload, mac) {
		t.Fatalf("clipboard from the Mac: %q", f.Payload)
	}
	if strings.Contains(e.logs.String(), "复制的文字") || strings.Contains(e.logs.String(), "copied on the Mac") {
		t.Fatal("clipboard text is in the log")
	}
	if e.m.Status().State != "active" {
		t.Fatal("clipboard text ended the session")
	}
}

func TestClipboardLimits(t *testing.T) {
	if controllerLimit(TypeClipboard) != ClipboardLimit || captureLimit(TypeCaptureClipboard) != ClipboardLimit {
		t.Fatal("clipboard limits")
	}
	if controllerLimit(TypeCaptureClipboard) != -1 || captureLimit(TypeClipboard) != -1 {
		t.Fatal("a side may send the other side's clipboard frame")
	}
}
