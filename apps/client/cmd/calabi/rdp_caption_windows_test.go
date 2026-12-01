package main

import (
	"encoding/binary"
	"os"
	"runtime"
	"testing"
)

func TestRDPCaptionCapabilityNegotiation(t *testing.T) {
	p := []byte{2, 2, 1, 0, 0, 0, 0, 0}
	if !rdpCaptionCapabilities(p) {
		t.Fatal("valid capability rejected")
	}
	if _, ok := decodeRDPIMETap(p); ok {
		t.Fatal("old servers must ignore capabilities, not turn them into taps")
	}
	for i := range p {
		q := append([]byte(nil), p...)
		q[i] ^= 0x40
		if rdpCaptionCapabilities(q) {
			t.Fatalf("unexpected capability byte %d accepted", i)
		}
	}
	if rdpCaptionCapabilities(p[:7]) {
		t.Fatal("truncated capability accepted")
	}
}

func TestRDPCaptionSkipsStandardWindowRenderers(t *testing.T) {
	for _, class := range []string{"CabinetWClass", "ExploreWClass", "#32770", "Notepad", "CalabiPasteProgress", ""} {
		if rdpCaptionNeedsProbe(class) {
			t.Fatalf("non-client hit scan must not run for %q", class)
		}
	}
	if !rdpCaptionNeedsProbe("Chrome_WidgetWin_1") {
		t.Fatal("Chromium compatibility was disabled")
	}
}

func TestRDPCaptionPacketPreservesIME(t *testing.T) {
	base := encodeRDPIMEEvent(rdpFocusSnapshot{Editing: true, HasBounds: true, Left: 10, Right: 100}, 7, 9)
	layout := rdpCaptionLayout{Width: 1280, Height: 720, Minimize: [4]uint16{1140, 1, 1187, 36}, Close: [4]uint16{1235, 1, 1279, 36}}
	p := encodeRDPCaptionPacket(base, layout)
	if len(p) != 40 || p[0] != 3 {
		t.Fatal("invalid caption packet header")
	}
	for i := 1; i < 20; i++ {
		if p[i] != base[i] {
			t.Fatalf("IME byte %d changed", i)
		}
	}
	want := []uint16{1280, 720, 1140, 1, 1187, 36, 1235, 1, 1279, 36}
	for i, v := range want {
		if got := binary.BigEndian.Uint16(p[20+i*2:]); got != v {
			t.Fatalf("field %d=%d want %d", i, got, v)
		}
	}
}

func TestRDPCaptionLiveProbe(t *testing.T) {
	if os.Getenv("CALABI_RDP_CAPTION_PROBE") != "1" {
		t.Skip("explicit read-only live desktop probe")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	prev, _, _ := rdpIMESetThreadDpiCtx.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2
	if prev != 0 {
		defer rdpIMESetThreadDpiCtx.Call(prev)
	}
	layout := queryRDPCaptionLayout()
	t.Logf("read-only caption geometry: %+v", layout)
	if layout.Width == 0 || layout.Height == 0 {
		t.Fatal("no live RDP desktop dimensions")
	}
	if layout.Minimize[2] == 0 || layout.Close[2] == 0 {
		t.Fatal("caption bounds not discovered; keep native touch until resolved")
	}
}
