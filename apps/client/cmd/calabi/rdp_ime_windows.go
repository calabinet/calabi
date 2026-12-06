package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	rdpIMEChannelName    = "calime"
	rdpIMEVersion        = 2
	rdpIMEPacketSize     = 20
	rdpIMETapPacketSize  = 8
	rdpIMETapPacketKind  = 1
	rdpIMETapSettleLimit = 450 * time.Millisecond

	rdpIMEFlagFocused        byte = 1 << 0
	rdpIMEFlagPassword       byte = 1 << 1
	rdpIMEFlagHasCaret       byte = 1 << 2
	rdpIMEFlagHasBounds      byte = 1 << 3
	rdpIMEFlagPointerInInput byte = 1 << 4
	rdpIMEFlagSecureDesktop  byte = 1 << 5

	desktopReadObjects = 0x0001
	uoiName            = 2

	rdpIMEGeomStep = 1024

	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCXVirtualScreen = 78
	smCYVirtualScreen = 79

	wmGetObject     = 0x003D
	wmIMEControl    = 0x0283
	imcGetConvMode  = 0x0001
	imcGetOpenStat  = 0x0005
	smtoAbortIfHung = 0x0002
	idcIBeam        = 32513

	uiaPatternText2 int32 = 10024

	uiaControlTypeComboBox int32 = 50003
	uiaControlTypeEdit     int32 = 50004
	uiaControlTypeText     int32 = 50020
	uiaControlTypeCustom   int32 = 50025
	uiaControlTypeGroup    int32 = 50026
	uiaControlTypeDocument int32 = 50030
	uiaControlTypeWindow   int32 = 50032
	uiaControlTypePane     int32 = 50033

	uiaPropControlType                int32 = 30003
	uiaPropIsEnabled                  int32 = 30010
	uiaPropIsPassword                 int32 = 30019
	uiaPropIsValuePatternAvailable    int32 = 30043
	uiaPropValueIsReadOnly            int32 = 30046
	uiaPropAriaRole                   int32 = 30101
	uiaPropIsTextPattern2Available    int32 = 30119
	uiaPropIsTextEditPatternAvailable int32 = 30149

	uiaAttrIsReadOnly int32 = 40015

	vtI4   uint16 = 3
	vtBstr uint16 = 8
	vtDisp uint16 = 9
	vtBool uint16 = 11
)

var (
	rdpIMEUser32           = windows.NewLazySystemDLL("user32.dll")
	rdpIMEGetGUIThreadInfo = rdpIMEUser32.NewProc("GetGUIThreadInfo")
	rdpIMEGetForegroundWnd = rdpIMEUser32.NewProc("GetForegroundWindow")
	rdpIMEClientToScreen   = rdpIMEUser32.NewProc("ClientToScreen")
	rdpIMEGetSystemMetrics = rdpIMEUser32.NewProc("GetSystemMetrics")
	rdpIMESetThreadDpiCtx  = rdpIMEUser32.NewProc("SetThreadDpiAwarenessContext")
	rdpIMEGetClassNameW    = rdpIMEUser32.NewProc("GetClassNameW")
	rdpIMEFindWindowExW    = rdpIMEUser32.NewProc("FindWindowExW")
	rdpIMEEnumChildWindows = rdpIMEUser32.NewProc("EnumChildWindows")
	rdpIMESendMsgTimeoutW  = rdpIMEUser32.NewProc("SendMessageTimeoutW")
	rdpIMEGetCursorPos     = rdpIMEUser32.NewProc("GetCursorPos")
	rdpIMEGetCursorInfo    = rdpIMEUser32.NewProc("GetCursorInfo")
	rdpIMELoadCursorW      = rdpIMEUser32.NewProc("LoadCursorW")
	rdpIMEWindowFromPoint  = rdpIMEUser32.NewProc("WindowFromPoint")
	rdpIMEGetWindowRect    = rdpIMEUser32.NewProc("GetWindowRect")
	rdpIMEOpenInputDesktop = rdpIMEUser32.NewProc("OpenInputDesktop")
	rdpIMECloseDesktop     = rdpIMEUser32.NewProc("CloseDesktop")
	rdpIMEGetUserObjInfoW  = rdpIMEUser32.NewProc("GetUserObjectInformationW")

	rdpIMEWTSEnumProcesses = rdpIMESvcWTS.NewProc("WTSEnumerateProcessesW")

	rdpIMEImm32            = windows.NewLazySystemDLL("imm32.dll")
	rdpIMEGetDefaultIMEWnd = rdpIMEImm32.NewProc("ImmGetDefaultIMEWnd")
	rdpIMEOleAcc           = windows.NewLazySystemDLL("oleacc.dll")
	rdpIMEAccObjFromWindow = rdpIMEOleAcc.NewProc("AccessibleObjectFromWindow")
	rdpIMEOle32            = windows.NewLazySystemDLL("ole32.dll")
	rdpIMECoInitializeEx   = rdpIMEOle32.NewProc("CoInitializeEx")
	rdpIMECoUninitialize   = rdpIMEOle32.NewProc("CoUninitialize")
	rdpIMECoCreateInst     = rdpIMEOle32.NewProc("CoCreateInstance")
	rdpIMEOleAut32         = windows.NewLazySystemDLL("oleaut32.dll")
	rdpIMEVariantClear     = rdpIMEOleAut32.NewProc("VariantClear")
	rdpIMESafeArrayAccess  = rdpIMEOleAut32.NewProc("SafeArrayAccessData")
	rdpIMESafeArrayUnacc   = rdpIMEOleAut32.NewProc("SafeArrayUnaccessData")
	rdpIMESafeArrayLBound  = rdpIMEOleAut32.NewProc("SafeArrayGetLBound")
	rdpIMESafeArrayUBound  = rdpIMEOleAut32.NewProc("SafeArrayGetUBound")
	rdpIMESafeArrayDestr   = rdpIMEOleAut32.NewProc("SafeArrayDestroy")
	rdpIMEUIACore          = windows.NewLazySystemDLL("uiautomationcore.dll")
	rdpIMEUIAListening     = rdpIMEUIACore.NewProc("UiaClientsAreListening")

	clsidCUIAutomation = windows.GUID{
		Data1: 0xff48dba4, Data2: 0x60ef, Data3: 0x4201,
		Data4: [8]byte{0xaa, 0x87, 0x54, 0x10, 0x3e, 0xef, 0x59, 0x4e},
	}
	iidIUIAutomation = windows.GUID{
		Data1: 0x30cbe57d, Data2: 0xd9d0, Data3: 0x452a,
		Data4: [8]byte{0xab, 0x13, 0x7a, 0xc5, 0xac, 0x48, 0x25, 0xee},
	}
	iidIUIAutomationTextPattern2 = windows.GUID{
		Data1: 0x506a921a, Data2: 0xfcc9, Data3: 0x409f,
		Data4: [8]byte{0xb2, 0x3b, 0x37, 0xeb, 0x74, 0x10, 0x68, 0x72},
	}
	iidIUnknown = windows.GUID{
		Data1: 0x00000000, Data2: 0x0000, Data3: 0x0000,
		Data4: [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidIAgileObject = windows.GUID{
		Data1: 0x94ea2b94, Data2: 0xe9cc, Data3: 0x49e0,
		Data4: [8]byte{0xc0, 0xff, 0xee, 0x64, 0xca, 0x8f, 0x5b, 0x90},
	}
	iidIUIAutomationFocusChangedEventHandler = windows.GUID{
		Data1: 0xc270f6b5, Data2: 0x5c69, Data3: 0x4290,
		Data4: [8]byte{0x97, 0x45, 0x7a, 0x7f, 0x97, 0x16, 0x94, 0x68},
	}
	iidIAccessible = windows.GUID{
		Data1: 0x618736e0, Data2: 0x3c3d, Data3: 0x11cf,
		Data4: [8]byte{0x81, 0x0c, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71},
	}

	rdpIMEDiagMu   sync.RWMutex
	rdpIMEDiagLast rdpIMEDiagnostics

	rdpIMEFocusHandlerOnce sync.Once
	rdpIMEFocusHandlerVtbl [4]uintptr
	rdpIMEFocusHandlerObj  uiaFocusEventHandler
	rdpIMEFocusEvents      atomic.Uint64
	rdpIMEFocusEvtMu       sync.RWMutex
	rdpIMEFocusEvtLast     uiaCachedFocusEvent

	rdpIMEEnumChildMu   sync.Mutex
	rdpIMEEnumChildOnce sync.Once
	rdpIMEEnumChildCB   uintptr
	rdpIMEEnumChildOut  []uintptr
)

type uiaCachedFocusEvent struct {
	UpdatedUnixMs int64
	CtrlType      int32
	AriaRole      string
	Enabled       bool
	Password      bool
	HasValue      bool
	IsReadOnly    bool
	HasTextEdit   bool
}

type uiaFocusEventHandler struct {
	vtbl *uintptr
	refs atomic.Int32
}

func uiaElementCachedBoolProp(elem *comObject, propID int32) (val bool, present bool) {
	var v oleVariant
	// IUIAutomationElement::GetCachedPropertyValue is vtable slot 12.
	hr, _, _ := syscall.SyscallN(elem.vtblSlot(12), uintptr(unsafe.Pointer(elem)), uintptr(propID), uintptr(unsafe.Pointer(&v)))
	if int32(hr) < 0 {
		return false, false
	}
	defer rdpIMEVariantClear.Call(uintptr(unsafe.Pointer(&v)))
	if v.VT != vtBool {
		return false, false
	}
	return int16(v.Val) != 0, true
}

func uiaElementCachedStringProp(elem *comObject, propID int32) string {
	var v oleVariant
	// IUIAutomationElement::GetCachedPropertyValue is vtable slot 12.
	hr, _, _ := syscall.SyscallN(elem.vtblSlot(12), uintptr(unsafe.Pointer(elem)), uintptr(propID), uintptr(unsafe.Pointer(&v)))
	if int32(hr) < 0 {
		return ""
	}
	defer rdpIMEVariantClear.Call(uintptr(unsafe.Pointer(&v)))
	if v.VT != vtBstr || v.Val == 0 {
		return ""
	}
	return windows.UTF16PtrToString(*(**uint16)(unsafe.Pointer(&v.Val)))
}

func initRDPIMEFocusHandler() *uiaFocusEventHandler {
	rdpIMEFocusHandlerOnce.Do(func() {
		const eNoInterface = uintptr(0x80004002)
		const ePointer = uintptr(0x80004003)
		rdpIMEFocusHandlerVtbl[0] = syscall.NewCallback(func(self *uiaFocusEventHandler, riid *windows.GUID, ppv *unsafe.Pointer) uintptr {
			if ppv == nil {
				return ePointer
			}
			*ppv = nil
			if riid == nil {
				return eNoInterface
			}
			g := *riid
			if g == iidIUnknown || g == iidIUIAutomationFocusChangedEventHandler || g == iidIAgileObject {
				*ppv = unsafe.Pointer(self)
				self.refs.Add(1)
				return 0
			}
			return eNoInterface
		})
		rdpIMEFocusHandlerVtbl[1] = syscall.NewCallback(func(self *uiaFocusEventHandler) uintptr {
			return uintptr(self.refs.Add(1))
		})
		rdpIMEFocusHandlerVtbl[2] = syscall.NewCallback(func(self *uiaFocusEventHandler) uintptr {
			n := self.refs.Add(-1)
			if n < 0 {
				return 0
			}
			return uintptr(n)
		})
		rdpIMEFocusHandlerVtbl[3] = syscall.NewCallback(func(self *uiaFocusEventHandler, sender *comObject) uintptr {
			rdpIMEFocusEvents.Add(1)
			if sender != nil {
				// Read ONLY pre-cached properties (zero cross-process IPC, safe inside UIA callback).
				elem := sender
				var ctrlType int32
				// IUIAutomationElement::get_CachedControlType is vtable slot 53.
				hrCtrl, _, _ := syscall.SyscallN(elem.vtblSlot(53), uintptr(unsafe.Pointer(elem)), uintptr(unsafe.Pointer(&ctrlType)))
				if int32(hrCtrl) >= 0 {
					enabled, okEn := uiaElementCachedBoolProp(elem, uiaPropIsEnabled)
					if !okEn {
						enabled = true
					}
					password, _ := uiaElementCachedBoolProp(elem, uiaPropIsPassword)
					hasValue, _ := uiaElementCachedBoolProp(elem, uiaPropIsValuePatternAvailable)
					isReadOnly, _ := uiaElementCachedBoolProp(elem, uiaPropValueIsReadOnly)
					hasTextEdit, _ := uiaElementCachedBoolProp(elem, uiaPropIsTextEditPatternAvailable)
					ariaRole := uiaElementCachedStringProp(elem, uiaPropAriaRole)
					rdpIMEFocusEvtMu.Lock()
					rdpIMEFocusEvtLast = uiaCachedFocusEvent{
						UpdatedUnixMs: time.Now().UnixMilli(),
						CtrlType:      ctrlType,
						AriaRole:      ariaRole,
						Enabled:       enabled,
						Password:      password,
						HasValue:      hasValue,
						IsReadOnly:    isReadOnly,
						HasTextEdit:   hasTextEdit,
					}
					rdpIMEFocusEvtMu.Unlock()
				}
			}
			return 0
		})
		rdpIMEFocusHandlerObj.vtbl = &rdpIMEFocusHandlerVtbl[0]
		rdpIMEFocusHandlerObj.refs.Store(1)
	})
	return &rdpIMEFocusHandlerObj
}

func uiaClientsAreListening() bool {
	if rdpIMEUIAListening.Find() != nil {
		return false
	}
	v, _, _ := rdpIMEUIAListening.Call()
	return v != 0
}

func enumChromiumRenderChildren(parent uintptr) []uintptr {
	if parent == 0 || rdpIMEEnumChildWindows.Find() != nil {
		return nil
	}
	rdpIMEEnumChildOnce.Do(func() {
		rdpIMEEnumChildCB = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
			if len(rdpIMEEnumChildOut) < 16 && windowClassName(hwnd) == "Chrome_RenderWidgetHostHWND" {
				rdpIMEEnumChildOut = append(rdpIMEEnumChildOut, hwnd)
			}
			return 1
		})
	})
	rdpIMEEnumChildMu.Lock()
	defer rdpIMEEnumChildMu.Unlock()
	rdpIMEEnumChildOut = rdpIMEEnumChildOut[:0]
	_, _, _ = rdpIMEEnumChildWindows.Call(parent, rdpIMEEnumChildCB, 0)
	if len(rdpIMEEnumChildOut) == 0 {
		return nil
	}
	out := make([]uintptr, len(rdpIMEEnumChildOut))
	copy(out, rdpIMEEnumChildOut)
	return out
}

