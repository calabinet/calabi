//go:build windows

package session

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	modSas      = windows.NewLazySystemDLL("sas.dll")
	procSendSAS = modSas.NewProc("SendSAS")

	modAdvapi32    = windows.NewLazySystemDLL("advapi32.dll")
	procLogonUserW = modAdvapi32.NewProc("LogonUserW")

	modWtsapi32                     = windows.NewLazySystemDLL("wtsapi32.dll")
	procWTSQuerySessionInformationW = modWtsapi32.NewProc("WTSQuerySessionInformationW")
	procWTSFreeMemory               = modWtsapi32.NewProc("WTSFreeMemory")
	procWTSQueryUserToken           = modWtsapi32.NewProc("WTSQueryUserToken")

	modUserenv                  = windows.NewLazySystemDLL("userenv.dll")
	procCreateEnvironmentBlock  = modUserenv.NewProc("CreateEnvironmentBlock")
	procDestroyEnvironmentBlock = modUserenv.NewProc("DestroyEnvironmentBlock")
)

const (
	wtsCurrentServerHandle = 0
	wtsSessionInfoEx       = 25

	// WTS_CONNECTSTATE_CLASS values (WtsApi32.h)
	wtsStateActive       = 0
	wtsStateConnected    = 1
	wtsStateConnectQuery = 2
	wtsStateShadow       = 3
	wtsStateDisconnected = 4

	// WTS_SESSIONSTATE_* values (WtsApi32.h, Windows 8 / Server 2012+)
	wtsSessionStateLock    = 0
	wtsSessionStateUnlock  = 1
	wtsSessionStateUnknown = -1
)

// SessionLockState distinguishes confirmed locked, no-logged-in-user Winlogon/disconnected,
// active unlocked, and transitional states (e.g. Fast User Switching / ConnectQuery).
type SessionLockState string

const (
	SessionLockUnknown       SessionLockState = "unknown"
	SessionLockConfirmed     SessionLockState = "locked"
	SessionLockDisconnected  SessionLockState = "disconnected"
	SessionLockNoActiveUser  SessionLockState = "no_active_user"
	SessionLockUnlocked      SessionLockState = "unlocked"
	SessionLockTransitioning SessionLockState = "transitioning"
)

// IsSafeToReleaseShield reports whether no unlocked interactive desktop is exposed.
func (s SessionLockState) IsSafeToReleaseShield() bool {
	return s == SessionLockConfirmed || s == SessionLockNoActiveUser
}

// wtsInfoExLevel1Header matches the leading fields of WTSINFOEX_LEVEL1_W in WtsApi32.h
// (WINSTATIONNAME_LENGTH=32, USERNAME_LENGTH=20, DOMAIN_LENGTH=17).
// LogonTime forces 8-byte struct alignment matching C LARGE_INTEGER.
type wtsInfoExLevel1Header struct {
	SessionId      uint32
	SessionState   uint32
	SessionFlags   int32
	WinStationName [33]uint16
	UserName       [21]uint16
	DomainName     [18]uint16
	_              uint32
	LogonTime      int64
}

// wtsInfoExW matches the leading fields of WTSINFOEXW (DWORD Level + 4-byte pad + WTSINFOEX_LEVEL_W).
type wtsInfoExW struct {
	Level uint32
	_     uint32
	Data  wtsInfoExLevel1Header
}

