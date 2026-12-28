package macremote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// GuardLabel is the on-demand LaunchAgent that runs the guard.
const GuardLabel = "net.calabi.remote-guard"

// ConsoleUID returns the uid of the user logged in at the console.
func ConsoleUID() (int, error) {
	fi, err := os.Stat("/dev/console")
	if err != nil {
		return 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Uid == 0 {
		return 0, ErrNoConsoleUser
	}
	return int(st.Uid), nil
}

type launchctlLauncher struct{ label string }

// NewLauncher starts the guard with `launchctl kickstart` in the console user's session.
func NewLauncher(label string) Launcher { return launchctlLauncher{label: label} }

func (l launchctlLauncher) Start(ctx context.Context) error {
	uid, err := ConsoleUID()
	if err != nil {
		return err
	}
	out, err := exec.CommandContext(ctx, "/bin/launchctl", "kickstart", "-k", fmt.Sprintf("gui/%d/%s", uid, l.label)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl kickstart: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

// Nudge implements Nudger: without -k launchd leaves a running or starting process alone.
func (l launchctlLauncher) Nudge(ctx context.Context) error {
	uid, err := ConsoleUID()
	if err != nil {
		return err
	}
	return exec.CommandContext(ctx, "/bin/launchctl", "kickstart", fmt.Sprintf("gui/%d/%s", uid, l.label)).Run()
}

type pmsetLocker struct{}

// NewLocker locks by putting the display to sleep, which locks when the password is
// required immediately (Preflight checks that).
func NewLocker() Locker { return pmsetLocker{} }

func (pmsetLocker) LockNow() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "/usr/bin/pmset", "displaysleepnow").CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("pmset displaysleepnow: %w", ctx.Err())
		}
		return fmt.Errorf("pmset displaysleepnow: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

func (pmsetLocker) Preflight() error {
	// Usually instant; in a session that has only just logged in it has taken more than 5 s.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/sysadminctl", "-screenLock", "status").CombinedOutput()
	if ctx.Err() != nil {
		// No answer is not an answer: right after a login this can take longer than usual.
		return fmt.Errorf("sysadminctl -screenLock status: %w", ctx.Err())
	}
	if err != nil {
		return fmt.Errorf("sysadminctl -screenLock status: %w", err)
	}
	return ParseScreenLockStatus(string(out))
}

// NewListen returns the Listen function for the guard socket: a Unix socket at path that
// only the console user can connect to. ownerUID < 0 means "the console user".
func NewListen(path string, ownerUID func() (int, error)) func() (net.Listener, error) {
	return func() (net.Listener, error) {
		uid, err := ownerUID()
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
		_ = os.Remove(path)
		ln, err := net.Listen("unix", path)
		if err != nil {
			return nil, err
		}
		if err := os.Chmod(path, 0o600); err != nil {
			ln.Close()
			return nil, err
		}
		if os.Getuid() == 0 {
			if err := os.Chown(path, uid, -1); err != nil {
				ln.Close()
				return nil, err
			}
		}
		return ln, nil
	}
}

type peerChecker struct {
	exe    string
	uid    func() (int, error)
	verify PIDVerifier // nil: path only
}

// NewPeerChecker accepts only a connection from the console user's process whose
// executable is exe and, when the daemon can tell how, whose code signature is the agent's
// (see VerifierForDaemon).
func NewPeerChecker(exe string, uid func() (int, error)) PeerChecker {
	v, _ := VerifierForDaemon()
	return peerChecker{exe: exe, uid: uid, verify: v}
}

// NewPeerCheckerWith is NewPeerChecker with an explicit signature verifier (nil: path only).
func NewPeerCheckerWith(exe string, uid func() (int, error), v PIDVerifier) PeerChecker {
	return peerChecker{exe: exe, uid: uid, verify: v}
}

var (
	verifierOnce sync.Once
	verifierV    PIDVerifier
	verifierMode VerifierMode
)

// VerifierForDaemon works out, once, how the agent's signature is checked: against the Team ID
// of this daemon's own signature, else against DevRequirementEnv, else not at all (path only).
func VerifierForDaemon() (PIDVerifier, VerifierMode) {
	verifierOnce.Do(func() {
		info := ""
		if exe, err := os.Executable(); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			out, _ := execRunner(ctx, "/usr/bin/codesign", "-dv", "--verbose=2", exe)
			cancel()
			info = string(out)
		}
		v, mode, err := ChooseVerifier(info, os.Getenv, nil)
		if err != nil { // a Team ID we cannot trust: refuse everything rather than fall back
			v, mode = SignatureVerifier{}, ModeTeam
		}
		if sv, ok := v.(SignatureVerifier); ok {
			v = &KnownCode{Full: sv}
		}
		verifierV, verifierMode = v, mode
	})
	return verifierV, verifierMode
}

func (p peerChecker) Check(conn net.Conn) error {
	_, err := p.CheckTimed(conn)
	return err
}

// CheckTimed is Check and says how long the code signature took.
func (p peerChecker) CheckTimed(conn net.Conn) (PeerTimes, error) {
	var t PeerTimes
	err := p.checkProcess(conn, &t)
	return t, err
}

func (p peerChecker) checkProcess(conn net.Conn, t *PeerTimes) error {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("not a unix connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return err
	}
	var cred *unix.Xucred
	var pid int
	var inner, tokenErr error
	var token auditToken
	if err := raw.Control(func(fd uintptr) {
		cred, inner = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		if inner != nil {
			return
		}
		pid, inner = unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
		token, tokenErr = peerToken(int(fd))
	}); err != nil {
		return err
	}
	if inner != nil {
		return inner
	}
	want, err := p.uid()
	if err != nil {
		return err
	}
	if int(cred.Uid) != want {
		return fmt.Errorf("the peer runs as uid %d, not the console user %d", cred.Uid, want)
	}
	got, err := executablePath(pid)
	if err != nil {
		return err
	}
	if !samePath(got, p.exe) {
		return fmt.Errorf("the peer runs %s, not the guard", got)
	}
	if p.verify != nil {
		began := time.Now()
		var err error
		if k, ok := p.verify.(*KnownCode); ok {
			var known bool
			known, err = k.VerifyPeer(pid, func() (PeerCode, error) {
				if tokenErr != nil {
					return PeerCode{}, tokenErr
				}
				if token.pid() != pid {
					return PeerCode{}, errors.New("the audit token is another process's")
				}
				return codeOf(token)
			})
			t.Known = KnownMiss
			if known {
				t.Known = KnownHit
			}
		} else {
			err = p.verify.Verify(pid)
		}
		t.Signature = time.Since(began)
		if err != nil {
			return err
		}
	}
	return nil
}

func samePath(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	return ra == rb
}

// executablePath reads the process's executable path from kern.procargs2.
func executablePath(pid int) (string, error) {
	buf, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return "", err
	}
	if len(buf) < 5 {
		return "", errors.New("short procargs")
	}
	rest := buf[4:] // skip argc
	end := bytes.IndexByte(rest, 0)
	if end <= 0 {
		return "", errors.New("no executable path in procargs")
	}
	return string(rest[:end]), nil
}