type rdpIMETapDiag struct {
	UnixMs        int64    `json:"unix_ms"`
	TapID         uint16   `json:"tap_id"`
	TapPt         [2]int32 `json:"tap_pt"`
	FGClass       string   `json:"fg_class,omitempty"`
	FocusedCtrl   int32    `json:"focused_ctrl"`
	HitChain      []int32  `json:"hit_chain,omitempty"`
	HitHR         uint32   `json:"hit_hr,omitempty"`
	HitAriaRole   string   `json:"hit_aria_role,omitempty"`
	HitIsReadOnly bool     `json:"hit_is_read_only"`
	HitHasTextEd  bool     `json:"hit_has_text_edit"`
	HitCaretAct   bool     `json:"hit_caret_active"`
	HitMatchedEd  bool     `json:"hit_matched_editable"`
	Editing       bool     `json:"editing"`
	PointerIn     bool     `json:"pointer_in_input"`
	TapAck        byte     `json:"tap_ack,omitempty"`
	EventCtrl     int32    `json:"event_ctrl,omitempty"`
	EventRole     string   `json:"event_role,omitempty"`
	IMEOpen       bool     `json:"ime_open"`
	IMEConvMode   uint32   `json:"ime_conv_mode,omitempty"`
	CursorIBeam   bool     `json:"cursor_ibeam"`
	MSAAGotObj    bool     `json:"msaa_got_obj"`
	MSAAChildren  int32    `json:"msaa_children"`
	MSAAFocusVT   uint16   `json:"msaa_focus_vt,omitempty"`
	RenderChilds  int      `json:"render_children"`
}

type rdpIMEDiagnostics struct {
	CaptionCapable   bool           `json:"caption_capable"`
	CaptionMinimize  [4]uint16      `json:"caption_minimize"`
	CaptionClose     [4]uint16      `json:"caption_close"`
	UpdatedUnixMs    int64          `json:"updated_unix_ms"`
	AgentMode        string         `json:"agent_mode,omitempty"`
	UIAccess         bool           `json:"ui_access"`
	IntegrityRID     uint32         `json:"integrity_rid,omitempty"`
	ChannelOpen      bool           `json:"channel_open"`
	FGClass          string         `json:"fg_class,omitempty"`
	HwndFocusClass   string         `json:"hwnd_focus_class,omitempty"`
	CtrlType         int32          `json:"ctrl_type"`
	HitCtrlType      int32          `json:"hit_ctrl_type,omitempty"`
	AriaRole         string         `json:"aria_role,omitempty"`
	Enabled          bool           `json:"enabled"`
	HasValue         bool           `json:"has_value"`
	IsReadOnly       bool           `json:"is_read_only"`
	HasTextEdit      bool           `json:"has_text_edit"`
	HasWin32Caret    bool           `json:"has_win32_caret"`
	UIACaretActive   bool           `json:"uia_caret_active"`
	UIACaretReadOnly bool           `json:"uia_caret_read_only"`
	HasUIACaretPt    bool           `json:"has_uia_caret_pt"`
	HasBounds        bool           `json:"has_bounds"`
	PointerInInput   bool           `json:"pointer_in_input"`
	LastTapPt        [2]int32       `json:"last_tap_pt,omitempty"`
	CursorPt         [2]int32       `json:"cursor_pt,omitempty"`
	ScreenSize       [2]int32       `json:"screen_size,omitempty"`
	RawBounds        [4]int32       `json:"raw_bounds,omitempty"`
	Editing          bool           `json:"editing"`
	SecureDesktop    bool           `json:"secure_desktop"`
	Seq              uint32         `json:"seq"`
	TapAck           byte           `json:"tap_ack,omitempty"`
	WakeAttempts     int            `json:"wake_attempts,omitempty"`
	UIAListening     bool           `json:"uia_listening"`
	FocusEvents      uint64         `json:"focus_events,omitempty"`
	EventCtrlType    int32          `json:"event_ctrl_type,omitempty"`
	EventAriaRole    string         `json:"event_aria_role,omitempty"`
	IMEOpen          bool           `json:"ime_open"`
	IMEConvMode      uint32         `json:"ime_conv_mode,omitempty"`
	CursorIBeam      bool           `json:"cursor_ibeam"`
	MSAAGotObj       bool           `json:"msaa_got_obj"`
	MSAAChildren     int32          `json:"msaa_children"`
	MSAAFocusVT      uint16         `json:"msaa_focus_vt,omitempty"`
	RenderChildren   int            `json:"render_children"`
	LastTap          *rdpIMETapDiag `json:"last_tap,omitempty"`
}

func currentRDPIMEDiagnostics() any {
	if !rdpIMEIsElevatedHelper.Load() {
		if shared, ok := readRDPIMEDiagShared(); ok {
			return shared
		}
	}
	rdpIMEDiagMu.RLock()
	defer rdpIMEDiagMu.RUnlock()
	return rdpIMEDiagLast
}

func recordRDPIMEDiagnostics(d rdpIMEDiagnostics) {
	uiAccess, intRID := currentProcessUIAccessAndIntegrity()
	d.UIAccess = uiAccess
	d.IntegrityRID = intRID
	if rdpIMEIsElevatedHelper.Load() {
		d.AgentMode = "uiaccess"
		publishRDPIMEDiagShared(d)
	} else {
		d.AgentMode = "fallback"
	}
	rdpIMEDiagMu.Lock()
	rdpIMEDiagLast = d
	rdpIMEDiagMu.Unlock()
}

type win32Point struct {
	X, Y int32
}

type win32Rect struct {
	Left, Top, Right, Bottom int32
}

type win32CursorInfo struct {
	CbSize      uint32
	Flags       uint32
	HCursor     uintptr
	PtScreenPos win32Point
}

type win32GUIThreadInfo struct {
	CbSize        uint32
	Flags         uint32
	HwndActive    uintptr
	HwndFocus     uintptr
	HwndCapture   uintptr
	HwndMenuOwner uintptr
	HwndMoveSize  uintptr
	HwndCaret     uintptr
	RcCaret       win32Rect
}

type oleVariant struct {
	VT        uint16
	Reserved1 uint16
	Reserved2 uint16
	Reserved3 uint16
	Val       uint64
	Pad       uint64
}

type rdpFocusSnapshot struct {
	Editing        bool
	Password       bool
	PointerInInput bool
	SecureDesktop  bool
	FocusKey       string
	HasCaret       bool
	CaretX         uint16
	CaretY         uint16
	HasBounds      bool
	Left           uint16
	Top            uint16
	Right          uint16
	Bottom         uint16
}

type rdpIMETapRequest struct {
	TapID uint16
	NormX uint16
	NormY uint16
}

func decodeRDPIMETap(pkt []byte) (rdpIMETapRequest, bool) {
	if len(pkt) < rdpIMETapPacketSize || pkt[0] != rdpIMEVersion || pkt[1] != rdpIMETapPacketKind {
		return rdpIMETapRequest{}, false
	}
	return rdpIMETapRequest{
		TapID: binary.BigEndian.Uint16(pkt[2:4]),
		NormX: binary.BigEndian.Uint16(pkt[4:6]),
		NormY: binary.BigEndian.Uint16(pkt[6:8]),
	}, true
}

func denormalizeScreenPoint(normX, normY uint16, vx, vy, vw, vh int32) (win32Point, bool) {
	if vw <= 1 || vh <= 1 {
		return win32Point{}, false
	}
	return win32Point{
		X: vx + int32((int64(normX)*int64(vw-1))/65535),
		Y: vy + int32((int64(normY)*int64(vh-1))/65535),
	}, true
}