// QuerySessionLockState queries Windows Terminal Services for the exact lock/activity state of sessionID.
func QuerySessionLockState(sessionID uint32) (SessionLockState, error) {
	var buf unsafe.Pointer // allocated by the call
	var bytesReturned uint32
	r1, _, callErr := procWTSQuerySessionInformationW.Call(
		wtsCurrentServerHandle,
		uintptr(sessionID),
		wtsSessionInfoEx,
		uintptr(unsafe.Pointer(&buf)),
		uintptr(unsafe.Pointer(&bytesReturned)),
	)
	if r1 == 0 {
		return SessionLockUnknown, fmt.Errorf("WTSQuerySessionInformationW(session=%d): %w", sessionID, callErr)
	}
	defer procWTSFreeMemory.Call(uintptr(buf))

	if buf == nil || uintptr(bytesReturned) < unsafe.Sizeof(wtsInfoExW{}) {
		return SessionLockUnknown, fmt.Errorf("WTSQuerySessionInformationW returned short buffer (%d bytes)", bytesReturned)
	}
	info := (*wtsInfoExW)(buf)
	if info.Level != 1 {
		return SessionLockUnknown, fmt.Errorf("unexpected WTSINFOEXW level %d", info.Level)
	}
	hasUser := info.Data.UserName[0] != 0
	switch info.Data.SessionState {
	case wtsStateActive:
		switch info.Data.SessionFlags {
		case wtsSessionStateLock:
			return SessionLockConfirmed, nil
		case wtsSessionStateUnlock:
			return SessionLockUnlocked, nil
		default:
			return SessionLockUnknown, nil
		}
	case wtsStateDisconnected:
		return SessionLockDisconnected, nil
	case wtsStateConnected:
		if !hasUser {
			// Console sitting at Winlogon welcome screen with no logged-in user.
			return SessionLockNoActiveUser, nil
		}
		if info.Data.SessionFlags == wtsSessionStateLock {
			return SessionLockConfirmed, nil
		}
		return SessionLockTransitioning, nil
	case wtsStateConnectQuery, wtsStateShadow:
		return SessionLockTransitioning, nil
	default:
		return SessionLockTransitioning, nil
	}
}

// QuerySessionLocked reports whether sessionID is confirmed locked.
func QuerySessionLocked(sessionID uint32) (bool, error) {
	st, err := QuerySessionLockState(sessionID)
	if err != nil {
		return false, err
	}
	return st == SessionLockConfirmed, nil
}

// IsRunningInSession0 reports whether the current process is executing in Windows Session 0
// (i.e. as Calabi Client Service under LocalSystem).
func IsRunningInSession0() bool {
	var sid uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &sid); err != nil {
		return false
	}
	return sid == 0
}

// ensureSoftwareSASPolicy enables Windows' SoftwareSASGeneration policy for services (bit 0)
// so sas.dll!SendSAS(FALSE) is accepted on Windows Server / Win10 / Win11 without silent drops.
func ensureSoftwareSASPolicy() {
	k, _, err := registry.CreateKey(
		registry.LOCAL_MACHINE,
		`SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`,
		registry.QUERY_VALUE|registry.SET_VALUE,
	)
	if err != nil {
		return
	}
	defer k.Close()
	val, _, err := k.GetIntegerValue("SoftwareSASGeneration")
	if err != nil || (val&1) == 0 {
		_ = k.SetDWordValue("SoftwareSASGeneration", uint32(val|1))
	}
}

// SendSAS triggers the Windows Secure Attention Sequence (Ctrl+Alt+Del).
// Must be invoked from a LocalSystem service; automatically ensures SoftwareSASGeneration allows services.
func SendSAS() error {
	if err := procSendSAS.Find(); err != nil {
		return fmt.Errorf("sas.dll SendSAS unavailable: %w", err)
	}
	ensureSoftwareSASPolicy()
	// SendSAS(BOOL AsUser): FALSE indicates caller is a service.
	procSendSAS.Call(0)
	return nil
}

