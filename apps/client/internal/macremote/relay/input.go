package relay

import (
	"encoding/binary"
	"image"
)

// input turns the Mac protocol's input events (tools/mac-remote-agent/Logic/CaptureLogic.swift,
// parseInput) into screen sharing events for the login window mode.
type input struct {
	scr     Screen
	area    func() image.Rectangle // the part of the screen sharing picture the page shows
	buttons byte                   // RFB button mask
	x, y    int
}

// newInput maps the page's positions onto the whole picture, or onto area when it is given.
func newInput(scr Screen, area func() image.Rectangle) *input {
	if area == nil {
		area = func() image.Rectangle { w, h := scr.Size(); return image.Rect(0, 0, w, h) }
	}
	return &input{scr: scr, area: area}
}

// handle applies one input payload; a malformed or unsupported one is ignored.
func (in *input) handle(p []byte) {
	if len(p) == 0 {
		return
	}
	a := in.area()
	at := func(x, y uint16) (int, int) { return a.Min.X + scale(x, a.Dx()), a.Min.Y + scale(y, a.Dy()) }
	switch p[0] {
	case 1: // move: display u32, x u16, y u16 (0..65535 of the display)
		if len(p) != 9 {
			return
		}
		in.x, in.y = at(binary.BigEndian.Uint16(p[5:7]), binary.BigEndian.Uint16(p[7:9]))
		_ = in.scr.Pointer(in.buttons, in.x, in.y)
	case 2: // button: display, x, y, button (0 left, 1 right, 2 middle), down, clicks
		if len(p) != 12 || p[9] > 2 || p[10] > 1 {
			return
		}
		in.x, in.y = at(binary.BigEndian.Uint16(p[5:7]), binary.BigEndian.Uint16(p[7:9]))
		bit := [3]byte{1, 4, 2}[p[9]] // RFB: bit 0 left, bit 1 middle, bit 2 right
		if p[10] == 1 {
			in.buttons |= bit
		} else {
			in.buttons &^= bit
		}
		_ = in.scr.Pointer(in.buttons, in.x, in.y)
	case 3: // scroll: dx i32, dy i32, pixels flag; a positive dy scrolls up
		if len(p) != 10 {
			return
		}
		dy := int32(binary.BigEndian.Uint32(p[5:9]))
		if dy == 0 {
			return
		}
		wheel := byte(8) // RFB button 4: up
		if dy < 0 {
			wheel = 16 // button 5: down
		}
		_ = in.scr.Pointer(in.buttons|wheel, in.x, in.y)
		_ = in.scr.Pointer(in.buttons, in.x, in.y)
	case 4: // key: code u16 (macOS virtual key), down, modifier flags u64
		if len(p) != 12 || p[3] > 1 {
			return
		}
		if sym, ok := keysym(binary.BigEndian.Uint16(p[1:3])); ok {
			_ = in.scr.Key(sym, p[3] == 1)
		}
	case 5: // text, UTF-8; the screen sharing client types printable ASCII only
		if len(p) > 1 {
			_ = in.scr.Type(string(p[1:]))
		}
	}
}

func scale(v uint16, size int) int {
	if size <= 1 {
		return 0
	}
	return int(uint64(v) * uint64(size-1) / 65535)
}

// keysym maps a macOS virtual key code (the ANSI layout) to an X11 key symbol.
func keysym(code uint16) (uint32, bool) {
	s, ok := keysyms[code]
	return s, ok
}

var keysyms = map[uint16]uint32{
	0: 'a', 1: 's', 2: 'd', 3: 'f', 4: 'h', 5: 'g', 6: 'z', 7: 'x', 8: 'c', 9: 'v', 11: 'b',
	12: 'q', 13: 'w', 14: 'e', 15: 'r', 16: 'y', 17: 't',
	18: '1', 19: '2', 20: '3', 21: '4', 22: '6', 23: '5', 24: '=', 25: '9', 26: '7', 27: '-',
	28: '8', 29: '0', 30: ']', 31: 'o', 32: 'u', 33: '[', 34: 'i', 35: 'p',
	36: 0xff0d, // Return
	37: 'l', 38: 'j', 39: '\'', 40: 'k', 41: ';', 42: '\\', 43: ',', 44: '/', 45: 'n', 46: 'm', 47: '.',
	48: 0xff09, // Tab
	49: ' ',
	50: '`',
	51: 0xff08,                                                                         // BackSpace
	53: 0xff1b,                                                                         // Escape
	54: 0xffec,                                                                         // Super_R (right Command)
	55: 0xffeb,                                                                         // Super_L (left Command)
	56: 0xffe1,                                                                         // Shift_L
	57: 0xffe5,                                                                         // Caps_Lock
	58: 0xffe9,                                                                         // Alt_L (Option)
	59: 0xffe3,                                                                         // Control_L
	60: 0xffe2,                                                                         // Shift_R
	61: 0xffea,                                                                         // Alt_R
	62: 0xffe4,                                                                         // Control_R
	65: 0xffae, 67: 0xffaa, 69: 0xffab, 75: 0xffaf, 76: 0xff8d, 78: 0xffad, 81: 0xffbd, // keypad. * + / Enter - =
	82: 0xffb0, 83: 0xffb1, 84: 0xffb2, 85: 0xffb3, 86: 0xffb4, 87: 0xffb5, 88: 0xffb6, 89: 0xffb7, 91: 0xffb8, 92: 0xffb9,
	96: 0xffc2, 97: 0xffc3, 98: 0xffc4, 99: 0xffc0, 100: 0xffc5, 101: 0xffc6, 103: 0xffc8, 109: 0xffc7, 111: 0xffc9, // F11 F10 F12
	115: 0xff50, // Home
	116: 0xff55, // Page_Up
	117: 0xffff, // Delete
	118: 0xffc1,
	119: 0xff57, // End
	120: 0xffbf,
	121: 0xff56, // Page_Down
	122: 0xffbe,
	123: 0xff51, 124: 0xff53, 125: 0xff54, 126: 0xff52, // Left Right Down Up
}