func normalizeScreenCoord(value, origin, span int32) uint16 {
	if span <= 1 {
		return 0
	}
	rel := int64(value) - int64(origin)
	maxRel := int64(span - 1)
	if rel < 0 {
		rel = 0
	} else if rel > maxRel {
		rel = maxRel
	}
	return uint16((rel * 65535) / maxRel)
}

func absDiffU16(a, b uint16) uint16 {
	if a >= b {
		return a - b
	}
	return b - a
}

// classifyRDPEditFocus maps UIA + TextPattern2 + AriaRole + Win32 caret signals
// to whether the focused Windows control accepts text input. Pure function for unit testing.
func classifyRDPEditFocus(
	ctrlType int32,
	enabled, isPassword, hasValue, isReadOnly, hasTextEdit, hasCaret bool,
	uiaCaretActive, uiaCaretReadOnly, hasUIACaretReadOnly bool,
	ariaRole string,
) (editing bool, password bool) {
	if !enabled || isReadOnly {
		return false, false
	}
	if uiaCaretActive && hasUIACaretReadOnly && uiaCaretReadOnly {
		return false, false
	}
	uiaCaretEditable := uiaCaretActive && hasUIACaretReadOnly && !uiaCaretReadOnly
	role := strings.ToLower(strings.TrimSpace(ariaRole))
	if uiaCaretEditable || role == "textbox" || role == "searchbox" {
		return true, isPassword
	}
	switch ctrlType {
	case uiaControlTypeEdit:
		editing = true
	case uiaControlTypeDocument:
		editing = hasTextEdit || hasValue || hasCaret || uiaCaretActive
	case uiaControlTypeComboBox:
		editing = hasCaret || hasValue || hasTextEdit || uiaCaretActive
	case uiaControlTypeText, uiaControlTypePane, uiaControlTypeCustom, uiaControlTypeGroup:
		editing = hasCaret || hasTextEdit
	default:
		editing = false
	}
	return editing, editing && isPassword
}

func encodeRDPIMEEvent(snap rdpFocusSnapshot, seq uint32, tapAck byte) [rdpIMEPacketSize]byte {
	var packet [rdpIMEPacketSize]byte
	packet[0] = rdpIMEVersion
	var flags byte
	if snap.Editing {
		packet[1] = 1
		flags = rdpIMEFlagFocused
		if snap.Password {
			flags |= rdpIMEFlagPassword
		}
		if snap.HasCaret {
			flags |= rdpIMEFlagHasCaret
			binary.BigEndian.PutUint16(packet[8:10], snap.CaretX)
			binary.BigEndian.PutUint16(packet[10:12], snap.CaretY)
		}
		if snap.HasBounds && snap.Right > snap.Left && snap.Bottom > snap.Top {
			flags |= rdpIMEFlagHasBounds
			binary.BigEndian.PutUint16(packet[12:14], snap.Left)
			binary.BigEndian.PutUint16(packet[14:16], snap.Top)
			binary.BigEndian.PutUint16(packet[16:18], snap.Right)
			binary.BigEndian.PutUint16(packet[18:20], snap.Bottom)
		}
		if snap.PointerInInput {
			flags |= rdpIMEFlagPointerInInput
		}
	}
	if snap.SecureDesktop {
		flags |= rdpIMEFlagSecureDesktop
	}
	packet[2] = flags
	packet[3] = tapAck
	binary.BigEndian.PutUint32(packet[4:8], seq)
	return packet
}

type rdpIMETracker struct {
	initialized bool
	last        rdpFocusSnapshot
	seq         uint32
}

func (t *rdpIMETracker) geometryChanged(snap rdpFocusSnapshot) bool {
	if snap.HasCaret != t.last.HasCaret || snap.HasBounds != t.last.HasBounds {
		return true
	}
	if snap.HasCaret && (absDiffU16(snap.CaretX, t.last.CaretX) >= rdpIMEGeomStep || absDiffU16(snap.CaretY, t.last.CaretY) >= rdpIMEGeomStep) {
		return true
	}
	if snap.HasBounds && (absDiffU16(snap.Left, t.last.Left) >= rdpIMEGeomStep ||
		absDiffU16(snap.Top, t.last.Top) >= rdpIMEGeomStep ||
		absDiffU16(snap.Right, t.last.Right) >= rdpIMEGeomStep ||
		absDiffU16(snap.Bottom, t.last.Bottom) >= rdpIMEGeomStep) {
		return true
	}
	return false
}

// Step returns (packet, true) whenever the remote client should be notified.
// If tapAck != 0, it forces emission echoing tapAck (e.g. re-tapping an already-focused input).
func (t *rdpIMETracker) Step(snap rdpFocusSnapshot) ([rdpIMEPacketSize]byte, bool) {
	return t.StepWithAck(snap, 0)
}

func (t *rdpIMETracker) StepWithAck(snap rdpFocusSnapshot, tapAck byte) ([rdpIMEPacketSize]byte, bool) {
	if !t.initialized {
		t.initialized = true
		t.last = snap
		if snap.Editing {
			t.seq++
		}
		return encodeRDPIMEEvent(snap, t.seq, tapAck), true
	}
	if snap.Editing != t.last.Editing {
		t.last = snap
		t.seq++
		return encodeRDPIMEEvent(snap, t.seq, tapAck), true
	}
	if snap.Editing && snap.FocusKey != "" && snap.FocusKey != t.last.FocusKey {
		t.last = snap
		t.seq++
		return encodeRDPIMEEvent(snap, t.seq, tapAck), true
	}
	if snap.SecureDesktop != t.last.SecureDesktop {
		t.last = snap
		return encodeRDPIMEEvent(snap, t.seq, tapAck), true
	}
	if tapAck != 0 || (snap.Editing && (snap.PointerInInput != t.last.PointerInInput || t.geometryChanged(snap))) {
		t.last.PointerInInput = snap.PointerInInput
		t.last.HasCaret = snap.HasCaret
		t.last.CaretX = snap.CaretX
		t.last.CaretY = snap.CaretY
		t.last.HasBounds = snap.HasBounds
		t.last.Left = snap.Left
		t.last.Top = snap.Top
		t.last.Right = snap.Right
		t.last.Bottom = snap.Bottom
		return encodeRDPIMEEvent(snap, t.seq, tapAck), true
	}
	return [rdpIMEPacketSize]byte{}, false
}

func rdpSessionIsRemote(session uint32) bool {
	const wtsClientProtocolType = 16
	const wtsProtocolRDP = 2
	var ptr *uint16
	var size uint32
	ok, _, _ := fileAgentWTSQuery.Call(0, uintptr(session), wtsClientProtocolType,
		uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || ptr == nil {
		return false
	}
	defer fileAgentWTSFree.Call(uintptr(unsafe.Pointer(ptr)))
	return size == 2 && *ptr == wtsProtocolRDP
}

type wtsProcessInfoW struct {
	SessionID   uint32
	ProcessID   uint32
	ProcessName *uint16
	UserSid     uintptr
}

// classifySecureDesktop determines whether input is currently directed to a
// Windows secure desktop (e.g. Winlogon during UAC/lock/SAS) or a UAC consent
// dialog where RDPEI touch injection is ignored by Windows.
func classifySecureDesktop(inputDesktopOK bool, inputDesktopErr error, inputDesktopName string, consentActive bool) bool {
	if consentActive {
		return true
	}
	if !inputDesktopOK {
		return errors.Is(inputDesktopErr, windows.ERROR_ACCESS_DENIED)
	}
	name := strings.TrimSpace(inputDesktopName)
	return name != "" && !strings.EqualFold(name, "Default")
}

func isNonDefaultInputDesktop() bool {
	if rdpIMEOpenInputDesktop.Find() != nil || rdpIMECloseDesktop.Find() != nil {
		return false
	}
	hDesk, _, err := rdpIMEOpenInputDesktop.Call(0, 0, desktopReadObjects)
	if hDesk == 0 {
		return classifySecureDesktop(false, err, "", false)
	}
	defer rdpIMECloseDesktop.Call(hDesk)
	if rdpIMEGetUserObjInfoW.Find() != nil {
		return false
	}
	var buf [128]uint16
	var needed uint32
	ok, _, _ := rdpIMEGetUserObjInfoW.Call(hDesk, uoiName, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), uintptr(unsafe.Pointer(&needed)))
	if ok == 0 {
		return false
	}
	return classifySecureDesktop(true, nil, windows.UTF16ToString(buf[:]), false)
}

func sessionHasConsentProcess(session uint32) bool {
	if session == 0 || rdpIMEWTSEnumProcesses.Find() != nil || fileAgentWTSFree.Find() != nil {
		return false
	}
	var ptr *wtsProcessInfoW
	var count uint32
	ok, _, _ := rdpIMEWTSEnumProcesses.Call(0, 0, 1, uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&count)))
	if ok == 0 || ptr == nil || count == 0 {
		return false
	}
	defer fileAgentWTSFree.Call(uintptr(unsafe.Pointer(ptr)))
	procs := unsafe.Slice(ptr, count)
	for _, proc := range procs {
		if proc.SessionID == session && proc.ProcessName != nil &&
			strings.EqualFold(windows.UTF16PtrToString(proc.ProcessName), "consent.exe") {
			return true
		}
	}
	return false
}

type comObject struct {
	vtbl *uintptr
}

func (o *comObject) vtblSlot(index uintptr) uintptr {
	return *(*uintptr)(unsafe.Add(unsafe.Pointer(o.vtbl), index*unsafe.Sizeof(uintptr(0))))
}

func (o *comObject) release() {
	if o == nil {
		return
	}
	_, _, _ = syscall.SyscallN(o.vtblSlot(2), uintptr(unsafe.Pointer(o)))
}

type wakeAttemptState struct {
	attempts       int
	lastAt         time.Time
	renderChildren int
	msaaGotObj     bool
	msaaChildren   int32
	msaaFocusVT    uint16
}

type uiaFocusProbe struct {
	session          uint32
	comInit          bool
	uia              *comObject
	focusHandler     *uiaFocusEventHandler
	prevDpiCtx       uintptr
	restoredDpi      bool
	iBeamCursor      uintptr
	wokenHwnds       map[uintptr]wakeAttemptState
	stickyHitHwnd    uintptr
	stickyHitKey     string
	stickyHitPass    bool
	stickyHitBounds  win32Rect
	stickyHasBounds  bool
	lastConsentFg    uintptr
	lastConsentCheck time.Time
	lastConsentFound bool
	lastDiag         rdpIMEDiagnostics
	lastTapDiag      *rdpIMETapDiag
}

