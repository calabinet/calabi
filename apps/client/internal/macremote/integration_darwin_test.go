//go:build darwin && macintegration

package macremote

import (
	"context"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Run on a Mac against the real guard:
//
//	GOOS=darwin go test -tags macintegration -c -o macremote.test ./apps/client/internal/macremote
//	CALABI_IT_EXE=<.../calabi-guard> CALABI_IT_SOCKET=/tmp/guardint.sock ./macremote.test -test.v
//
// The on-demand LaunchAgent net.calabi.remote-guard must already be bootstrapped for the
// console user and start the same executable with the same --socket.

type recordingLocker struct {
	inner                Locker
	mu                   sync.Mutex
	calledAt, returnedAt time.Time
	calls                int
}

func (r *recordingLocker) LockNow() error {
	r.mu.Lock()
	r.calls++
	r.calledAt = time.Now()
	r.mu.Unlock()
	err := r.inner.LockNow()
	r.mu.Lock()
	r.returnedAt = time.Now()
	r.mu.Unlock()
	return err
}

func (r *recordingLocker) snapshot() (calls int, calledAt, returnedAt time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls, r.calledAt, r.returnedAt
}
func (r *recordingLocker) Preflight() error { return r.inner.Preflight() }

func itController(t *testing.T) (*Controller, *recordingLocker) {
	exe, sock := os.Getenv("CALABI_IT_EXE"), os.Getenv("CALABI_IT_SOCKET")
	if exe == "" || sock == "" {
		t.Skip("CALABI_IT_EXE and CALABI_IT_SOCKET are not set")
	}
	locker := &recordingLocker{inner: NewLocker()}
	return New(Config{
		Listen:   NewListen(sock, ConsoleUID),
		Launcher: NewLauncher(GuardLabel),
		Locker:   locker,
		Peer:     NewPeerChecker(exe, ConsoleUID),
		Logger:   slog.Default(),
	}), locker
}

func TestIntegrationPreflight(t *testing.T) {
	if err := NewLocker().Preflight(); err != nil {
		t.Fatalf("preflight: %v", err)
	}
}

func TestIntegrationSession(t *testing.T) {
	ctl, locker := itController(t)
	t0 := time.Now()
	if err := ctl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Logf("armed %s after the launch request", time.Since(t0))
	time.Sleep(4 * time.Second) // two heartbeats go by
	if ctl.State() != StateArmed {
		t.Fatalf("state = %s", ctl.State())
	}
	if err := ctl.Stop(); err != nil {
		t.Fatal(err)
	}
	if calls, _, _ := locker.snapshot(); calls != 0 {
		t.Fatalf("a normal stop locked the screen %d time(s)", calls)
	}
}

func TestIntegrationGuardKilled(t *testing.T) {
	ctl, locker := itController(t)
	if err := ctl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1 * time.Second)
	out, err := exec.Command("/usr/bin/pgrep", "-f", "calabi-guard").Output()
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.Fields(string(out))[0])
	if err != nil {
		t.Fatal(err)
	}
	killed := time.Now()
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(3 * time.Second)
	for {
		if _, _, returned := locker.snapshot(); !returned.IsZero() {
			break
		}
		select {
		case <-deadline:
			t.Fatal("the screen was not locked after the guard was killed")
		case <-time.After(time.Millisecond):
		}
	}
	calls, called, returned := locker.snapshot()
	t.Logf("lock calls %d; kill -> LockNow called: %s; kill -> pmset returned: %s", calls, called.Sub(killed), returned.Sub(killed))
}

// TestIntegrationPeerSignature connects the same peer (Apple's own nc) twice: the path and uid
// checks pass in both cases, so only the signature requirement decides. A requirement the
// peer satisfies lets it in; the agent's requirement keeps it out.
func TestIntegrationPeerSignature(t *testing.T) {
	dir, err := os.MkdirTemp("", "sig")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	uid := func() (int, error) { return os.Getuid(), nil }
	try := func(v PIDVerifier) error {
		cmd := exec.Command("/usr/bin/nc", "-U", sock)
		in, _ := cmd.StdinPipe()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { in.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }()
		conn, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		return NewPeerCheckerWith("/usr/bin/nc", uid, v).Check(conn)
	}
	if err := try(nil); err != nil {
		t.Fatalf("path only: %v", err)
	}
	if err := try(SignatureVerifier{Requirement: "anchor apple"}); err != nil {
		t.Fatalf("a requirement the peer meets: %v", err)
	}
	req, _ := RequirementFor("AB12CD34EF")
	if err := try(SignatureVerifier{Requirement: req}); err == nil {
		t.Fatal("a process that is not the agent was let in")
	}
}

// The kernel must name the same code hash for a running program as codesign does for its file,
// and stop answering for the token once the process has ended.
func TestIntegrationKernelCodeHash(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cmd := exec.Command("/usr/bin/nc", "-U", sock)
	in, _ := cmd.StdinPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	raw, _ := conn.(*net.UnixConn).SyscallConn()
	var token auditToken
	_ = raw.Control(func(fd uintptr) { token, err = peerToken(int(fd)) })
	if err != nil || token.pid() != cmd.Process.Pid {
		t.Fatalf("token of %d, want %d: %v", token.pid(), cmd.Process.Pid, err)
	}
	began := time.Now()
	code, err := codeOf(token)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v in %v", code, time.Since(began))
	out, err := exec.Command("/usr/bin/codesign", "-d", "--verbose=4", "/usr/bin/nc").CombinedOutput()
	if want, ok := cdHashFromCodesign(string(out)); err != nil || !ok || code.CDHash != want {
		t.Fatalf("kernel %q, codesign %q, %v", code.CDHash, want, err)
	}
	in.Close()
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if _, err := codeOf(token); err == nil {
		t.Fatal("still answered for a process that ended")
	}
}