// VerifyLocalAccount validates local/domain password credentials via LogonUserW (LOGON32_LOGON_NETWORK).
// Note: Windows Hello PIN / passwordless accounts cannot be verified with LogonUserW.
func VerifyLocalAccount(_ context.Context, account, password string) (bool, error) {
	if account == "" {
		return false, nil
	}
	domain := "."
	user := account
	if idx := strings.IndexByte(account, '\\'); idx > 0 {
		domain = account[:idx]
		user = account[idx+1:]
	} else if strings.Contains(account, "@") {
		domain = ""
	}
	uPtr, err := windows.UTF16PtrFromString(user)
	if err != nil {
		return false, err
	}
	var dPtr *uint16
	if domain != "" {
		dPtr, err = windows.UTF16PtrFromString(domain)
		if err != nil {
			return false, err
		}
	}
	pPtr, err := windows.UTF16PtrFromString(password)
	if err != nil {
		return false, err
	}
	var token windows.Token
	const logon32LogonNetwork = 3
	const logon32ProviderDefault = 0
	r1, _, callErr := procLogonUserW.Call(
		uintptr(unsafe.Pointer(uPtr)),
		uintptr(unsafe.Pointer(dPtr)),
		uintptr(unsafe.Pointer(pPtr)),
		logon32LogonNetwork,
		logon32ProviderDefault,
		uintptr(unsafe.Pointer(&token)),
	)
	if r1 == 0 {
		if callErr == windows.ERROR_LOGON_FAILURE || callErr == windows.ERROR_ACCOUNT_RESTRICTION {
			return false, nil
		}
		return false, callErr
	}
	_ = token.Close()
	return true, nil
}

// NamedPipeAgentStarter creates a per-session Named Pipe with strict ACL and spawns
// calabi-win-remote-host.exe inside the active Console Session (or current session when UseConsoleSession=false).
type NamedPipeAgentStarter struct {
	ExePath           string
	UseConsoleSession bool     // true in Session 0 LocalSystem service; false in local user dev/test
	ExtraArgs         []string // e.g., ["--synthetic"] for headless/RDP integration tests
	// SecurityDescriptor defaults to "D:(A;;GA;;;SY)" (LocalSystem only) when UseConsoleSession=true,
	// or "" (current user default DACL) when UseConsoleSession=false.
	SecurityDescriptor string
}

func randomPipeName() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return `\\.\pipe\calabi-win-remote-` + hex.EncodeToString(b[:])
}

func (s *NamedPipeAgentStarter) Start(ctx context.Context, opts AgentStartOptions) (AgentLink, error) {
	if s.ExePath == "" {
		return nil, fmt.Errorf("winremote: host agent ExePath is empty")
	}
	pipePath := randomPipeName()
	sddl := s.SecurityDescriptor
	if sddl == "" && s.UseConsoleSession {
		// Strict LocalSystem-only ACL (prevents non-SYSTEM processes from connecting to the session pipe).
		sddl = "D:(A;;GA;;;SY)"
	}
	ln, err := winio.ListenPipe(pipePath, &winio.PipeConfig{
		SecurityDescriptor: sddl,
		InputBufferSize:    1 << 20,
		OutputBufferSize:   1 << 20,
	})
	if err != nil {
		return nil, fmt.Errorf("ListenPipe(%s): %w", pipePath, err)
	}

	args := []string{"--pipe", pipePath}
	if opts.Privacy {
		args = append(args, "--privacy")
	}
	if opts.Audio {
		args = append(args, "--audio")
	}
	if opts.GammaRestartPending {
		args = append(args, "--gamma-restart-pending")
	}
	if opts.SignedIn {
		args = append(args, "--signed-in")
	}
	if opts.DisplayWidth > 0 && opts.DisplayHeight > 0 {
		args = append(args, "--display-size", fmt.Sprintf("%dx%d", opts.DisplayWidth, opts.DisplayHeight))
		if opts.DisplayHz != 0 {
			args = append(args, "--display-hz", fmt.Sprint(opts.DisplayHz))
		}
		if opts.DisplayScale != 0 {
			args = append(args, "--display-scale", fmt.Sprint(opts.DisplayScale))
		}
	}
	args = append(args, s.ExtraArgs...)

	var killProc, releaseProc func()
	var waitProc func() bool
	if s.UseConsoleSession {
		hProc, err := spawnInActiveConsoleSession(s.ExePath, args)
		if err != nil {
			_ = ln.Close()
			return nil, err
		}
		waitProc = func() bool {
			status, err := windows.WaitForSingleObject(hProc, 5000)
			return err == nil && status == windows.WAIT_OBJECT_0
		}
		releaseProc = func() { _ = windows.CloseHandle(hProc) }
		killProc = func() {
			_ = windows.TerminateProcess(hProc, 0)
			_ = windows.CloseHandle(hProc)
		}
	} else {
		cmd := exec.Command(s.ExePath, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if err := cmd.Start(); err != nil {
			_ = ln.Close()
			return nil, fmt.Errorf("start agent %s: %w", s.ExePath, err)
		}
		waitProc = func() bool {
			h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(cmd.Process.Pid))
			if err != nil {
				return false
			}
			defer windows.CloseHandle(h)
			status, err := windows.WaitForSingleObject(h, 5000)
			return err == nil && status == windows.WAIT_OBJECT_0
		}
		releaseProc = func() { _ = cmd.Process.Release() }
		killProc = func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
				_, _ = cmd.Process.Wait()
			}
		}
	}

	// Accept single connection from the spawned host agent within ctx deadline.
	type acceptRes struct {
		conn net.Conn
		err  error
	}
	ch := make(chan acceptRes, 1)
	go func() {
		c, aerr := ln.Accept()
		ch <- acceptRes{conn: c, err: aerr}
	}()

	select {
	case res := <-ch:
		_ = ln.Close()
		if res.err != nil {
			killProc()
			return nil, fmt.Errorf("accept agent pipe: %w", res.err)
		}
		link := NewStreamAgentLink(res.conn, func() {
			finishCaptureProcess(opts.Privacy, waitProc, releaseProc, killProc)
		})
		link.onDetach = releaseProc
		link.onRetire = func() { finishCaptureProcess(false, waitProc, releaseProc, killProc) }
		return link, nil
	case <-ctx.Done():
		_ = ln.Close()
		killProc()
		return nil, fmt.Errorf("waiting for host agent pipe connect: %w", ctx.Err())
	}
}