func newUIAFocusProbe() *uiaFocusProbe {
	const coinitMultithreaded = 0x0
	const clsctxInprocServer = 0x1
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 == ((DPI_AWARENESS_CONTEXT)-4)
	const dpiContextPerMonitorV2 = ^uintptr(3)

	p := &uiaFocusProbe{wokenHwnds: make(map[uintptr]wakeAttemptState)}
	if rdpIMELoadCursorW.Find() == nil {
		p.iBeamCursor, _, _ = rdpIMELoadCursorW.Call(0, uintptr(idcIBeam))
	}
	if rdpIMESetThreadDpiCtx.Find() == nil {
		prev, _, _ := rdpIMESetThreadDpiCtx.Call(dpiContextPerMonitorV2)
		if prev != 0 {
			p.prevDpiCtx = prev
		}
	}
	hr, _, _ := rdpIMECoInitializeEx.Call(0, coinitMultithreaded)
	if int32(hr) >= 0 {
		p.comInit = true
	}
	var raw *comObject
	hr, _, _ = rdpIMECoCreateInst.Call(
		uintptr(unsafe.Pointer(&clsidCUIAutomation)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIUIAutomation)),
		uintptr(unsafe.Pointer(&raw)),
	)
	if int32(hr) >= 0 && raw != nil {
		p.uia = raw
		// Register a lightweight cached focus-changed handler while the RDP session is active.
		// This flips Windows UiaClientsAreListening() to TRUE, which Chromium/Electron
		// (including Google Antigravity) requires before exposing its inner DOM UIA tree.
		var cacheReq *comObject
		var crRaw *comObject
		// IUIAutomation::CreateCacheRequest is vtable slot 20.
		hrCR, _, _ := syscall.SyscallN(p.uia.vtblSlot(20), uintptr(unsafe.Pointer(p.uia)), uintptr(unsafe.Pointer(&crRaw)))
		if int32(hrCR) >= 0 && crRaw != nil {
			cacheReq = crRaw
			for _, propID := range []int32{
				uiaPropControlType,
				uiaPropIsEnabled,
				uiaPropIsPassword,
				uiaPropIsValuePatternAvailable,
				uiaPropValueIsReadOnly,
				uiaPropAriaRole,
				uiaPropIsTextEditPatternAvailable,
			} {
				// IUIAutomationCacheRequest::AddProperty is vtable slot 3.
				_, _, _ = syscall.SyscallN(cacheReq.vtblSlot(3), uintptr(unsafe.Pointer(cacheReq)), uintptr(propID))
			}
		}
		handler := initRDPIMEFocusHandler()
		// IUIAutomation::AddFocusChangedEventHandler is vtable slot 39.
		hrAdd, _, _ := syscall.SyscallN(p.uia.vtblSlot(39), uintptr(unsafe.Pointer(p.uia)), uintptr(unsafe.Pointer(cacheReq)), uintptr(unsafe.Pointer(handler)))
		if cacheReq != nil {
			cacheReq.release()
		}
		if int32(hrAdd) >= 0 {
			p.focusHandler = handler
		}
	}
	return p
}

func (p *uiaFocusProbe) Close() {
	if p.uia != nil {
		if p.focusHandler != nil {
			// IUIAutomation::RemoveFocusChangedEventHandler is vtable slot 40.
			_, _, _ = syscall.SyscallN(p.uia.vtblSlot(40), uintptr(unsafe.Pointer(p.uia)), uintptr(unsafe.Pointer(p.focusHandler)))
			p.focusHandler = nil
		}
		p.uia.release()
		p.uia = nil
	}
	if p.comInit {
		_, _, _ = rdpIMECoUninitialize.Call()
		p.comInit = false
	}
	if p.prevDpiCtx != 0 && !p.restoredDpi && rdpIMESetThreadDpiCtx.Find() == nil {
		_, _, _ = rdpIMESetThreadDpiCtx.Call(p.prevDpiCtx)
		p.restoredDpi = true
	}
}

