package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"os/user"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	rdpIMEDiagShmSize  = 8192
	rdpIMEDiagShmMagic = 0x43494D45 // "CIME"
	rdpIMEDiagShmHdr   = 12         // magic(4) + seq(4) + len(4)
)

var (
	rdpIMESvcWTS         = windows.NewLazySystemDLL("wtsapi32.dll")
	rdpIMESvcWTSEnumSess = rdpIMESvcWTS.NewProc("WTSEnumerateSessionsW")

	rdpIMEShmMu      sync.Mutex
	rdpIMEShmHandle  windows.Handle
	rdpIMEShmView    uintptr
	rdpIMEShmSeq     uint32
	rdpIMEShmSession uint32

	rdpIMEProcInfoOnce sync.Once
	rdpIMEProcUIAccess bool
	rdpIMEProcIntRID   uint32

	rdpIMEIsElevatedHelper atomic.Bool
)

type wtsSessionInfoW struct {
	SessionID      uint32
	WinStationName *uint16
	State          uint32
}

func rdpIMEElevatedEventName(session uint32) string {
	return fmt.Sprintf(`Local\Calabi.RDPIME.Elevated.v1.%d`, session)
}

func rdpIMEDiagMapName(session uint32) string {
	return fmt.Sprintf(`Local\Calabi.RDPIME.Diag.v1.%d`, session)
}

func currentProcessUIAccessAndIntegrity() (bool, uint32) {
	rdpIMEProcInfoOnce.Do(func() {
		var tok windows.Token
		if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
			return
		}
		defer tok.Close()

		var uiAccess uint32
		var outLen uint32
		if err := windows.GetTokenInformation(tok, windows.TokenUIAccess, (*byte)(unsafe.Pointer(&uiAccess)), 4, &outLen); err == nil {
			rdpIMEProcUIAccess = uiAccess != 0
		}

		var need uint32
		_ = windows.GetTokenInformation(tok, windows.TokenIntegrityLevel, nil, 0, &need)
		if need > 0 && need < 4096 {
			buf := make([]byte, need)
			if err := windows.GetTokenInformation(tok, windows.TokenIntegrityLevel, &buf[0], need, &need); err == nil {
				tml := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&buf[0]))
				if tml.Label.Sid != nil {
					// The SID resides inside this GetTokenInformation buffer. Read
					// its subauthorities through that allocation: native SID accessor
					// wrappers return interior Go addresses as uintptr, losing their
					// allocation provenance under checkptr.
					base := uintptr(unsafe.Pointer(&buf[0]))
					sid := uintptr(unsafe.Pointer(tml.Label.Sid))
					if sid >= base && sid-base <= uintptr(len(buf)-8) {
						offset := int(sid - base)
						count := int(buf[offset+1])
						end := offset + 8 + 4*count
						if buf[offset] == 1 && count > 0 && end <= len(buf) {
							rdpIMEProcIntRID = binary.LittleEndian.Uint32(buf[end-4 : end])
						}
					}
				}
			}
		}
	})
	return rdpIMEProcUIAccess, rdpIMEProcIntRID
}

func rdpIMESharedSecurityAttributes(sid string) (*windows.SecurityAttributes, error) {
	// Owner + SYSTEM full access, Medium mandatory label (No-Write-Up) so
	// Medium-integrity `mesh files --background` can read/sync the elevated
	// helper's presence event and diagnostics without being able to overwrite them.
	sddl := "D:P(A;;GA;;;SY)(A;;GA;;;" + sid + ")S:(ML;;NW;;;ME)"
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		// Fallback without SACL on restricted environments.
		sd, err = windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;" + sid + ")")
		if err != nil {
			return nil, err
		}
	}
	sa := &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}
	return sa, nil
}

func rdpIMEElevatedHelperPresent(session uint32) bool {
	if session == 0 {
		return false
	}
	name, err := windows.UTF16PtrFromString(rdpIMEElevatedEventName(session))
	if err != nil {
		return false
	}
	h, err := windows.OpenEvent(windows.SYNCHRONIZE, false, name)
	if err != nil || h == 0 {
		return false
	}
	_ = windows.CloseHandle(h)
	return true
}

func openRDPIMEDiagWriter(session uint32, sid string) {
	sa, err := rdpIMESharedSecurityAttributes(sid)
	if err != nil {
		return
	}
	name, err := windows.UTF16PtrFromString(rdpIMEDiagMapName(session))
	if err != nil {
		return
	}
	h, err := windows.CreateFileMapping(windows.InvalidHandle, sa, windows.PAGE_READWRITE, 0, rdpIMEDiagShmSize, name)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return
	}
	if h == 0 {
		return
	}
	view, err := windows.MapViewOfFile(h, windows.FILE_MAP_WRITE, 0, 0, rdpIMEDiagShmSize)
	if err != nil {
		_ = windows.CloseHandle(h)
		return
	}
	rdpIMEShmMu.Lock()
	rdpIMEShmHandle = h
	rdpIMEShmView = view
	rdpIMEShmSession = session
	rdpIMEShmMu.Unlock()
}