func spawnInActiveConsoleSession(exePath string, args []string) (windows.Handle, error) {
	sessionID := windows.WTSGetActiveConsoleSessionId()
	if sessionID == 0xFFFFFFFF {
		return 0, fmt.Errorf("WTSGetActiveConsoleSessionId returned 0xFFFFFFFF")
	}
	return spawnInSession(sessionID, exePath, args)
}

func spawnInSession(sessionID uint32, exePath string, args []string) (windows.Handle, error) {
	var procToken windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &procToken); err != nil {
		return 0, fmt.Errorf("OpenProcessToken: %w", err)
	}
	defer procToken.Close()

	var dupToken windows.Token
	if err := windows.DuplicateTokenEx(
		procToken,
		windows.TOKEN_ALL_ACCESS,
		nil,
		windows.SecurityImpersonation,
		windows.TokenPrimary,
		&dupToken,
	); err != nil {
		return 0, fmt.Errorf("DuplicateTokenEx: %w", err)
	}
	defer dupToken.Close()

	sidBytes := (*[4]byte)(unsafe.Pointer(&sessionID))[:]
	if err := windows.SetTokenInformation(dupToken, windows.TokenSessionId, &sidBytes[0], uint32(len(sidBytes))); err != nil {
		return 0, fmt.Errorf("SetTokenInformation(TokenSessionId=%d): %w", sessionID, err)
	}

	var cmdParts []string
	cmdParts = append(cmdParts, syscall.EscapeArg(exePath))
	for _, a := range args {
		cmdParts = append(cmdParts, syscall.EscapeArg(a))
	}
	cmdLine, err := windows.UTF16PtrFromString(strings.Join(cmdParts, " "))
	if err != nil {
		return 0, err
	}
	desktop, err := windows.UTF16PtrFromString(`winsta0\default`)
	if err != nil {
		return 0, err
	}

	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = desktop
	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(
		dupToken,
		nil,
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
		return 0, fmt.Errorf("CreateProcessAsUser(session=%d): %w", sessionID, err)
	}
	_ = windows.CloseHandle(pi.Thread)
	return pi.Process, nil
}