func windowClassName(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	var buf [128]uint16
	n, _, _ := rdpIMEGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func isChromiumWindowClass(cls string) bool {
	return strings.HasPrefix(cls, "Chrome_WidgetWin_") || cls == "Chrome_RenderWidgetHostHWND"
}

func probeMSAAWindow(hwnd uintptr) (gotObj bool, childCount int32, focusVT uint16) {
	if hwnd == 0 || rdpIMEAccObjFromWindow.Find() != nil {
		return false, 0, 0
	}
	const objIDClient = uintptr(0xFFFFFFFC)
	var accRaw *comObject
	hr, _, _ := rdpIMEAccObjFromWindow.Call(
		hwnd,
		objIDClient,
		uintptr(unsafe.Pointer(&iidIAccessible)),
		uintptr(unsafe.Pointer(&accRaw)),
	)
	if int32(hr) < 0 || accRaw == nil {
		return false, 0, 0
	}
	acc := accRaw
	defer acc.release()
	gotObj = true

	// IAccessible::get_accChildCount is vtable slot 8.
	var cnt int32
	hrCnt, _, _ := syscall.SyscallN(acc.vtblSlot(8), uintptr(unsafe.Pointer(acc)), uintptr(unsafe.Pointer(&cnt)))
	if int32(hrCnt) >= 0 {
		childCount = cnt
	}
	// IAccessible::get_accFocus is vtable slot 18.
	var fv oleVariant
	hrFoc, _, _ := syscall.SyscallN(acc.vtblSlot(18), uintptr(unsafe.Pointer(acc)), uintptr(unsafe.Pointer(&fv)))
	if int32(hrFoc) >= 0 {
		focusVT = fv.VT
		_, _, _ = rdpIMEVariantClear.Call(uintptr(unsafe.Pointer(&fv)))
	}
	return gotObj, childCount, focusVT
}

// wakeChromiumAccessibility performs the standard MSAA (AccessibleObjectFromWindow)
// and UIA handshake plus Chromium's screen-reader honeypot on Chrome_WidgetWin_*
// and any descendant Chrome_RenderWidgetHostHWND windows so Electron/Chromium apps
// initialize their DOM accessibility tree live without restarting.
func (p *uiaFocusProbe) wakeChromiumAccessibility(fgWnd uintptr, fgClass string, forceRetry bool) wakeAttemptState {
	if fgWnd == 0 || !isChromiumWindowClass(fgClass) {
		return wakeAttemptState{}
	}
	st := p.wokenHwnds[fgWnd]
	if st.attempts > 0 {
		if !forceRetry || st.attempts >= 3 || time.Since(st.lastAt) < time.Second {
			return st
		}
	}
	if len(p.wokenHwnds) >= 128 {
		clear(p.wokenHwnds)
	}
	st.attempts++
	st.lastAt = time.Now()

	const objIDHoneyPot = uintptr(1) // Chromium OnGetObject screen-reader honeypot

	var walker *comObject
	if p.uia != nil {
		var wRaw *comObject
		// IUIAutomation::get_ControlViewWalker is vtable slot 14.
		hr, _, _ := syscall.SyscallN(p.uia.vtblSlot(14), uintptr(unsafe.Pointer(p.uia)), uintptr(unsafe.Pointer(&wRaw)))
		if int32(hr) >= 0 && wRaw != nil {
			walker = wRaw
			defer walker.release()
		}
	}

	wakeHwnd := func(h uintptr, sendHoneyPot bool) (gotObj bool, children int32, focusVT uint16) {
		if h == 0 {
			return false, 0, 0
		}
		if sendHoneyPot {
			var res uintptr
			_, _, _ = rdpIMESendMsgTimeoutW.Call(h, wmGetObject, 0, objIDHoneyPot, smtoAbortIfHung, 150, uintptr(unsafe.Pointer(&res)))
		}
		gotObj, children, focusVT = probeMSAAWindow(h)
		if p.uia != nil {
			var rootRaw *comObject
			// IUIAutomation::ElementFromHandle is vtable slot 6.
			hr, _, _ := syscall.SyscallN(p.uia.vtblSlot(6), uintptr(unsafe.Pointer(p.uia)), h, uintptr(unsafe.Pointer(&rootRaw)))
			if int32(hr) >= 0 && rootRaw != nil {
				root := rootRaw
				if walker != nil {
					var childRaw *comObject
					// IUIAutomationTreeWalker::GetFirstChildElement is vtable slot 4.
					hrC, _, _ := syscall.SyscallN(walker.vtblSlot(4), uintptr(unsafe.Pointer(walker)), uintptr(unsafe.Pointer(root)), uintptr(unsafe.Pointer(&childRaw)))
					if int32(hrC) >= 0 && childRaw != nil {
						childRaw.release()
					}
				}
				root.release()
			}
		}
		return gotObj, children, focusVT
	}
	gotObj, children, focusVT := wakeHwnd(fgWnd, true)
	renderKids := enumChromiumRenderChildren(fgWnd)
	for _, kid := range renderKids {
		g, c, f := wakeHwnd(kid, true)
		if g && (!gotObj || c > children) {
			gotObj, children, focusVT = g, c, f
		}
	}
	st.renderChildren = len(renderKids)
	st.msaaGotObj = gotObj
	st.msaaChildren = children
	st.msaaFocusVT = focusVT
	p.wokenHwnds[fgWnd] = st
	return st
}

func uiaElementBoolProp(elem *comObject, propID int32) (val bool, present bool) {
	var v oleVariant
	// IUIAutomationElement::GetCurrentPropertyValue is vtable slot 10.
	hr, _, _ := syscall.SyscallN(elem.vtblSlot(10), uintptr(unsafe.Pointer(elem)), uintptr(propID), uintptr(unsafe.Pointer(&v)))
	if int32(hr) < 0 {
		return false, false
	}
	defer rdpIMEVariantClear.Call(uintptr(unsafe.Pointer(&v)))
	if v.VT != vtBool {
		return false, false
	}
	return int16(v.Val) != 0, true
}

func uiaElementStringProp(elem *comObject, propID int32) string {
	var v oleVariant
	// IUIAutomationElement::GetCurrentPropertyValue is vtable slot 10.
	hr, _, _ := syscall.SyscallN(elem.vtblSlot(10), uintptr(unsafe.Pointer(elem)), uintptr(propID), uintptr(unsafe.Pointer(&v)))
	if int32(hr) < 0 {
		return ""
	}
	defer rdpIMEVariantClear.Call(uintptr(unsafe.Pointer(&v)))
	if v.VT != vtBstr || v.Val == 0 {
		return ""
	}
	return windows.UTF16PtrToString(*(**uint16)(unsafe.Pointer(&v.Val)))
}

func uiaElementRuntimeKey(elem *comObject) string {
	var sa uintptr
	// IUIAutomationElement::GetRuntimeId is vtable slot 4.
	hr, _, _ := syscall.SyscallN(elem.vtblSlot(4), uintptr(unsafe.Pointer(elem)), uintptr(unsafe.Pointer(&sa)))
	if int32(hr) < 0 || sa == 0 {
		return ""
	}
	defer rdpIMESafeArrayDestr.Call(sa)
	var lb, ub int32
	if hr, _, _ := rdpIMESafeArrayLBound.Call(sa, 1, uintptr(unsafe.Pointer(&lb))); int32(hr) < 0 {
		return ""
	}
	if hr, _, _ := rdpIMESafeArrayUBound.Call(sa, 1, uintptr(unsafe.Pointer(&ub))); int32(hr) < 0 || ub < lb {
		return ""
	}
	n := int(ub - lb + 1)
	if n <= 0 || n > 16 {
		return ""
	}
	var data unsafe.Pointer
	if hr, _, _ := rdpIMESafeArrayAccess.Call(sa, uintptr(unsafe.Pointer(&data))); int32(hr) < 0 || data == nil {
		return ""
	}
	defer rdpIMESafeArrayUnacc.Call(sa)
	ids := unsafe.Slice((*int32)(data), n)
	return fmt.Sprintf("r:%v", ids)
}

func uiaElementControlType(elem *comObject) (int32, bool) {
	if elem == nil {
		return 0, false
	}
	var ctrlType int32
	// get_CurrentControlType is vtable slot 21.
	hr, _, _ := syscall.SyscallN(elem.vtblSlot(21), uintptr(unsafe.Pointer(elem)), uintptr(unsafe.Pointer(&ctrlType)))
	if int32(hr) < 0 {
		return 0, false
	}
	return ctrlType, true
}

func uiaElementProcessID(elem *comObject) int32 {
	if elem == nil {
		return 0
	}
	var pid int32
	// IUIAutomationElement::get_CurrentProcessId is vtable slot 20.
	hr, _, _ := syscall.SyscallN(elem.vtblSlot(20), uintptr(unsafe.Pointer(elem)), uintptr(unsafe.Pointer(&pid)))
	if int32(hr) < 0 {
		return 0
	}
	return pid
}

func (p *uiaFocusProbe) uiaCompareElements(a, b *comObject) bool {
	if p.uia == nil || a == nil || b == nil {
		return false
	}
	var same int32
	// IUIAutomation::CompareElements is vtable slot 3.
	hr, _, _ := syscall.SyscallN(p.uia.vtblSlot(3), uintptr(unsafe.Pointer(p.uia)), uintptr(unsafe.Pointer(a)), uintptr(unsafe.Pointer(b)), uintptr(unsafe.Pointer(&same)))
	return int32(hr) >= 0 && same != 0
}

func (p *uiaFocusProbe) uiaElementFromPoint(pt win32Point) *comObject {
	elem, _ := p.uiaElementFromPointHR(pt)
	return elem
}

func (p *uiaFocusProbe) uiaElementFromPointHR(pt win32Point) (*comObject, uint32) {
	if p.uia == nil {
		return nil, 0
	}
	var elemRaw *comObject
	var hr uintptr
	// IUIAutomation::ElementFromPoint is vtable slot 7.
	if unsafe.Sizeof(uintptr(0)) == 8 {
		packed := uintptr(uint32(pt.X)) | (uintptr(uint32(pt.Y)) << 32)
		hr, _, _ = syscall.SyscallN(p.uia.vtblSlot(7), uintptr(unsafe.Pointer(p.uia)), packed, uintptr(unsafe.Pointer(&elemRaw)))
	} else {
		hr, _, _ = syscall.SyscallN(p.uia.vtblSlot(7), uintptr(unsafe.Pointer(p.uia)), uintptr(uint32(pt.X)), uintptr(uint32(pt.Y)), uintptr(unsafe.Pointer(&elemRaw)))
	}
	if int32(hr) < 0 || elemRaw == nil {
		return nil, uint32(hr)
	}
	return elemRaw, uint32(hr)
}

func uiaWalkerParent(walker, elem *comObject) *comObject {
	if walker == nil || elem == nil {
		return nil
	}
	var parentRaw *comObject
	// IUIAutomationTreeWalker::GetParentElement is vtable slot 3.
	hr, _, _ := syscall.SyscallN(walker.vtblSlot(3), uintptr(unsafe.Pointer(walker)), uintptr(unsafe.Pointer(elem)), uintptr(unsafe.Pointer(&parentRaw)))
	if int32(hr) < 0 || parentRaw == nil {
		return nil
	}
	return parentRaw
}

// isPointInFocusedElement verifies on Windows (in native DPI/window space)
// whether the tapped screen point actually hit the focused editable control
// (or a text child / compact input wrapper / placeholder overlay of it).
func (p *uiaFocusProbe) isPointInFocusedElement(focused *comObject, hasBounds bool, rc win32Rect, pt win32Point, hasPt bool) (matched bool, hitCtrlType int32) {
	if !hasPt || focused == nil || p.uia == nil {
		return false, 0
	}
	hit := p.uiaElementFromPoint(pt)
	if hit == nil {
		return false, 0
	}
	defer hit.release()

	hitCtrlType, _ = uiaElementControlType(hit)

	if p.uiaCompareElements(hit, focused) {
		return true, hitCtrlType
	}

	var walker *comObject
	var wRaw *comObject
	// IUIAutomation::get_ControlViewWalker is vtable slot 14.
	hr, _, _ := syscall.SyscallN(p.uia.vtblSlot(14), uintptr(unsafe.Pointer(p.uia)), uintptr(unsafe.Pointer(&wRaw)))
	if int32(hr) >= 0 && wRaw != nil {
		walker = wRaw
		defer walker.release()
	}

	if walker != nil {
		// 1. Walk up from hit element (e.g. clicking text/paragraph inside contenteditable).
		var hitDirectParent *comObject
		cur := hit
		ownedCur := false
		for depth := 0; depth < 6; depth++ {
			parent := uiaWalkerParent(walker, cur)
			if ownedCur {
				cur.release()
				ownedCur = false
			}
			if parent == nil {
				break
			}
			if p.uiaCompareElements(parent, focused) {
				parent.release()
				if hitDirectParent != nil {
					hitDirectParent.release()
				}
				return true, hitCtrlType
			}
			if depth == 0 {
				hitDirectParent = parent
				// Keep a separate handle only via second walk if needed; for depth > 0 we walk from hitDirectParent.
				cur = parent
				ownedCur = false // owned by hitDirectParent
			} else {
				cur = parent
				ownedCur = true
			}
		}
		if ownedCur {
			cur.release()
		}
		defer func() {
			if hitDirectParent != nil {
				hitDirectParent.release()
			}
		}()

		// 2. Walk up 2 levels from focused element:
		//    - Clicking compact wrapper container around the input box (not full Window)
		//    - Clicking a non-interactive Text/Custom placeholder sibling sharing focused's direct parent
		fParent1 := uiaWalkerParent(walker, focused)
		if fParent1 != nil {
			defer fParent1.release()
			if hitCtrlType != uiaControlTypeWindow && p.uiaCompareElements(hit, fParent1) {
				if hrc, ok := uiaElementBounds(hit); ok && (hrc.Bottom-hrc.Top) <= 280 {
					return true, hitCtrlType
				}
			}
			if hitDirectParent != nil && (hitCtrlType == uiaControlTypeText || hitCtrlType == uiaControlTypeCustom) &&
				p.uiaCompareElements(hitDirectParent, fParent1) {
				return true, hitCtrlType
			}
			fParent2 := uiaWalkerParent(walker, fParent1)
			if fParent2 != nil {
				defer fParent2.release()
				if hitCtrlType != uiaControlTypeWindow && p.uiaCompareElements(hit, fParent2) {
					if hrc, ok := uiaElementBounds(hit); ok && (hrc.Bottom-hrc.Top) <= 280 {
						return true, hitCtrlType
					}
				}
			}
		}
	}

	// 3. Same-process BoundingRectangle backup (never matches Taskbar or another app).
	focusedPID := uiaElementProcessID(focused)
	hitPID := uiaElementProcessID(hit)
	if focusedPID != 0 && hitPID == focusedPID && hasBounds && rc.Right > rc.Left && rc.Bottom > rc.Top {
		const pad = 24
		if pt.X >= rc.Left-pad && pt.X <= rc.Right+pad &&
			pt.Y >= rc.Top-pad && pt.Y <= rc.Bottom+pad {
			return true, hitCtrlType
		}
	}
	return false, hitCtrlType
}

func uiaElementBounds(elem *comObject) (win32Rect, bool) {
	var rc win32Rect
	// IUIAutomationElement::get_CurrentBoundingRectangle is vtable slot 43.
	hr, _, _ := syscall.SyscallN(elem.vtblSlot(43), uintptr(unsafe.Pointer(elem)), uintptr(unsafe.Pointer(&rc)))
	if int32(hr) < 0 || rc.Right <= rc.Left || rc.Bottom <= rc.Top {
		return win32Rect{}, false
	}
	return rc, true
}

func uiaTextRangeCaretPoint(tr *comObject) (win32Point, bool) {
	var sa uintptr
	// IUIAutomationTextRange::GetBoundingRectangles is vtable slot 10.
	hr, _, _ := syscall.SyscallN(tr.vtblSlot(10), uintptr(unsafe.Pointer(tr)), uintptr(unsafe.Pointer(&sa)))
	if int32(hr) < 0 || sa == 0 {
		return win32Point{}, false
	}
	defer rdpIMESafeArrayDestr.Call(sa)
	var lb, ub int32
	if hr, _, _ := rdpIMESafeArrayLBound.Call(sa, 1, uintptr(unsafe.Pointer(&lb))); int32(hr) < 0 {
		return win32Point{}, false
	}
	if hr, _, _ := rdpIMESafeArrayUBound.Call(sa, 1, uintptr(unsafe.Pointer(&ub))); int32(hr) < 0 || ub < lb {
		return win32Point{}, false
	}
	n := int(ub - lb + 1)
	if n < 4 || n > 64 {
		return win32Point{}, false
	}
	var data unsafe.Pointer
	if hr, _, _ := rdpIMESafeArrayAccess.Call(sa, uintptr(unsafe.Pointer(&data))); int32(hr) < 0 || data == nil {
		return win32Point{}, false
	}
	defer rdpIMESafeArrayUnacc.Call(sa)
	rects := unsafe.Slice((*float64)(data), n)
	left, top, width, height := rects[0], rects[1], rects[2], rects[3]
	if math.IsNaN(left) || math.IsNaN(top) || math.IsNaN(width) || math.IsNaN(height) ||
		math.IsInf(left, 0) || math.IsInf(top, 0) || width < 0 || height <= 0 {
		return win32Point{}, false
	}
	return win32Point{
		X: int32(math.Round(left + width/2)),
		Y: int32(math.Round(top + height/2)),
	}, true
}

func uiaElementText2Caret(elem *comObject) (active, readOnly, hasReadOnly bool, pt win32Point, hasPt bool) {
	var tp2Raw *comObject
	// IUIAutomationElement::GetCurrentPatternAs is vtable slot 14.
	hr, _, _ := syscall.SyscallN(
		elem.vtblSlot(14),
		uintptr(unsafe.Pointer(elem)),
		uintptr(uiaPatternText2),
		uintptr(unsafe.Pointer(&iidIUIAutomationTextPattern2)),
		uintptr(unsafe.Pointer(&tp2Raw)),
	)
	if int32(hr) < 0 || tp2Raw == nil {
		return false, false, false, win32Point{}, false
	}
	tp2 := tp2Raw
	defer tp2.release()

	var isActive int32
	var rangeRaw *comObject
	// IUIAutomationTextPattern2::GetCaretRange is vtable slot 10.
	hr, _, _ = syscall.SyscallN(tp2.vtblSlot(10), uintptr(unsafe.Pointer(tp2)), uintptr(unsafe.Pointer(&isActive)), uintptr(unsafe.Pointer(&rangeRaw)))
	if int32(hr) < 0 || rangeRaw == nil {
		return false, false, false, win32Point{}, false
	}
	tr := rangeRaw
	defer tr.release()
	if isActive == 0 {
		return false, false, false, win32Point{}, false
	}

	var v oleVariant
	// IUIAutomationTextRange::GetAttributeValue is vtable slot 9.
	hrAttr, _, _ := syscall.SyscallN(tr.vtblSlot(9), uintptr(unsafe.Pointer(tr)), uintptr(uiaAttrIsReadOnly), uintptr(unsafe.Pointer(&v)))
	if int32(hrAttr) >= 0 {
		if v.VT == vtBool {
			readOnly = int16(v.Val) != 0
			hasReadOnly = true
		}
		_, _, _ = rdpIMEVariantClear.Call(uintptr(unsafe.Pointer(&v)))
	}
	pt, hasPt = uiaTextRangeCaretPoint(tr)
	return true, readOnly, hasReadOnly, pt, hasPt
}

func virtualScreenRect() (x, y, w, h int32) {
	vx, _, _ := rdpIMEGetSystemMetrics.Call(smXVirtualScreen)
	vy, _, _ := rdpIMEGetSystemMetrics.Call(smYVirtualScreen)
	vw, _, _ := rdpIMEGetSystemMetrics.Call(smCXVirtualScreen)
	vh, _, _ := rdpIMEGetSystemMetrics.Call(smCYVirtualScreen)
	return int32(vx), int32(vy), int32(vw), int32(vh)
}

func caretScreenPoint(gui win32GUIThreadInfo) (win32Point, bool) {
	if gui.HwndCaret == 0 {
		return win32Point{}, false
	}
	pt := win32Point{
		X: gui.RcCaret.Left,
		Y: gui.RcCaret.Top + (gui.RcCaret.Bottom-gui.RcCaret.Top)/2,
	}
	ok, _, _ := rdpIMEClientToScreen.Call(gui.HwndCaret, uintptr(unsafe.Pointer(&pt)))
	if ok == 0 {
		return win32Point{}, false
	}
	return pt, true
}

func populateGeometry(snap *rdpFocusSnapshot, hasCaretPt bool, caretPt win32Point, hasBounds bool, rc win32Rect, vx, vy, vw, vh int32) {
	if vw <= 1 || vh <= 1 {
		return
	}
	validBounds := hasBounds && rc.Right > rc.Left && rc.Bottom > rc.Top &&
		rc.Right > vx && rc.Bottom > vy && rc.Left < vx+vw && rc.Top < vy+vh
	if validBounds {
		l := normalizeScreenCoord(rc.Left, vx, vw)
		t := normalizeScreenCoord(rc.Top, vy, vh)
		r := normalizeScreenCoord(rc.Right, vx, vw)
		b := normalizeScreenCoord(rc.Bottom, vy, vh)
		if r > l && b > t {
			snap.HasBounds = true
			snap.Left, snap.Top, snap.Right, snap.Bottom = l, t, r, b
		}
	}
	if hasCaretPt && caretPt.X >= vx && caretPt.X < vx+vw && caretPt.Y >= vy && caretPt.Y < vy+vh {
		// Guard against stale hidden Win32 carets outside the focused UIA control.
		const margin = 48
		if !validBounds || (caretPt.X >= rc.Left-margin && caretPt.X <= rc.Right+margin &&
			caretPt.Y >= rc.Top-margin && caretPt.Y <= rc.Bottom+margin) {
			snap.HasCaret = true
			snap.CaretX = normalizeScreenCoord(caretPt.X, vx, vw)
			snap.CaretY = normalizeScreenCoord(caretPt.Y, vy, vh)
		}
	}
}

type uiaElemInfo struct {
	valid          bool
	ctrlType       int32
	enabled        bool
	password       bool
	hasValue       bool
	isReadOnly     bool
	hasTextEdit    bool
	ariaRole       string
	uiaCaretActive bool
	uiaCaretRO     bool
	hasUIACaretRO  bool
	uiaCaretPt     win32Point
	hasUIACaretPt  bool
	editing        bool
	editPassword   bool
}

func inspectUIAElement(elem *comObject, hasWin32Caret bool, strictDocument bool) uiaElemInfo {
	if elem == nil {
		return uiaElemInfo{}
	}
	var ctrlType int32
	// get_CurrentControlType is vtable slot 21.
	hrCtrl, _, _ := syscall.SyscallN(elem.vtblSlot(21), uintptr(unsafe.Pointer(elem)), uintptr(unsafe.Pointer(&ctrlType)))
	if int32(hrCtrl) < 0 {
		return uiaElemInfo{}
	}
	var enabledInt int32 = 1
	// get_CurrentIsEnabled is vtable slot 28.
	_, _, _ = syscall.SyscallN(elem.vtblSlot(28), uintptr(unsafe.Pointer(elem)), uintptr(unsafe.Pointer(&enabledInt)))
	var passInt int32
	// get_CurrentIsPassword is vtable slot 35.
	_, _, _ = syscall.SyscallN(elem.vtblSlot(35), uintptr(unsafe.Pointer(elem)), uintptr(unsafe.Pointer(&passInt)))

	hasValue, _ := uiaElementBoolProp(elem, uiaPropIsValuePatternAvailable)
	isReadOnly, _ := uiaElementBoolProp(elem, uiaPropValueIsReadOnly)
	hasTextEdit, _ := uiaElementBoolProp(elem, uiaPropIsTextEditPatternAvailable)
	hasText2, _ := uiaElementBoolProp(elem, uiaPropIsTextPattern2Available)
	ariaRole := uiaElementStringProp(elem, uiaPropAriaRole)

	var uiaCaretActive, uiaCaretRO, hasUIACaretRO, hasUIACaretPt bool
	var uiaCaretPt win32Point
	if hasText2 || hasTextEdit || ctrlType == uiaControlTypeDocument || ctrlType == uiaControlTypeEdit || ctrlType == uiaControlTypeGroup || ctrlType == uiaControlTypeCustom || ctrlType == uiaControlTypePane {
		uiaCaretActive, uiaCaretRO, hasUIACaretRO, uiaCaretPt, hasUIACaretPt = uiaElementText2Caret(elem)
	}

	classifyHasValue := hasValue
	if strictDocument && ctrlType == uiaControlTypeDocument {
		// In hit-test ancestor walks, ignore URL-like ValuePattern on Document containers.
		classifyHasValue = false
	}
	editing, editPass := classifyRDPEditFocus(
		ctrlType, enabledInt != 0, passInt != 0,
		classifyHasValue, isReadOnly, hasTextEdit, hasWin32Caret,
		uiaCaretActive, uiaCaretRO, hasUIACaretRO,
		ariaRole,
	)
	return uiaElemInfo{
		valid:          true,
		ctrlType:       ctrlType,
		enabled:        enabledInt != 0,
		password:       passInt != 0,
		hasValue:       hasValue,
		isReadOnly:     isReadOnly,
		hasTextEdit:    hasTextEdit,
		ariaRole:       ariaRole,
		uiaCaretActive: uiaCaretActive,
		uiaCaretRO:     uiaCaretRO,
		hasUIACaretRO:  hasUIACaretRO,
		uiaCaretPt:     uiaCaretPt,
		hasUIACaretPt:  hasUIACaretPt,
		editing:        editing,
		editPassword:   editPass,
	}
}

type tapHitProbeResult struct {
	matchedElem   *comObject
	matchedInfo   uiaElemInfo
	hitChain      []int32
	hitHR         uint32
	hitAriaRole   string
	hitIsReadOnly bool
	hitHasTextEd  bool
	hitCaretAct   bool
}

// Only Chromium container focus needs this workaround. Explorer exposes file
// labels as Edit under ElementFromPoint even while focus remains on ListItem;
// their rename capability is not evidence of an active text editor.
func rdpTapFallbackAllowed(class string, focusedCtrl int32) bool {
	if !isChromiumWindowClass(class) {
		return false
	}
	switch focusedCtrl {
	case uiaControlTypeWindow, uiaControlTypePane, uiaControlTypeCustom, uiaControlTypeGroup, uiaControlTypeDocument:
		return true
	default:
		return false
	}
}

// Explorer can keep UIA focus on ListItem during genuine rename. Accept its
// native Edit only when the active caret belongs to that exact focused window
// and this tap is inside its actual Win32 bounds, not a virtual filename label.
func rdpNativeEditTapAllowed(class string, hasCaret bool, focus, caret uintptr, rc win32Rect, pt win32Point) bool {
	return rdpNativeEditFocused(class, hasCaret, focus, caret) &&
		rc.Right > rc.Left && rc.Bottom > rc.Top && pt.X >= rc.Left && pt.X < rc.Right && pt.Y >= rc.Top && pt.Y < rc.Bottom
}

func rdpNativeEditFocused(class string, hasCaret bool, focus, caret uintptr) bool {
	class = strings.ToLower(class)
	editClass := class == "edit" || strings.HasPrefix(class, "richedit") || strings.HasPrefix(class, "windowsforms10.edit.")
	return editClass && hasCaret && focus != 0 && focus == caret
}

// probeTapEditableElement resolves the UIA element directly under a client TAP
// and walks up to 5 ancestors via ControlViewWalker. This catches Electron/VS Code
// webview inputs where GetFocusedElement stays stuck on the outer Window (50032)
// while ElementFromPoint still reaches the tapped textbox/contenteditable node.
func (p *uiaFocusProbe) probeTapEditableElement(pt win32Point) tapHitProbeResult {
	var res tapHitProbeResult
	if p.uia == nil {
		return res
	}
	hit, hrHit := p.uiaElementFromPointHR(pt)
	res.hitHR = hrHit
	if hit == nil {
		return res
	}

	var walker *comObject
	var wRaw *comObject
	// IUIAutomation::get_ControlViewWalker is vtable slot 14.
	hr, _, _ := syscall.SyscallN(p.uia.vtblSlot(14), uintptr(unsafe.Pointer(p.uia)), uintptr(unsafe.Pointer(&wRaw)))
	if int32(hr) >= 0 && wRaw != nil {
		walker = wRaw
		defer walker.release()
	}

	cur := hit
	for depth := 0; depth < 6 && cur != nil; depth++ {
		info := inspectUIAElement(cur, false, depth > 0)
		if info.valid {
			res.hitChain = append(res.hitChain, info.ctrlType)
			if depth == 0 {
				res.hitAriaRole = info.ariaRole
				res.hitIsReadOnly = info.isReadOnly
				res.hitHasTextEd = info.hasTextEdit
				res.hitCaretAct = info.uiaCaretActive
			}
			if info.ctrlType == uiaControlTypeWindow {
				cur.release()
				return res
			}
			if info.editing {
				res.matchedElem = cur
				res.matchedInfo = info
				return res
			}
		}
		if walker == nil {
			cur.release()
			return res
		}
		parent := uiaWalkerParent(walker, cur)
		cur.release()
		cur = parent
	}
	if cur != nil {
		cur.release()
	}
	return res
}

func (p *uiaFocusProbe) queryWin32IMEAndCursor(fgWnd uintptr) (imeOpen bool, imeConv uint32, cursorIBeam bool) {
	if fgWnd != 0 && rdpIMEGetDefaultIMEWnd.Find() == nil {
		imeWnd, _, _ := rdpIMEGetDefaultIMEWnd.Call(fgWnd)
		if imeWnd != 0 {
			var openRes uintptr
			if ok, _, _ := rdpIMESendMsgTimeoutW.Call(imeWnd, wmIMEControl, imcGetOpenStat, 0, smtoAbortIfHung, 60, uintptr(unsafe.Pointer(&openRes))); ok != 0 {
				imeOpen = openRes != 0
			}
			var convRes uintptr
			if ok, _, _ := rdpIMESendMsgTimeoutW.Call(imeWnd, wmIMEControl, imcGetConvMode, 0, smtoAbortIfHung, 60, uintptr(unsafe.Pointer(&convRes))); ok != 0 {
				imeConv = uint32(convRes)
			}
		}
	}
	if p.iBeamCursor != 0 && rdpIMEGetCursorInfo.Find() == nil {
		var ci win32CursorInfo
		ci.CbSize = uint32(unsafe.Sizeof(ci))
		if ok, _, _ := rdpIMEGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci))); ok != 0 {
			cursorIBeam = ci.HCursor == p.iBeamCursor
		}
	}
	return imeOpen, imeConv, cursorIBeam
}

