package main

import "testing"

func TestRDPIMEFileLabelCannotOverrideFocusedListItem(t *testing.T) {
	// Captured taps 22/25/26: Explorer focus=ListItem(50007), hit=Edit(50004),
	// no active caret. The provider advertises rename support on the file label.
	const listItem int32 = 50007
	editing, _ := classifyRDPEditFocus(listItem, true, false, true, false, false, false, false, false, false, "")
	if editing {
		t.Fatal("selected file item classified as active editor")
	}
	if rdpTapFallbackAllowed("CabinetWClass", listItem) {
		t.Fatal("Explorer file label allowed to override actual ListItem focus")
	}
	if rdpTapFallbackAllowed("Chrome_WidgetWin_1", listItem) {
		t.Fatal("Chromium file selection allowed to override actual ListItem focus")
	}
}

func TestRDPIMEFallbackIsLimitedToChromiumContainers(t *testing.T) {
	for _, ctrl := range []int32{uiaControlTypeWindow, uiaControlTypePane, uiaControlTypeCustom, uiaControlTypeGroup, uiaControlTypeDocument} {
		if !rdpTapFallbackAllowed("Chrome_WidgetWin_1", ctrl) {
			t.Fatalf("Chromium container workaround lost: %d", ctrl)
		}
		if rdpTapFallbackAllowed("CabinetWClass", ctrl) {
			t.Fatalf("native shell container used Chromium workaround: %d", ctrl)
		}
	}
	for _, ctrl := range []int32{50007, 50008, 50024, 50029, uiaControlTypeText, uiaControlTypeEdit} {
		if rdpTapFallbackAllowed("Chrome_WidgetWin_1", ctrl) {
			t.Fatalf("non-container fallback accepted: %d", ctrl)
		}
	}
}

func TestRDPIMEFocusedRenameAddressAndSearchRemainEditable(t *testing.T) {
	for _, field := range []struct {
		name  string
		ctrl  int32
		value bool
	}{
		{"rename", uiaControlTypeEdit, true}, {"address", uiaControlTypeComboBox, true}, {"search", uiaControlTypeEdit, true},
	} {
		t.Run(field.name, func(t *testing.T) {
			editing, _ := classifyRDPEditFocus(field.ctrl, true, false, field.value, false, false, true, false, false, false, "")
			if !editing {
				t.Fatal("genuinely focused Windows editor was disabled")
			}
		})
	}
}

func TestRDPIMEExplorerNativeRenameRequiresActualCaretAndHit(t *testing.T) {
	rc := win32Rect{Left: 317, Top: 126, Right: 553, Bottom: 148}
	pt := win32Point{X: 426, Y: 144} // Captured tap 23: native Edit + active caret.
	if !rdpNativeEditTapAllowed("Edit", true, 10, 10, rc, pt) {
		t.Fatal("genuine Explorer rename was blocked")
	}
	if !rdpNativeEditFocused("Edit", true, 10, 10) {
		t.Fatal("native rename focus lost after tap verification expires")
	}
	for _, sample := range []struct {
		class              string
		caret              bool
		focus, caretWindow uintptr
		point              win32Point
	}{
		{"DirectUIHWND", false, 10, 0, pt},
		{"Edit", false, 10, 10, pt},
		{"Edit", true, 10, 20, pt},
		{"Edit", true, 10, 10, win32Point{X: 578, Y: 455}},
	} {
		if rdpNativeEditTapAllowed(sample.class, sample.caret, sample.focus, sample.caretWindow, rc, sample.point) {
			t.Fatalf("filename selection mistaken for rename: %+v", sample)
		}
	}
}