// NamedPipeUserHelperStarter spawns calabi-win-remote-host.exe --user-helper strictly under
// the logged-in interactive console user's token (never SYSTEM) with a per-session dual-principal
// Named Pipe ACL (LocalSystem + that user's SID).
type NamedPipeUserHelperStarter struct {
	ExePath            string
	UseConsoleSession  bool
	ExtraArgs          []string
	SecurityDescriptor string
	// Command replaces the host's --user-helper arguments, for a helper built into another program.
	Command []string
	// Elevated runs the helper with the console user's elevated token when UAC split it. Only for
	// the read-only focus helper: a medium process cannot wake the accessibility tree of an
	// application running as administrator, so every tap in it reads as "not a text field".
	Elevated bool
}

type consoleUserLink struct {
	AgentLink
	sid uint32
}

func (l *consoleUserLink) consoleUnlocked() bool {
	if windows.WTSGetActiveConsoleSessionId() != l.sid {
		return false
	}
	state, err := QuerySessionLockState(l.sid)
	return err == nil && state == SessionLockUnlocked
}

func (s *NamedPipeUserHelperStarter) StartUserHelper(ctx context.Context, opts UserHelperOptions) (AgentLink, error) {
	if s.ExePath == "" {
		return nil, fmt.Errorf("winremote: user helper ExePath is empty")
	}
	pipePath := randomPipeName()
	var userToken windows.Token
	var sessionID uint32
	sddl := s.SecurityDescriptor
	if s.UseConsoleSession {
		sessionID = windows.WTSGetActiveConsoleSessionId()
		if sessionID == 0xFFFFFFFF {
			return nil, ErrNoInteractiveUser
		}
		st, err := QuerySessionLockState(sessionID)
		if err != nil || st != SessionLockUnlocked {
			return nil, ErrNoInteractiveUser
		}
		r1, _, callErr := procWTSQueryUserToken.Call(uintptr(sessionID), uintptr(unsafe.Pointer(&userToken)))
		if r1 == 0 {
			if callErr == windows.ERROR_NO_TOKEN || callErr == windows.ERROR_NOT_LOGGED_ON {
				return nil, ErrNoInteractiveUser
			}
			return nil, fmt.Errorf("WTSQueryUserToken(session=%d): %w", sessionID, callErr)
		}
		defer userToken.Close()
		if sddl == "" {
			tu, err := userToken.GetTokenUser()
			if err != nil || tu == nil || tu.User.Sid == nil {
				return nil, fmt.Errorf("GetTokenUser(session=%d): %w", sessionID, err)
			}
			// Only LocalSystem (daemon) and the exact logged-in console user may open the helper pipe.
			sddl = "D:P(A;;GA;;;SY)(A;;GA;;;" + tu.User.Sid.String() + ")"
		}
	}

	ln, err := winio.ListenPipe(pipePath, &winio.PipeConfig{
		SecurityDescriptor: sddl,
		InputBufferSize:    1 << 20,
		OutputBufferSize:   1 << 20,
	})
	if err != nil {
		return nil, fmt.Errorf("ListenPipe(user-helper %s): %w", pipePath, err)
	}

	args := []string{"--user-helper", "--pipe", pipePath}
	if len(s.Command) > 0 {
		args = append(append([]string(nil), s.Command...), "--pipe", pipePath)
	}
	if opts.Files {
		args = append(args, "--files")
	}
	args = append(args, s.ExtraArgs...)

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		_ = ln.Close()
		return nil, err
	}
	spawnToken := userToken
	if s.Elevated && userToken != 0 {
		if elevated, ok := elevatedTokenOf(userToken); ok {
			defer elevated.Close()
			spawnToken = elevated
		}
	}
	hProc, err := spawnAsOrdinaryUser(spawnToken, s.ExePath, args, job)
	if err != nil {
		windows.CloseHandle(job)
		_ = ln.Close()
		return nil, err
	}
	killProc := func() {
		// Allow graceful clipboard cleanup before closing the entire process tree.
		_, _ = windows.WaitForSingleObject(hProc, 300)
		_ = windows.CloseHandle(job)
		_ = windows.CloseHandle(hProc)
	}

	type acceptRes struct {
		conn net.Conn
		err  error
	}
	ch := make(chan acceptRes, 1)
	go func() {
		c, aerr := ln.Accept()
		ch <- acceptRes{conn: c, err: aerr}
	}()

	select {
	case res := <-ch:
		_ = ln.Close()
		if res.err != nil {
			killProc()
			return nil, fmt.Errorf("accept user helper pipe: %w", res.err)
		}
		link := NewStreamAgentLink(res.conn, killProc)
		if s.UseConsoleSession {
			return &consoleUserLink{AgentLink: link, sid: sessionID}, nil
		}
		return link, nil
	case <-ctx.Done():
		_ = ln.Close()
		killProc()
		return nil, fmt.Errorf("waiting for user helper pipe connect: %w", ctx.Err())
	}
}