func lastCachedFocusEvent() uiaCachedFocusEvent {
	rdpIMEFocusEvtMu.RLock()
	ev := rdpIMEFocusEvtLast
	rdpIMEFocusEvtMu.RUnlock()
	return ev
}

func (p *uiaFocusProbe) Query() rdpFocusSnapshot {
	return p.QueryAt(win32Point{}, false)
}

func (p *uiaFocusProbe) detectSecureDesktop(fgWnd uintptr) bool {
	if isNonDefaultInputDesktop() {
		p.lastConsentFg = 0
		p.lastConsentCheck = time.Time{}
		p.lastConsentFound = false
		return true
	}
	if p.session == 0 {
		return false
	}
	now := time.Now()
	if fgWnd == 0 || fgWnd != p.lastConsentFg || p.lastConsentCheck.IsZero() || now.Sub(p.lastConsentCheck) >= 500*time.Millisecond {
		p.lastConsentFg = fgWnd
		p.lastConsentCheck = now
		p.lastConsentFound = sessionHasConsentProcess(p.session)
	}
	return p.lastConsentFound
}

// QueryAt evaluates the currently focused element and hit-tests against tapPt
// (when provided by the client's TAP packet, which works identically for RDPEI
// native touch where GetCursorPos never moves) or falls back to GetCursorPos.
func (p *uiaFocusProbe) QueryAt(tapPt win32Point, hasTapPt bool) rdpFocusSnapshot {
	fgWnd, _, _ := rdpIMEGetForegroundWnd.Call()
	if p.detectSecureDesktop(fgWnd) {
		p.stickyHitHwnd = 0
		p.stickyHitKey = ""
		_, _, vw, vh := virtualScreenRect()
		p.lastDiag = rdpIMEDiagnostics{
			UpdatedUnixMs: time.Now().UnixMilli(),
			ChannelOpen:   true,
			ScreenSize:    [2]int32{vw, vh},
			UIAListening:  uiaClientsAreListening(),
			FocusEvents:   rdpIMEFocusEvents.Load(),
			SecureDesktop: true,
			LastTap:       p.lastTapDiag,
		}
		return rdpFocusSnapshot{SecureDesktop: true}
	}

	const guiCaretBlinking = 0x00000001
	var gui win32GUIThreadInfo
	gui.CbSize = uint32(unsafe.Sizeof(gui))
	guiOK, _, _ := rdpIMEGetGUIThreadInfo.Call(0, uintptr(unsafe.Pointer(&gui)))
	hasCaret := guiOK != 0 && gui.HwndCaret != 0 &&
		((gui.Flags&guiCaretBlinking) != 0 || (gui.RcCaret.Right > gui.RcCaret.Left && gui.RcCaret.Bottom > gui.RcCaret.Top))
	fgClass := windowClassName(fgWnd)
	hwndFocusClass := windowClassName(gui.HwndFocus)
	nativeEditFocused := false
	var nativeEditBounds win32Rect
	if gui.HwndActive == fgWnd && rdpNativeEditFocused(hwndFocusClass, hasCaret, gui.HwndFocus, gui.HwndCaret) {
		if ok, _, _ := rdpIMEGetWindowRect.Call(gui.HwndFocus, uintptr(unsafe.Pointer(&nativeEditBounds))); ok != 0 {
			nativeEditFocused = nativeEditBounds.Right > nativeEditBounds.Left && nativeEditBounds.Bottom > nativeEditBounds.Top
		}
	}
	wakeState := p.wakeChromiumAccessibility(fgWnd, fgClass, false)
	vx, vy, vw, vh := virtualScreenRect()

	var cursorPt win32Point
	curOK, _, _ := rdpIMEGetCursorPos.Call(uintptr(unsafe.Pointer(&cursorPt)))
	hasCursor := curOK != 0

	probePt, hasProbePt := cursorPt, hasCursor
	if hasTapPt {
		probePt, hasProbePt = tapPt, true
	}

	var caretPt win32Point
	var hasCaretPt bool
	if hasCaret {
		caretPt, hasCaretPt = caretScreenPoint(gui)
	}

	imeOpen, imeConv, cursorIBeam := p.queryWin32IMEAndCursor(fgWnd)
	lastEvt := lastCachedFocusEvent()

	diag := rdpIMEDiagnostics{
		UpdatedUnixMs:  time.Now().UnixMilli(),
		ChannelOpen:    true,
		FGClass:        fgClass,
		HwndFocusClass: hwndFocusClass,
		HasWin32Caret:  hasCaret,
		ScreenSize:     [2]int32{vw, vh},
		UIAListening:   uiaClientsAreListening(),
		FocusEvents:    rdpIMEFocusEvents.Load(),
		EventCtrlType:  lastEvt.CtrlType,
		EventAriaRole:  lastEvt.AriaRole,
		IMEOpen:        imeOpen,
		IMEConvMode:    imeConv,
		CursorIBeam:    cursorIBeam,
		WakeAttempts:   wakeState.attempts,
		MSAAGotObj:     wakeState.msaaGotObj,
		MSAAChildren:   wakeState.msaaChildren,
		MSAAFocusVT:    wakeState.msaaFocusVT,
		RenderChildren: wakeState.renderChildren,
		LastTap:        p.lastTapDiag,
	}
	if hasCursor {
		diag.CursorPt = [2]int32{cursorPt.X, cursorPt.Y}
	}
	if hasTapPt {
		diag.LastTapPt = [2]int32{tapPt.X, tapPt.Y}
	}

	recordTap := func(focusedCtrl int32, editing, pointerIn bool, hitRes *tapHitProbeResult) {
		if !hasTapPt {
			return
		}
		var prevAck byte
		var prevID uint16
		if p.lastTapDiag != nil && p.lastTapDiag.TapPt == [2]int32{tapPt.X, tapPt.Y} && p.lastTapDiag.TapAck != 0 {
			prevAck = p.lastTapDiag.TapAck
			prevID = p.lastTapDiag.TapID
		}
		td := &rdpIMETapDiag{
			UnixMs:       diag.UpdatedUnixMs,
			TapID:        prevID,
			TapPt:        [2]int32{tapPt.X, tapPt.Y},
			FGClass:      fgClass,
			FocusedCtrl:  focusedCtrl,
			Editing:      editing,
			PointerIn:    pointerIn,
			TapAck:       prevAck,
			EventCtrl:    lastEvt.CtrlType,
			EventRole:    lastEvt.AriaRole,
			IMEOpen:      imeOpen,
			IMEConvMode:  imeConv,
			CursorIBeam:  cursorIBeam,
			MSAAGotObj:   wakeState.msaaGotObj,
			MSAAChildren: wakeState.msaaChildren,
			MSAAFocusVT:  wakeState.msaaFocusVT,
			RenderChilds: wakeState.renderChildren,
		}
		if hitRes != nil {
			td.HitChain = hitRes.hitChain
			td.HitHR = hitRes.hitHR
			td.HitAriaRole = hitRes.hitAriaRole
			td.HitIsReadOnly = hitRes.hitIsReadOnly
			td.HitHasTextEd = hitRes.hitHasTextEd
			td.HitCaretAct = hitRes.hitCaretAct
			td.HitMatchedEd = hitRes.matchedElem != nil
		}
		p.lastTapDiag = td
		diag.LastTap = td
	}

	if p.stickyHitHwnd != 0 && p.stickyHitHwnd != fgWnd {
		p.stickyHitHwnd = 0
		p.stickyHitKey = ""
	}

	if p.uia != nil {
		var elemRaw *comObject
		// IUIAutomation::GetFocusedElement is vtable slot 8.
		hr, _, _ := syscall.SyscallN(p.uia.vtblSlot(8), uintptr(unsafe.Pointer(p.uia)), uintptr(unsafe.Pointer(&elemRaw)))
		if int32(hr) >= 0 && elemRaw != nil {
			elem := elemRaw
			defer elem.release()

			info := inspectUIAElement(elem, hasCaret, false)
			if info.valid {
				snap := rdpFocusSnapshot{Editing: info.editing, Password: info.editPassword}
				var rc win32Rect
				var hasBounds bool
				var hitCtrlType int32
				var tapHitRes *tapHitProbeResult

				if info.editing {
					p.stickyHitHwnd = 0
					p.stickyHitKey = ""
					rawKey := uiaElementRuntimeKey(elem)
					if rawKey == "" {
						rawKey = fmt.Sprintf("w:%x:%d", gui.HwndFocus, info.ctrlType)
					}
					// Always bind foreground HWND so switching windows always bumps seq.
					snap.FocusKey = fmt.Sprintf("%x|%s", fgWnd, rawKey)
					rc, hasBounds = uiaElementBounds(elem)
					useCaretPt, useHasCaretPt := caretPt, hasCaretPt
					if info.hasUIACaretPt {
						useCaretPt, useHasCaretPt = info.uiaCaretPt, true
					}
					populateGeometry(&snap, useHasCaretPt, useCaretPt, hasBounds, rc, vx, vy, vw, vh)
					snap.PointerInInput, hitCtrlType = p.isPointInFocusedElement(elem, hasBounds, rc, probePt, hasProbePt)
				} else if nativeEditFocused {
					// Native rename can retain ListItem UIA focus even while its real
					// Edit owns the caret. Keep that focus after the tap-settle interval.
					snap.Editing = true
					snap.FocusKey = fmt.Sprintf("%x|native:%x", fgWnd, gui.HwndFocus)
					populateGeometry(&snap, hasCaretPt, caretPt, true, nativeEditBounds, vx, vy, vw, vh)
					snap.PointerInInput = hasProbePt && rdpNativeEditTapAllowed(hwndFocusClass, hasCaret, gui.HwndFocus, gui.HwndCaret, nativeEditBounds, probePt)
					hitCtrlType = uiaControlTypeEdit
				} else if hasTapPt && rdpTapFallbackAllowed(fgClass, info.ctrlType) {
					// When GetFocusedElement stays on a container (e.g. Electron Window 50032),
					// inspect ElementFromPoint(tapPt) and its ancestor chain directly.
					res := p.probeTapEditableElement(tapPt)
					tapHitRes = &res
					if len(res.hitChain) > 0 {
						hitCtrlType = res.hitChain[0]
					}
					if res.matchedElem != nil {
						defer res.matchedElem.release()
						snap.Editing = true
						snap.Password = res.matchedInfo.editPassword
						snap.PointerInInput = true
						rawKey := uiaElementRuntimeKey(res.matchedElem)
						if rawKey == "" {
							rawKey = fmt.Sprintf("hit:%d:%d", res.matchedInfo.ctrlType, tapPt.Y)
						}
						snap.FocusKey = fmt.Sprintf("%x|hit:%s", fgWnd, rawKey)
						rc, hasBounds = uiaElementBounds(res.matchedElem)
						useCaretPt, useHasCaretPt := caretPt, hasCaretPt
						if res.matchedInfo.hasUIACaretPt {
							useCaretPt, useHasCaretPt = res.matchedInfo.uiaCaretPt, true
						}
						populateGeometry(&snap, useHasCaretPt, useCaretPt, hasBounds, rc, vx, vy, vw, vh)
						p.stickyHitHwnd = fgWnd
						p.stickyHitKey = snap.FocusKey
						p.stickyHitPass = snap.Password
						p.stickyHitBounds = rc
						p.stickyHasBounds = hasBounds
					} else {
						p.stickyHitHwnd = 0
						p.stickyHitKey = ""
					}
				} else if p.stickyHitHwnd != 0 && p.stickyHitHwnd == fgWnd && info.ctrlType == uiaControlTypeWindow {
					// Keep the keyboard open while user types in an Electron/webview field
					// whose GetFocusedElement remains stuck on Window (50032) until they tap
					// elsewhere or switch windows.
					snap.Editing = true
					snap.Password = p.stickyHitPass
					snap.FocusKey = p.stickyHitKey
					rc, hasBounds = p.stickyHitBounds, p.stickyHasBounds
					populateGeometry(&snap, false, win32Point{}, hasBounds, rc, vx, vy, vw, vh)
				} else if info.ctrlType != uiaControlTypeWindow {
					p.stickyHitHwnd = 0
					p.stickyHitKey = ""
				}
				if info.ctrlType == uiaControlTypeWindow && isChromiumWindowClass(fgClass) {
					wakeState = p.wakeChromiumAccessibility(fgWnd, fgClass, true)
					diag.WakeAttempts = wakeState.attempts
					diag.MSAAGotObj = wakeState.msaaGotObj
					diag.MSAAChildren = wakeState.msaaChildren
					diag.MSAAFocusVT = wakeState.msaaFocusVT
					diag.RenderChildren = wakeState.renderChildren
				}
				diag.CtrlType = info.ctrlType
				diag.HitCtrlType = hitCtrlType
				diag.AriaRole = info.ariaRole
				diag.Enabled = info.enabled
				diag.HasValue = info.hasValue
				diag.IsReadOnly = info.isReadOnly
				diag.HasTextEdit = info.hasTextEdit
				diag.UIACaretActive = info.uiaCaretActive
				diag.UIACaretReadOnly = info.uiaCaretRO
				diag.HasUIACaretPt = info.hasUIACaretPt
				diag.HasBounds = snap.HasBounds
				diag.PointerInInput = snap.PointerInInput
				if hasBounds {
					diag.RawBounds = [4]int32{rc.Left, rc.Top, rc.Right, rc.Bottom}
				}
				diag.Editing = snap.Editing
				recordTap(info.ctrlType, snap.Editing, snap.PointerInInput, tapHitRes)
				p.lastDiag = diag
				return snap
			}
		}
	}

	if hasCaret {
		pointerIn := false
		if hasProbePt {
			var wnd uintptr
			if unsafe.Sizeof(uintptr(0)) == 8 {
				packed := uintptr(uint32(probePt.X)) | (uintptr(uint32(probePt.Y)) << 32)
				wnd, _, _ = rdpIMEWindowFromPoint.Call(packed)
			} else {
				wnd, _, _ = rdpIMEWindowFromPoint.Call(uintptr(uint32(probePt.X)), uintptr(uint32(probePt.Y)))
			}
			if wnd != 0 && (wnd == gui.HwndFocus || wnd == gui.HwndCaret) {
				pointerIn = true
			} else if gui.HwndFocus != 0 {
				var wrc win32Rect
				if ok, _, _ := rdpIMEGetWindowRect.Call(gui.HwndFocus, uintptr(unsafe.Pointer(&wrc))); ok != 0 {
					pointerIn = probePt.X >= wrc.Left && probePt.X <= wrc.Right &&
						probePt.Y >= wrc.Top && probePt.Y <= wrc.Bottom
				}
			}
		}
		snap := rdpFocusSnapshot{
			Editing:        true,
			PointerInInput: pointerIn,
			FocusKey:       fmt.Sprintf("%x|c:%x:%x", fgWnd, gui.HwndFocus, gui.HwndCaret),
		}
		populateGeometry(&snap, hasCaretPt, caretPt, false, win32Rect{}, vx, vy, vw, vh)
		diag.Editing = true
		diag.PointerInInput = pointerIn
		recordTap(0, true, pointerIn, nil)
		p.lastDiag = diag
		return snap
	}
	recordTap(0, false, false, nil)
	p.lastDiag = diag
	return rdpFocusSnapshot{}
}

