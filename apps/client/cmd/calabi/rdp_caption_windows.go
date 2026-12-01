package main

import (
	"encoding/binary"
	"time"
	"unsafe"
)

const rdpCaptionPacketSize = 40

func rdpCaptionNeedsProbe(class string) bool { return isChromiumWindowClass(class) }

// Read-only metadata. The client remains responsible for its normal RDP input;
// the UIAccess focus monitor never invokes a window button on the user's behalf.
type rdpCaptionLayout struct {
	Width, Height   uint16
	Minimize, Close [4]uint16
}

func encodeRDPCaptionPacket(base [rdpIMEPacketSize]byte, layout rdpCaptionLayout) []byte {
	p := make([]byte, rdpCaptionPacketSize)
	copy(p, base[:])
	p[0] = 3
	values := []uint16{layout.Width, layout.Height}
	values = append(values, layout.Minimize[:]...)
	values = append(values, layout.Close[:]...)
	for i, value := range values {
		binary.BigEndian.PutUint16(p[20+i*2:], value)
	}
	return p
}

func rdpCaptionCapabilities(p []byte) bool {
	return len(p) == 8 && p[0] == 2 && p[1] == 2 && p[2] == 1 &&
		p[3] == 0 && p[4] == 0 && p[5] == 0 && p[6] == 0 && p[7] == 0
}

type rdpCaptionProbe struct {
	at     time.Time
	layout rdpCaptionLayout
	hwnd   uintptr
	frame  win32Rect
	screen [4]int32
}

func (p *rdpCaptionProbe) query() rdpCaptionLayout {
	hwnd, _, _ := rdpIMEGetForegroundWnd.Call()
	var frame win32Rect
	rdpIMEGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&frame)))
	vx, vy, vw, vh := virtualScreenRect()
	screen := [4]int32{vx, vy, vw, vh}
	if hwnd == p.hwnd && frame == p.frame && screen == p.screen && time.Since(p.at) < 400*time.Millisecond {
		return p.layout
	}
	p.hwnd = hwnd
	p.frame = frame
	p.screen = screen
	p.at = time.Now()
	p.layout = queryRDPCaptionLayout()
	return p.layout
}

func queryRDPCaptionLayout() rdpCaptionLayout {
	vx, vy, vw, vh := virtualScreenRect()
	if vw < 200 || vh < 200 || vw > 8192 || vh > 8192 {
		return rdpCaptionLayout{}
	}
	result := rdpCaptionLayout{Width: uint16(vw), Height: uint16(vh)}
	hwnd, _, _ := rdpIMEGetForegroundWnd.Call()
	if hwnd == 0 {
		return result
	}
	// Standard Windows captions already accept native touch. WM_NCHITTEST is
	// observable by their non-client renderer; scanning Explorer makes it flash.
	if !rdpCaptionNeedsProbe(windowClassName(hwnd)) {
		return result
	}
	var frame win32Rect
	if ok, _, _ := rdpIMEGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&frame))); ok == 0 {
		return result
	}
	// Custom Chromium frames may return placeholder TITLEBARINFOEX rectangles.
	// Query actual non-client hit codes instead of trusting those placeholders.
	deadline := time.Now().Add(35 * time.Millisecond)
	hit := func(x, y int32) int32 {
		if time.Now().After(deadline) {
			return 0
		}
		var code uintptr
		packed := uintptr(uint32(uint16(x)) | uint32(uint16(y))<<16)
		ok, _, _ := rdpIMESendMsgTimeoutW.Call(hwnd, 0x84, 0, packed, smtoAbortIfHung, 10, uintptr(unsafe.Pointer(&code)))
		if ok == 0 {
			return 0
		}
		return int32(code)
	}
	right := min(frame.Right, vx+vw) - 1
	left := max(frame.Left, vx, right-640)
	top := max(frame.Top, vy)
	// Probe several rows: maximized and restored frames use different top borders.
	for _, y := range []int32{top + 16, top + 28, top + 40} {
		if y >= min(frame.Bottom, vy+vh) {
			continue
		}
		for x := right; x >= left; x -= 8 {
			if time.Now().After(deadline) {
				return result
			}
			code := hit(x, y)
			if code != 8 && code != 20 {
				continue
			}
			dest := &result.Minimize
			if code == 20 {
				dest = &result.Close
			}
			if dest[2] != 0 {
				continue
			}
			l, r, t, b := x, x, y, y
			for l > left && x-l < 200 && hit(l-1, y) == code {
				l--
			}
			for r < right && r-x < 200 && hit(r+1, y) == code {
				r++
			}
			for t > top && y-t < 100 && hit(x, t-1) == code {
				t--
			}
			for b < min(frame.Bottom, vy+vh)-1 && b-y < 100 && hit(x, b+1) == code {
				b++
			}
			if time.Now().After(deadline) {
				return result
			}
			// Use an inset rectangle and validate its corners so adjacent client area
			// or rounded borders cannot become a mouse-only hotspot.
			l++
			r--
			t++
			b--
			if l >= r || t >= b || hit(l, t) != code || hit(r, t) != code || hit(l, b) != code || hit(r, b) != code {
				continue
			}
			*dest = [4]uint16{uint16(l - vx), uint16(t - vy), uint16(r - vx + 1), uint16(b - vy + 1)}
			if result.Minimize[2] != 0 && result.Close[2] != 0 {
				return result
			}
		}
	}
	return result
}