func closeRDPIMEDiagWriter() {
	rdpIMEShmMu.Lock()
	if rdpIMEShmView != 0 {
		_ = windows.UnmapViewOfFile(rdpIMEShmView)
		rdpIMEShmView = 0
	}
	if rdpIMEShmHandle != 0 {
		_ = windows.CloseHandle(rdpIMEShmHandle)
		rdpIMEShmHandle = 0
	}
	rdpIMEShmSession = 0
	rdpIMEShmMu.Unlock()
}

// rdpIMEMappedViewBytes interprets the address returned by MapViewOfFile.
// This is OS-owned memory, never a Go pointer hidden in a uintptr. Reinterpret
// the native address representation once; callers keep the mapping open while
// using the slice and derive offsets from its typed base.
func rdpIMEMappedViewBytes(address uintptr) []byte {
	base := *(*unsafe.Pointer)(unsafe.Pointer(&address))
	return unsafe.Slice((*byte)(base), rdpIMEDiagShmSize)
}

func publishRDPIMEDiagShared(d rdpIMEDiagnostics) {
	rdpIMEShmMu.Lock()
	defer rdpIMEShmMu.Unlock()
	if rdpIMEShmView == 0 {
		return
	}
	raw, err := json.Marshal(d)
	if err != nil || len(raw) > rdpIMEDiagShmSize-rdpIMEDiagShmHdr {
		return
	}
	buf := rdpIMEMappedViewBytes(rdpIMEShmView)
	// Odd sequence while writing, even sequence once complete (lock-free seqlock).
	rdpIMEShmSeq += 2
	seqPtr := (*uint32)(unsafe.Pointer(&buf[4]))
	atomic.StoreUint32(seqPtr, rdpIMEShmSeq-1)
	binary.LittleEndian.PutUint32(buf[0:4], rdpIMEDiagShmMagic)
	binary.LittleEndian.PutUint32(buf[8:12], uint32(len(raw)))
	copy(buf[rdpIMEDiagShmHdr:], raw)
	atomic.StoreUint32(seqPtr, rdpIMEShmSeq)
}

func readRDPIMEDiagShared() (rdpIMEDiagnostics, bool) {
	var session uint32
	if windows.ProcessIdToSessionId(uint32(os.Getpid()), &session) != nil || session == 0 {
		return rdpIMEDiagnostics{}, false
	}
	name, err := windows.UTF16PtrFromString(rdpIMEDiagMapName(session))
	if err != nil {
		return rdpIMEDiagnostics{}, false
	}
	k32 := windows.NewLazySystemDLL("kernel32.dll")
	openMap := k32.NewProc("OpenFileMappingW")
	hRaw, _, _ := openMap.Call(windows.FILE_MAP_READ, 0, uintptr(unsafe.Pointer(name)))
	if hRaw == 0 {
		return rdpIMEDiagnostics{}, false
	}
	h := windows.Handle(hRaw)
	defer windows.CloseHandle(h)

	view, err := windows.MapViewOfFile(h, windows.FILE_MAP_READ, 0, 0, rdpIMEDiagShmSize)
	if err != nil {
		return rdpIMEDiagnostics{}, false
	}
	defer windows.UnmapViewOfFile(view)

	buf := rdpIMEMappedViewBytes(view)
	seqPtr := (*uint32)(unsafe.Pointer(&buf[4]))
	for attempt := 0; attempt < 3; attempt++ {
		s1 := atomic.LoadUint32(seqPtr)
		if s1 == 0 || s1&1 != 0 {
			time.Sleep(time.Millisecond)
			continue
		}
		if binary.LittleEndian.Uint32(buf[0:4]) != rdpIMEDiagShmMagic {
			return rdpIMEDiagnostics{}, false
		}
		n := binary.LittleEndian.Uint32(buf[8:12])
		if n == 0 || int(n) > rdpIMEDiagShmSize-rdpIMEDiagShmHdr {
			return rdpIMEDiagnostics{}, false
		}
		snap := make([]byte, n)
		copy(snap, buf[rdpIMEDiagShmHdr:rdpIMEDiagShmHdr+n])
		s2 := atomic.LoadUint32(seqPtr)
		if s1 == s2 {
			var d rdpIMEDiagnostics
			if json.Unmarshal(snap, &d) == nil {
				return d, true
			}
			return rdpIMEDiagnostics{}, false
		}
	}
	return rdpIMEDiagnostics{}, false
}