func runRDPInputFocusMonitor(ctx context.Context, session uint32) {
	runRDPInputFocusMonitorMode(ctx, session, false)
}

func runRDPInputFocusMonitorMode(ctx context.Context, session uint32, elevatedHelper bool) {
	if session == 0 {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if !elevatedHelper && rdpIMEElevatedHelperPresent(session) {
			recordRDPIMEDiagnostics(rdpIMEDiagnostics{UpdatedUnixMs: time.Now().UnixMilli(), ChannelOpen: false})
			select {
			case <-ctx.Done():
				return
			case <-time.After(1500 * time.Millisecond):
				continue
			}
		}
		if !fileAgentSessionActive(session) || !rdpSessionIsRemote(session) {
			recordRDPIMEDiagnostics(rdpIMEDiagnostics{UpdatedUnixMs: time.Now().UnixMilli(), ChannelOpen: false})
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
				continue
			}
		}
		name := [...]byte{'c', 'a', 'l', 'i', 'm', 'e', 0}
		channel, _, _ := copyChannelOpen.Call(uintptr(session), uintptr(unsafe.Pointer(&name[0])), 0)
		if channel == 0 {
			recordRDPIMEDiagnostics(rdpIMEDiagnostics{UpdatedUnixMs: time.Now().UnixMilli(), ChannelOpen: false})
			select {
			case <-ctx.Done():
				return
			case <-time.After(1500 * time.Millisecond):
				continue
			}
		}
		serveRDPInputFocusChannel(ctx, session, channel, elevatedHelper)
		_, _, _ = copyChannelClose.Call(channel)
		recordRDPIMEDiagnostics(rdpIMEDiagnostics{UpdatedUnixMs: time.Now().UnixMilli(), ChannelOpen: false})
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func serveRDPInputFocusChannel(ctx context.Context, session uint32, channel uintptr, elevatedHelper bool) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	probe := newUIAFocusProbe()
	probe.session = session
	defer probe.Close()

	var tracker rdpIMETracker
	var readBuf [256]byte

	type pendingTapState struct {
		active  bool
		settled bool
		id      uint16
		pt      win32Point
		at      time.Time
	}
	var pendingTap pendingTapState
	var captionCapable bool
	var captionProbe rdpCaptionProbe
	var captionSentAt time.Time
	var lastCaption rdpCaptionLayout

	writePacket := func(pkt []byte) bool {
		var written uint32
		ok, _, _ := copyChannelWrite.Call(channel, uintptr(unsafe.Pointer(&pkt[0])), uintptr(len(pkt)), uintptr(unsafe.Pointer(&written)))
		return ok != 0 && written == uint32(len(pkt))
	}

	stepOnce := func() bool {
		useTap := pendingTap.active && time.Since(pendingTap.at) <= rdpIMETapSettleLimit
		if !useTap && pendingTap.active {
			pendingTap.active = false
		}
		var snap rdpFocusSnapshot
		if useTap {
			snap = probe.QueryAt(pendingTap.pt, true)
		} else {
			snap = probe.Query()
		}
		var tapAck byte
		if useTap && !pendingTap.settled && snap.Editing && snap.PointerInInput {
			tapAck = byte(pendingTap.id)
			if tapAck == 0 {
				tapAck = 1
			}
			pendingTap.settled = true
		}
		pkt, changed := tracker.StepWithAck(snap, tapAck)
		var captions rdpCaptionLayout
		if captionCapable {
			captions = captionProbe.query()
			changed = changed || captions != lastCaption || time.Since(captionSentAt) >= 500*time.Millisecond
		}
		diag := probe.lastDiag
		diag.CaptionCapable = captionCapable
		diag.CaptionMinimize = captions.Minimize
		diag.CaptionClose = captions.Close
		diag.Seq = tracker.seq
		diag.TapAck = tapAck
		if useTap && probe.lastTapDiag != nil {
			probe.lastTapDiag.TapID = pendingTap.id
			if tapAck != 0 {
				probe.lastTapDiag.TapAck = tapAck
			}
			diag.LastTap = probe.lastTapDiag
		}
		recordRDPIMEDiagnostics(diag)
		if changed {
			// Tracker returns an empty packet when only metadata changed.
			if captionCapable {
				pkt = encodeRDPIMEEvent(snap, tracker.seq, tapAck)
				captionSentAt = time.Now()
				lastCaption = captions
				return writePacket(encodeRDPCaptionPacket(pkt, captions))
			}
			return writePacket(pkt[:])
		}
		return true
	}

	if !stepOnce() {
		return
	}

	checks := 0
	for {
		if ctx.Err() != nil {
			return
		}
		var readLen uint32
		ok, _, err := copyChannelRead.Call(channel, 60, uintptr(unsafe.Pointer(&readBuf[0])), uintptr(len(readBuf)), uintptr(unsafe.Pointer(&readLen)))
		if ok != 0 && readLen >= rdpIMETapPacketSize {
			// Process the latest complete 8-byte tap packet if multiple arrived together.
			for off := 0; off+rdpIMETapPacketSize <= int(readLen); off += rdpIMETapPacketSize {
				if rdpCaptionCapabilities(readBuf[off : off+rdpIMETapPacketSize]) {
					captionCapable = true
					continue
				}
				if req, valid := decodeRDPIMETap(readBuf[off : off+rdpIMETapPacketSize]); valid {
					vx, vy, vw, vh := virtualScreenRect()
					if pt, okPt := denormalizeScreenPoint(req.NormX, req.NormY, vx, vy, vw, vh); okPt {
						pendingTap = pendingTapState{
							active:  true,
							settled: false,
							id:      req.TapID,
							pt:      pt,
							at:      time.Now(),
						}
					}
				}
			}
			// Give Windows / Electron / Chrome a short beat to dispatch the touch/click focus.
			select {
			case <-ctx.Done():
				return
			case <-time.After(35 * time.Millisecond):
			}
			if !stepOnce() {
				return
			}
			continue
		}
		if ok == 0 && err != windows.ERROR_IO_INCOMPLETE && err != windows.ERROR_TIMEOUT && err != windows.WAIT_TIMEOUT {
			return
		}
		checks++
		if checks%16 == 0 {
			if !fileAgentSessionActive(session) || !rdpSessionIsRemote(session) {
				return
			}
			if !elevatedHelper && rdpIMEElevatedHelperPresent(session) {
				// Yield the calime channel cleanly to the UIAccess helper launched by the service.
				return
			}
		}
		if !stepOnce() {
			return
		}
	}
}
