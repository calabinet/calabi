package main

import (
	"encoding/binary"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestRDPIMEFocusHandlerCOMABI(t *testing.T) {
	handler := initRDPIMEFocusHandler()
	before := handler.refs.Load()
	var result unsafe.Pointer
	hr, _, _ := syscall.SyscallN(rdpIMEFocusHandlerVtbl[0], uintptr(unsafe.Pointer(handler)),
		uintptr(unsafe.Pointer(&iidIUnknown)), uintptr(unsafe.Pointer(&result)))
	if int32(hr) < 0 || result != unsafe.Pointer(handler) || handler.refs.Load() != before+1 {
		t.Fatalf("QueryInterface callback failed: hr=%x result=%p refs=%d", hr, result, handler.refs.Load())
	}
	syscall.SyscallN(rdpIMEFocusHandlerVtbl[2], uintptr(result))
	if handler.refs.Load() != before {
		t.Fatal("Release callback did not restore reference count")
	}
	hr, _, _ = syscall.SyscallN(rdpIMEFocusHandlerVtbl[0], uintptr(unsafe.Pointer(handler)),
		uintptr(unsafe.Pointer(&iidIUnknown)), 0)
	if uint32(hr) != 0x80004003 {
		t.Fatalf("nil output pointer returned %x, want E_POINTER", hr)
	}
}

func TestRDPIMEMappedViewRoundTrip(t *testing.T) {
	h, err := windows.CreateFileMapping(windows.InvalidHandle, nil, windows.PAGE_READWRITE, 0, rdpIMEDiagShmSize, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	writer, err := windows.MapViewOfFile(h, windows.FILE_MAP_WRITE, 0, 0, rdpIMEDiagShmSize)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.UnmapViewOfFile(writer)
	reader, err := windows.MapViewOfFile(h, windows.FILE_MAP_READ, 0, 0, rdpIMEDiagShmSize)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.UnmapViewOfFile(reader)
	buf := rdpIMEMappedViewBytes(writer)
	binary.LittleEndian.PutUint32(buf[:4], rdpIMEDiagShmMagic)
	buf[len(buf)-1] = 0x5a
	runtime.GC()
	read := rdpIMEMappedViewBytes(reader)
	if binary.LittleEndian.Uint32(read[:4]) != rdpIMEDiagShmMagic || read[len(read)-1] != 0x5a {
		t.Fatal("OS-owned shared mapping did not preserve first and last bytes across views")
	}
}

func TestClassifyRDPEditFocus(t *testing.T) {
	cases := []struct {
		name             string
		ctrlType         int32
		enabled          bool
		isPassword       bool
		hasValue         bool
		isReadOnly       bool
		hasTextEdit      bool
		hasCaret         bool
		uiaCaretActive   bool
		uiaCaretReadOnly bool
		hasUIACaretRO    bool
		ariaRole         string
		wantEditing      bool
		wantPassword     bool
	}{
		{"edit_normal", uiaControlTypeEdit, true, false, true, false, false, false, false, false, false, "", true, false},
		{"edit_password", uiaControlTypeEdit, true, true, true, false, false, false, false, false, false, "", true, true},
		{"edit_readonly", uiaControlTypeEdit, true, false, true, true, false, true, false, false, false, "", false, false},
		{"edit_disabled", uiaControlTypeEdit, false, false, true, false, false, true, false, false, false, "", false, false},
		{"document_browser_readonly", uiaControlTypeDocument, true, false, true, true, false, false, false, false, false, "", false, false},
		{"document_browser_caret_browsing_ro", uiaControlTypeDocument, true, false, false, false, false, false, true, true, true, "", false, false},
		{"document_notepad_editable", uiaControlTypeDocument, true, false, false, false, true, true, false, false, false, "", true, false},
		{"document_contenteditable", uiaControlTypeDocument, true, false, true, false, false, false, false, false, false, "", true, false},
		{"electron_group_text2_caret_editable", uiaControlTypeGroup, true, false, false, false, false, false, true, false, true, "", true, false},
		{"electron_group_textedit_pattern", uiaControlTypeGroup, true, false, false, false, true, false, false, false, false, "", true, false},
		{"electron_custom_aria_textbox", uiaControlTypeCustom, true, false, false, false, false, false, false, false, false, "textbox", true, false},
		{"electron_custom_aria_searchbox", uiaControlTypeCustom, true, false, false, false, false, false, false, false, false, "searchbox", true, false},
		{"electron_group_plain_not_editable", uiaControlTypeGroup, true, false, false, false, false, false, false, false, false, "", false, false},
		{"combobox_editable_caret", uiaControlTypeComboBox, true, false, false, false, false, true, false, false, false, "", true, false},
		{"pane_terminal_caret", uiaControlTypePane, true, false, false, false, false, true, false, false, false, "", true, false},
		{"pane_desktop_no_caret", uiaControlTypePane, true, false, false, false, false, false, false, false, false, "", false, false},
		{"button_not_editable", 50000, true, false, false, false, false, true, false, false, false, "", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotEdit, gotPass := classifyRDPEditFocus(
				tc.ctrlType, tc.enabled, tc.isPassword, tc.hasValue, tc.isReadOnly, tc.hasTextEdit, tc.hasCaret,
				tc.uiaCaretActive, tc.uiaCaretReadOnly, tc.hasUIACaretRO, tc.ariaRole,
			)
			if gotEdit != tc.wantEditing || gotPass != tc.wantPassword {
				t.Fatalf("got (%v, %v), want (%v, %v)", gotEdit, gotPass, tc.wantEditing, tc.wantPassword)
			}
		})
	}
}

func TestIsChromiumWindowClass(t *testing.T) {
	if !isChromiumWindowClass("Chrome_WidgetWin_1") || !isChromiumWindowClass("Chrome_RenderWidgetHostHWND") {
		t.Fatal("expected Chromium classes to match")
	}
	if isChromiumWindowClass("Notepad") || isChromiumWindowClass("") {
		t.Fatal("unexpected non-Chromium match")
	}
}

func TestRDPIMETrackerTransitionsAndGeometry(t *testing.T) {
	var tr rdpIMETracker

	// Initial non-editing sync.
	pkt, ok := tr.Step(rdpFocusSnapshot{Editing: false})
	if !ok || pkt[0] != rdpIMEVersion || pkt[1] != 0 || pkt[2] != 0 || binary.BigEndian.Uint32(pkt[4:8]) != 0 {
		t.Fatalf("unexpected initial packet: ok=%v pkt=%x", ok, pkt)
	}
	// Steady non-editing does not re-emit.
	if _, ok := tr.Step(rdpFocusSnapshot{Editing: false}); ok {
		t.Fatal("steady non-editing should not emit")
	}
	// Enter input A with caret + bounds.
	snapA := rdpFocusSnapshot{
		Editing: true, FocusKey: "100|r:[1,2]",
		HasCaret: true, CaretX: 10000, CaretY: 20000,
		HasBounds: true, Left: 8000, Top: 18000, Right: 40000, Bottom: 24000,
	}
	pkt, ok = tr.Step(snapA)
	wantFlags := rdpIMEFlagFocused | rdpIMEFlagHasCaret | rdpIMEFlagHasBounds
	if !ok || pkt[1] != 1 || pkt[2] != wantFlags || binary.BigEndian.Uint32(pkt[4:8]) != 1 {
		t.Fatalf("unexpected enter packet: ok=%v pkt=%x", ok, pkt)
	}
	if binary.BigEndian.Uint16(pkt[8:10]) != 10000 || binary.BigEndian.Uint16(pkt[10:12]) != 20000 ||
		binary.BigEndian.Uint16(pkt[12:14]) != 8000 || binary.BigEndian.Uint16(pkt[18:20]) != 24000 {
		t.Fatalf("unexpected encoded geometry: %x", pkt[8:20])
	}
	// Small caret jitter stays silent.
	snapASmall := snapA
	snapASmall.CaretX += 300
	if _, ok := tr.Step(snapASmall); ok {
		t.Fatal("small caret move below threshold should not re-emit")
	}
	// Large caret movement within same input emits geometry update with SAME seq.
	snapAMoved := snapA
	snapAMoved.CaretY += 4000
	pkt, ok = tr.Step(snapAMoved)
	if !ok || binary.BigEndian.Uint32(pkt[4:8]) != 1 || binary.BigEndian.Uint16(pkt[10:12]) != 24000 {
		t.Fatalf("large caret move should keep seq=1 and update Y: ok=%v pkt=%x", ok, pkt)
	}
	// Pointer entering focused input emits immediately with SAME seq and PointerInInput flag.
	snapAPointer := snapAMoved
	snapAPointer.PointerInInput = true
	pkt, ok = tr.Step(snapAPointer)
	if !ok || binary.BigEndian.Uint32(pkt[4:8]) != 1 || (pkt[2]&rdpIMEFlagPointerInInput) == 0 {
		t.Fatalf("pointer enter should keep seq=1 and set PointerInInput flag: ok=%v pkt=%x", ok, pkt)
	}
	// Re-tapping an already-focused input with tapAck forces emission echoing tapAck.
	pkt, ok = tr.StepWithAck(snapAPointer, 7)
	if !ok || pkt[3] != 7 || binary.BigEndian.Uint32(pkt[4:8]) != 1 || (pkt[2]&rdpIMEFlagPointerInInput) == 0 {
		t.Fatalf("tapAck should force emission with byte[3]=7: ok=%v pkt=%x", ok, pkt)
	}
	// Switch directly to password input B bumps seq & sets password flag.
	pkt, ok = tr.Step(rdpFocusSnapshot{Editing: true, Password: true, FocusKey: "200|r:[1,3]"})
	if !ok || pkt[1] != 1 || pkt[2] != (rdpIMEFlagFocused|rdpIMEFlagPassword) || binary.BigEndian.Uint32(pkt[4:8]) != 2 {
		t.Fatalf("unexpected switch packet: ok=%v pkt=%x", ok, pkt)
	}
	// Leave input B.
	pkt, ok = tr.Step(rdpFocusSnapshot{Editing: false})
	if !ok || pkt[1] != 0 || pkt[2] != 0 || binary.BigEndian.Uint32(pkt[4:8]) != 3 {
		t.Fatalf("unexpected leave packet: ok=%v pkt=%x", ok, pkt)
	}
}

func TestClassifySecureDesktop(t *testing.T) {
	if classifySecureDesktop(true, nil, "Default", false) {
		t.Fatal("Default desktop without consent.exe should not be secure desktop")
	}
	if !classifySecureDesktop(true, nil, "Winlogon", false) {
		t.Fatal("Winlogon desktop must be detected as secure desktop")
	}
	if !classifySecureDesktop(false, windows.ERROR_ACCESS_DENIED, "", false) {
		t.Fatal("ERROR_ACCESS_DENIED from OpenInputDesktop must be detected as secure desktop")
	}
	if classifySecureDesktop(false, windows.ERROR_INVALID_FUNCTION, "", false) {
		t.Fatal("unrelated OpenInputDesktop error must not false-positive")
	}
	if classifySecureDesktop(true, nil, "", false) {
		t.Fatal("empty desktop name must not false-positive")
	}
	if !classifySecureDesktop(true, nil, "Default", true) {
		t.Fatal("active consent.exe on Default desktop must trigger secure desktop fallback")
	}
}

func TestRDPIMETrackerSecureDesktopTransitions(t *testing.T) {
	var tr rdpIMETracker
	if _, ok := tr.Step(rdpFocusSnapshot{}); !ok {
		t.Fatal("expected initial packet")
	}
	// Non-editing -> SecureDesktop emits immediately with editing=0 and SecureDesktop flag.
	pkt, ok := tr.Step(rdpFocusSnapshot{SecureDesktop: true})
	if !ok || pkt[1] != 0 || pkt[2] != rdpIMEFlagSecureDesktop {
		t.Fatalf("expected secure desktop flag on non-editing packet: ok=%v pkt=%x", ok, pkt)
	}
	// Steady SecureDesktop stays silent.
	if _, ok := tr.Step(rdpFocusSnapshot{SecureDesktop: true}); ok {
		t.Fatal("steady secure desktop should not re-emit")
	}
	// v3 caption wrapper preserves SecureDesktop flag.
	v3 := encodeRDPCaptionPacket(pkt, rdpCaptionLayout{})
	if len(v3) != rdpCaptionPacketSize || v3[0] != 3 || v3[1] != 0 || v3[2] != rdpIMEFlagSecureDesktop {
		t.Fatalf("expected v3 packet to preserve secure desktop flag: %x", v3[:8])
	}
	// Leaving SecureDesktop clears flag immediately.
	pkt, ok = tr.Step(rdpFocusSnapshot{SecureDesktop: false})
	if !ok || pkt[1] != 0 || pkt[2] != 0 {
		t.Fatalf("expected clear secure desktop packet: ok=%v pkt=%x", ok, pkt)
	}
	// Editing -> SecureDesktop drops editing, bumps seq, and sets SecureDesktop flag.
	pkt, ok = tr.Step(rdpFocusSnapshot{Editing: true, FocusKey: "100|edit"})
	if !ok || pkt[1] != 1 {
		t.Fatalf("expected editing packet: ok=%v pkt=%x", ok, pkt)
	}
	seqBefore := binary.BigEndian.Uint32(pkt[4:8])
	pkt, ok = tr.Step(rdpFocusSnapshot{Editing: false, SecureDesktop: true})
	if !ok || pkt[1] != 0 || pkt[2] != rdpIMEFlagSecureDesktop || binary.BigEndian.Uint32(pkt[4:8]) != seqBefore+1 {
		t.Fatalf("expected editing->secure desktop transition: ok=%v pkt=%x", ok, pkt)
	}
}

func TestDecodeRDPIMETapAndDenormalize(t *testing.T) {
	raw := []byte{rdpIMEVersion, rdpIMETapPacketKind, 0x00, 0x2A, 0x80, 0x00, 0xFF, 0xFF}
	req, ok := decodeRDPIMETap(raw)
	if !ok || req.TapID != 42 || req.NormX != 0x8000 || req.NormY != 0xFFFF {
		t.Fatalf("unexpected decoded tap: ok=%v req=%+v", ok, req)
	}
	pt, ok := denormalizeScreenPoint(req.NormX, req.NormY, 0, 0, 1920, 1080)
	if !ok || pt.X < 958 || pt.X > 961 || pt.Y != 1079 {
		t.Fatalf("unexpected denormalized point: ok=%v pt=%+v", ok, pt)
	}
	if _, ok := decodeRDPIMETap([]byte{1, 1, 0, 1, 0, 0, 0, 0}); ok {
		t.Fatal("expected invalid version tap packet to be rejected")
	}
}

func TestPopulateGeometryFiltersStaleCaret(t *testing.T) {
	var snap rdpFocusSnapshot
	// Stale caret at (0, 0) while UIA box is at bottom-right (1000, 800, 1800, 900).
	populateGeometry(&snap, true, win32Point{X: 0, Y: 0}, true, win32Rect{Left: 1000, Top: 800, Right: 1800, Bottom: 900}, 0, 0, 1920, 1080)
	if !snap.HasBounds || snap.HasCaret {
		t.Fatalf("expected bounds kept and out-of-box caret ignored, got %+v", snap)
	}

	var snap2 rdpFocusSnapshot
	populateGeometry(&snap2, true, win32Point{X: 1100, Y: 850}, true, win32Rect{Left: 1000, Top: 800, Right: 1800, Bottom: 900}, 0, 0, 1920, 1080)
	if !snap2.HasBounds || !snap2.HasCaret || snap2.CaretX == 0 || snap2.CaretY == 0 {
		t.Fatalf("expected both bounds and in-box caret populated, got %+v", snap2)
	}
}

func TestUIAFocusProbeSmoke(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	probe := newUIAFocusProbe()
	defer probe.Close()
	if probe.uia == nil {
		t.Skip("CUIAutomation unavailable in this test environment")
	}
	snap := probe.Query()
	t.Logf("live focus snapshot: editing=%v password=%v key=%q hasCaret=%v(%d,%d) hasBounds=%v(%d,%d,%d,%d) uiaListening=%v handler=%v",
		snap.Editing, snap.Password, snap.FocusKey,
		snap.HasCaret, snap.CaretX, snap.CaretY,
		snap.HasBounds, snap.Left, snap.Top, snap.Right, snap.Bottom,
		uiaClientsAreListening(), probe.focusHandler != nil)
	if probe.focusHandler == nil {
		t.Fatal("expected IUIAutomationFocusChangedEventHandler registration to succeed")
	}
	if !uiaClientsAreListening() {
		t.Fatal("expected UiaClientsAreListening() to be true while focus handler is registered")
	}
}

func TestRDPIMEProcessInfoAndSharedDiagRoundtrip(t *testing.T) {
	uiAccess, rid := currentProcessUIAccessAndIntegrity()
	t.Logf("current process uiAccess=%v integrityRID=0x%x", uiAccess, rid)
	if rid == 0 {
		t.Fatal("expected non-zero Windows integrity RID")
	}
}