// runRDPIMEAgent runs the read-only UIA/calime focus monitor inside an active
// interactive RDP session. When spawned by the Calabi LocalSystem service with
// TokenUIAccess=1 and MediumPlus integrity, it can inspect elevated (Admin)
// windows such as Admin Antigravity/VS Code/Terminal without holding admin rights.
func runRDPIMEAgent(_ []string) int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	var session uint32
	if err := windows.ProcessIdToSessionId(uint32(os.Getpid()), &session); err != nil || session == 0 {
		return 1
	}
	account, err := user.Current()
	if err != nil || account == nil || account.Uid == "" {
		return 1
	}

	sa, err := rdpIMESharedSecurityAttributes(account.Uid)
	if err != nil {
		return 1
	}
	evName, err := windows.UTF16PtrFromString(rdpIMEElevatedEventName(session))
	if err != nil {
		return 1
	}
	evHandle, err := windows.CreateEvent(sa, 1, 1, evName)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if evHandle != 0 {
			_ = windows.CloseHandle(evHandle)
		}
		return 0
	}
	if err != nil || evHandle == 0 {
		return 1
	}
	defer windows.CloseHandle(evHandle)

	rdpIMEIsElevatedHelper.Store(true)
	openRDPIMEDiagWriter(session, account.Uid)
	defer closeRDPIMEDiagWriter()

	runRDPInputFocusMonitorMode(ctx, session, true)
	return 0
}

func enableProcessPrivileges(names ...string) {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok); err != nil {
		return
	}
	defer tok.Close()
	for _, name := range names {
		pName, err := windows.UTF16PtrFromString(name)
		if err != nil {
			continue
		}
		var luid windows.LUID
		if err := windows.LookupPrivilegeValue(nil, pName, &luid); err != nil {
			continue
		}
		tp := windows.Tokenprivileges{
			PrivilegeCount: 1,
			Privileges: [1]windows.LUIDAndAttributes{{
				Luid:       luid,
				Attributes: windows.SE_PRIVILEGE_ENABLED,
			}},
		}
		_ = windows.AdjustTokenPrivileges(tok, false, &tp, 0, nil, nil)
	}
}

func enumerateActiveRemoteRDPSessions() []uint32 {
	if rdpIMESvcWTSEnumSess.Find() != nil {
		return nil
	}
	const wtsActive = 0
	var ptr *wtsSessionInfoW
	var count uint32
	ok, _, _ := rdpIMESvcWTSEnumSess.Call(0, 0, 1, uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&count)))
	if ok == 0 || ptr == nil || count == 0 {
		return nil
	}
	defer fileAgentWTSFree.Call(uintptr(unsafe.Pointer(ptr)))

	sessions := unsafe.Slice(ptr, count)
	var out []uint32
	for _, s := range sessions {
		if s.SessionID != 0 && s.State == wtsActive && rdpSessionIsRemote(s.SessionID) {
			out = append(out, s.SessionID)
		}
	}
	return out
}