// elevatedTokenOf returns the other half of a UAC split token as a primary token. A standard user
// has none, and keeps the ordinary one.
func elevatedTokenOf(user windows.Token) (windows.Token, bool) {
	var kind, n uint32
	const typeLimited = 3 // TokenElevationTypeLimited
	if err := windows.GetTokenInformation(user, windows.TokenElevationType, (*byte)(unsafe.Pointer(&kind)), 4, &n); err != nil || kind != typeLimited {
		return 0, false
	}
	linked, err := user.GetLinkedToken()
	if err != nil {
		return 0, false
	}
	defer linked.Close()
	var primary windows.Token
	if err := windows.DuplicateTokenEx(linked, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenPrimary, &primary); err != nil {
		return 0, false
	}
	return primary, true
}

func spawnAsOrdinaryUser(userToken windows.Token, exePath string, args []string, job windows.Handle) (windows.Handle, error) {
	var cmdParts []string
	cmdParts = append(cmdParts, syscall.EscapeArg(exePath))
	for _, a := range args {
		cmdParts = append(cmdParts, syscall.EscapeArg(a))
	}
	cmdLine, err := windows.UTF16PtrFromString(strings.Join(cmdParts, " "))
	if err != nil {
		return 0, err
	}
	desktop, err := windows.UTF16PtrFromString(`winsta0\default`)
	if err != nil {
		return 0, err
	}
	var envBlock *uint16
	var flags uint32 = windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED
	if userToken != 0 {
		if r1, _, _ := procCreateEnvironmentBlock.Call(uintptr(unsafe.Pointer(&envBlock)), uintptr(userToken), 0); r1 != 0 && envBlock != nil {
			defer procDestroyEnvironmentBlock.Call(uintptr(unsafe.Pointer(envBlock)))
			flags |= windows.CREATE_UNICODE_ENVIRONMENT
		}
	}
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = desktop
	var pi windows.ProcessInformation
	if userToken == 0 {
		// Interactive daemon and synthetic tests inherit the caller's environment.
		err = windows.CreateProcess(nil, cmdLine, nil, nil, false, flags, nil, nil, &si, &pi)
	} else {
		err = windows.CreateProcessAsUser(userToken, nil, cmdLine, nil, nil, false, flags, envBlock, nil, &si, &pi)
	}
	if err != nil {
		return 0, fmt.Errorf("start ordinary user helper: %w", err)
	}
	defer windows.CloseHandle(pi.Thread)
	err = windows.AssignProcessToJobObject(job, pi.Process)
	if err == nil {
		_, err = windows.ResumeThread(pi.Thread)
	}
	if err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Process)
		return 0, err
	}
	return pi.Process, nil
}

// ConsoleSessionLocker locks the active Windows console workstation and verifies that the target
// session actually transitioned to the locked state before returning.
type ConsoleSessionLocker struct {
	FromSession0 bool
}

func (l ConsoleSessionLocker) targetSessionID() (uint32, error) {
	if l.FromSession0 {
		sid := windows.WTSGetActiveConsoleSessionId()
		if sid == 0xFFFFFFFF {
			return 0, fmt.Errorf("WTSGetActiveConsoleSessionId returned 0xFFFFFFFF")
		}
		return sid, nil
	}
	var sid uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &sid); err != nil {
		return 0, err
	}
	return sid, nil
}

type boundConsoleLocker struct {
	ConsoleSessionLocker
	sid uint32
}

func (l ConsoleSessionLocker) bindConsole() (Locker, error) {
	sid, err := l.targetSessionID()
	return boundConsoleLocker{l, sid}, err
}

func (b boundConsoleLocker) consoleSessionChanged() bool {
	if !b.FromSession0 {
		return false
	}
	cur := windows.WTSGetActiveConsoleSessionId()
	return cur != 0xFFFFFFFF && cur != b.sid
}

func (b boundConsoleLocker) consoleSession() uint32 { return b.sid }

func (b boundConsoleLocker) safeToRelease() bool {
	state, err := QuerySessionLockState(b.sid)
	return err == nil && state.IsSafeToReleaseShield()
}

func (b boundConsoleLocker) LockNow(ctx context.Context) error {
	if b.consoleSessionChanged() {
		if st, err := QuerySessionLockState(b.sid); err != nil || st == SessionLockNoActiveUser {
			// Original temporary Winlogon session was destroyed during console handoff
			// (e.g. Fast User Switching or reconnecting an existing RDP user session to Console).
			// Lock the newly active console session instead of leaving it unconfirmed.
			return b.ConsoleSessionLocker.LockNow(ctx)
		}
	}
	return b.lockSession(ctx, b.sid)
}

func (l ConsoleSessionLocker) LockNow(ctx context.Context) error {
	sid, err := l.targetSessionID()
	if err != nil {
		return err
	}
	return l.lockSession(ctx, sid)
}

func (l ConsoleSessionLocker) lockSession(ctx context.Context, targetSID uint32) error {
	if st, err := QuerySessionLockState(targetSID); err == nil {
		if st == SessionLockConfirmed {
			return nil
		}
		if st == SessionLockNoActiveUser {
			return errNoActiveUser
		}
	}
	if l.FromSession0 {
		if windows.WTSGetActiveConsoleSessionId() != targetSID {
			return fmt.Errorf("console changed before locking session %d", targetSID)
		}
		hProc, err := spawnInActiveConsoleSession("rundll32.exe", []string{"user32.dll,LockWorkStation"})
		if err != nil {
			return err
		}
		defer windows.CloseHandle(hProc)
		waitMs := uint32(1500)
		if dl, ok := ctx.Deadline(); ok {
			if rem := time.Until(dl); rem > 0 && rem < 1500*time.Millisecond {
				waitMs = uint32(rem.Milliseconds())
			}
		}
		_, _ = windows.WaitForSingleObject(hProc, waitMs)
	} else {
		user32 := windows.NewLazySystemDLL("user32.dll")
		lockFn := user32.NewProc("LockWorkStation")
		r1, _, err := lockFn.Call()
		if r1 == 0 {
			return err
		}
	}

	// LockWorkStation is asynchronous: poll WTS session state until confirmed locked
	// (do NOT treat transitional states like Fast User Switching as locked).
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	lastState := SessionLockUnknown
	for {
		if st, err := QuerySessionLockState(targetSID); err == nil {
			lastState = st
			if st == SessionLockNoActiveUser {
				return errNoActiveUser
			}
			if st == SessionLockConfirmed {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("workstation lock not confirmed for session %d (last_state=%s): %w", targetSID, lastState, ctx.Err())
		case <-ticker.C:
		}
	}
}