func spawnRDPIMEAgentInSession(exePath string, sessionID uint32) (windows.Handle, uint32, error) {
	var userTok windows.Token
	if err := windows.WTSQueryUserToken(sessionID, &userTok); err != nil {
		return 0, 0, fmt.Errorf("WTSQueryUserToken(%d): %w", sessionID, err)
	}
	defer userTok.Close()

	// When the logged-in user has a UAC split token, WTSQueryUserToken returns
	// the filtered Medium (0x2000) token. UIA cross-process COM calls against
	// High-integrity (0x3000) Admin windows require High integrity (0x3000),
	// because MediumPlus (0x2100) is still blocked by Mandatory Integrity Control
	// on cross-process UIA providers. Prefer the user's linked elevated token
	// when present, still scoped strictly to this read-only UIA helper.
	baseTok := userTok
	var linkedTok windows.Token
	var outLen uint32
	if err := windows.GetTokenInformation(
		userTok,
		windows.TokenLinkedToken,
		(*byte)(unsafe.Pointer(&linkedTok)),
		uint32(unsafe.Sizeof(linkedTok)),
		&outLen,
	); err == nil && linkedTok != 0 {
		defer linkedTok.Close()
		baseTok = linkedTok
	}

	var dupTok windows.Token
	if err := windows.DuplicateTokenEx(
		baseTok,
		windows.MAXIMUM_ALLOWED,
		nil,
		windows.SecurityImpersonation,
		windows.TokenPrimary,
		&dupTok,
	); err != nil {
		return 0, 0, fmt.Errorf("DuplicateTokenEx(%d): %w", sessionID, err)
	}
	defer dupTok.Close()

	var uiAccess uint32 = 1
	if err := windows.SetTokenInformation(dupTok, windows.TokenUIAccess, (*byte)(unsafe.Pointer(&uiAccess)), 4); err != nil {
		slog.Warn("rdp-ime supervisor: SetTokenInformation(TokenUIAccess) failed", "session", sessionID, "err", err)
	}
	if baseTok == userTok {
		// Non-split account: raise integrity to High (S-1-16-12288 / 0x3000) so
		// cross-process UIA reads can inspect elevated windows cleanly.
		if highSid, err := windows.StringToSid("S-1-16-12288"); err == nil {
			sidLen := highSid.Len()
			hdrSize := int(unsafe.Sizeof(windows.Tokenmandatorylabel{}))
			buf := make([]byte, hdrSize+sidLen)
			sidDst := unsafe.Pointer(&buf[hdrSize])
			copy(buf[hdrSize:], unsafe.Slice((*byte)(unsafe.Pointer(highSid)), sidLen))
			tml := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&buf[0]))
			tml.Label.Sid = (*windows.SID)(sidDst)
			tml.Label.Attributes = windows.SE_GROUP_INTEGRITY
			if err := windows.SetTokenInformation(dupTok, windows.TokenIntegrityLevel, &buf[0], uint32(len(buf))); err != nil {
				slog.Warn("rdp-ime supervisor: SetTokenInformation(TokenIntegrityLevel) failed", "session", sessionID, "err", err)
			}
		}
	}

	appPtr, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return 0, 0, err
	}
	cmdLine, err := windows.UTF16PtrFromString(`"` + exePath + `" rdp-ime-agent`)
	if err != nil {
		return 0, 0, err
	}
	desktopPtr, err := windows.UTF16PtrFromString(`winsta0\default`)
	if err != nil {
		return 0, 0, err
	}

	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = desktopPtr
	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(
		dupTok,
		appPtr,
		cmdLine,
		nil,
		nil,
		false,
		windows.CREATE_NO_WINDOW,
		nil,
		nil,
		&si,
		&pi,
	); err != nil {
		return 0, 0, fmt.Errorf("CreateProcessAsUser(%d): %w", sessionID, err)
	}
	_ = windows.CloseHandle(pi.Thread)
	return pi.Process, pi.ProcessId, nil
}

type managedRDPIMEHelper struct {
	handle  windows.Handle
	pid     uint32
	started time.Time
}

func (h *managedRDPIMEHelper) alive() bool {
	if h == nil || h.handle == 0 {
		return false
	}
	ev, err := windows.WaitForSingleObject(h.handle, 0)
	return err == nil && ev == uint32(windows.WAIT_TIMEOUT)
}

func (h *managedRDPIMEHelper) stop() {
	if h == nil || h.handle == 0 {
		return
	}
	if h.alive() {
		_ = windows.TerminateProcess(h.handle, 0)
		_, _ = windows.WaitForSingleObject(h.handle, 1500)
	}
	_ = windows.CloseHandle(h.handle)
	h.handle = 0
}

// startWindowsRDPIMESupervisor runs inside the Windows SCM LocalSystem service
// and supervises a per-session read-only TokenUIAccess helper for active remote
// RDP sessions. Closes the returned channel once all child helpers have exited.
func startWindowsRDPIMESupervisor(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		exePath, err := os.Executable()
		if err != nil || exePath == "" {
			return
		}
		enableProcessPrivileges(
			"SeTcbPrivilege",
			"SeAssignPrimaryTokenPrivilege",
			"SeIncreaseQuotaPrivilege",
		)

		helpers := make(map[uint32]*managedRDPIMEHelper)
		lastSpawn := make(map[uint32]time.Time)
		defer func() {
			for sid, h := range helpers {
				h.stop()
				delete(helpers, sid)
			}
		}()

		reconcile := func() {
			activeList := enumerateActiveRemoteRDPSessions()
			activeSet := make(map[uint32]bool, len(activeList))
			for _, sid := range activeList {
				activeSet[sid] = true
			}
			for sid, h := range helpers {
				if !activeSet[sid] || !h.alive() {
					h.stop()
					delete(helpers, sid)
				}
			}
			now := time.Now()
			for _, sid := range activeList {
				if _, ok := helpers[sid]; ok {
					continue
				}
				if prev, ok := lastSpawn[sid]; ok && now.Sub(prev) < 3*time.Second {
					continue
				}
				lastSpawn[sid] = now
				handle, pid, serr := spawnRDPIMEAgentInSession(exePath, sid)
				if serr != nil {
					slog.Warn("rdp-ime supervisor: failed to launch helper", "session", sid, "err", serr)
					continue
				}
				helpers[sid] = &managedRDPIMEHelper{handle: handle, pid: pid, started: now}
				slog.Info("rdp-ime supervisor: launched UIAccess helper", "session", sid, "pid", pid)
			}
		}

		reconcile()
		ticker := time.NewTicker(1500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				reconcile()
			}
		}
	}()
	return done
}
