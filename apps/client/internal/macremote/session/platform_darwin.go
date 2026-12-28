package session

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"github.com/calabinet/calabi/apps/client/internal/macremote"
)

// Locations of the remote-control agent (tools/mac-remote-agent) inside the installed app.
// CALABI_MAC_REMOTE_APP overrides the app path for development builds.
const (
	defaultAgentApp = "/Applications/Calabi.app/Contents/MacOS/CalabiRemoteAgent.app"
	captureLabel    = "net.calabi.remote-capture"
	checkLabel      = "net.calabi.remote-check"
	defaultRunDir   = "/var/run/calabi"
)

// SettingsPath is where the owner's choice is kept.
func SettingsPath() string { return "/Library/Application Support/Calabi/mac-remote.json" }

func agentApp() string {
	if v := os.Getenv("CALABI_MAC_REMOTE_APP"); v != "" {
		return v
	}
	return defaultAgentApp
}

// Platform is everything the manager needs from macOS.
type Platform struct {
	NewGuard  func(helloWait time.Duration) Guard
	Capture   Capture
	Locker    macremote.Locker
	Readiness *Readiness
	OpenPane  func(ctx context.Context, pane string) error
	Confirm   func(context.Context) (bool, error)
	Display   DisplayKeeper
	// Blackout holds the physical displays black from outside any login session.
	Blackout func() (release func(), err error)
	// LoginLayout describes the physical displays for the login window mode.
	LoginLayout func() (json.RawMessage, error)
	// The login window option.
	ConfirmLogin      func(context.Context) (bool, error)
	DialScreenSharing func() (net.Conn, error)
	LoginWatcher      LoginWatcher
	// ConsoleUID is the user at the console, for the check that only the user who switched
	// remote control on is ever covered or captured.
	ConsoleUID func() (int, error)
	// Verify checks an account and password against the account directory.
	Verify func(ctx context.Context, account, password string) (bool, error)
	// WarmAgents checks the agents' code signatures ahead of a hand-over.
	WarmAgents func(ctx context.Context)
}

// NewPlatform wires the real guard controller, capture process, lock and confirmation box.
func NewPlatform(logger *slog.Logger) Platform {
	return NewPlatformAt(logger, agentApp(), defaultRunDir, macremote.NewLocker())
}

// NewPlatformAt is NewPlatform with the agent app, the directory of the two local sockets
// and the locker chosen by the caller (tests use their own).
func NewPlatformAt(logger *slog.Logger, app, runDir string, locker macremote.Locker) Platform {
	if logger != nil {
		switch _, mode := macremote.VerifierForDaemon(); mode {
		case macremote.ModeTeam:
			logger.Info("mac remote: the agent's code signature is checked against this daemon's Team ID")
		case macremote.ModeDev:
			logger.Warn("mac remote: development build, the agent's code signature is checked against " + macremote.DevRequirementEnv)
		default:
			logger.Warn("mac remote: no signature check of the agent (this daemon has no Team ID); only the executable path is checked")
		}
	}
	guardSocket, captureSocket, checkSocket := runDir+"/guard.sock", runDir+"/capture.sock", runDir+"/check.sock"
	return Platform{
		Locker: locker,
		Readiness: &Readiness{
			OSVersion:  osVersion,
			ScreenLock: locker.Preflight,
			Permissions: &SocketChecker{
				Listen:   macremote.NewListen(checkSocket, macremote.ConsoleUID),
				Launcher: macremote.NewLauncher(checkLabel),
				Peer:     macremote.NewPeerChecker(app+"/Contents/MacOS/calabi-capture", macremote.ConsoleUID),
			},
		},
		OpenPane:          openPane,
		Confirm:           confirmDialog,
		Display:           displayKeeper{},
		Blackout:          func() (func(), error) { return startBlackout(app) },
		LoginLayout:       func() (json.RawMessage, error) { return loginLayout(app) },
		ConfirmLogin:      confirmLoginDialog,
		DialScreenSharing: DialScreenSharing,
		LoginWatcher:      darwinLoginWatcher{},
		ConsoleUID:        macremote.ConsoleUID,
		WarmAgents:        agentWarmer(logger, app),
		Verify: func(ctx context.Context, account, password string) (bool, error) {
			return verifyWithAgent(ctx, app, account, password)
		},
		NewGuard: func(helloWait time.Duration) Guard {
			return macremote.New(macremote.Config{
				Listen:       macremote.NewListen(guardSocket, macremote.ConsoleUID),
				Launcher:     macremote.NewLauncher(macremote.GuardLabel),
				Locker:       locker,
				Peer:         macremote.NewPeerChecker(app+"/Contents/MacOS/calabi-guard", macremote.ConsoleUID),
				Logger:       logger,
				HelloTimeout: helloWait,
			})
		},
		Capture: &SocketCapture{
			Listen:   macremote.NewListen(captureSocket, macremote.ConsoleUID),
			Launcher: macremote.NewLauncher(captureLabel),
			Peer:     macremote.NewPeerChecker(app+"/Contents/MacOS/calabi-capture", macremote.ConsoleUID),
			// Right after a login a launch has taken over 6 s; kickstart -k on the next try
			// would kill the one that was about to connect.
			ConnectTimeout: 15 * time.Second,
		},
	}
}

// agentWarmer gives the agents' files the full signature check while there is time for it, so that
// the processes of a hand-over are recognized by their code hash (macremote.KnownCode). It returns
// at once when they were checked recently; a failure only means the full check later.
func agentWarmer(logger *slog.Logger, app string) func(context.Context) {
	v, _ := macremote.VerifierForDaemon()
	known, ok := v.(*macremote.KnownCode)
	if !ok {
		return nil // this build checks no signature
	}
	if logger == nil {
		logger = slog.Default()
	}
	known.Logger = logger
	var busy atomic.Bool
	return func(ctx context.Context) {
		if !busy.CompareAndSwap(false, true) {
			return
		}
		defer busy.Store(false)
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		for _, name := range []string{"calabi-guard", "calabi-capture"} {
			began := time.Now()
			checked, err := known.CheckFile(ctx, app+"/Contents/MacOS/"+name)
			ms := time.Since(began).Milliseconds()
			switch {
			case err != nil:
				logger.Warn("mac remote control: agent signature not checked ahead of time", "agent", name, "ms", ms, "err", err)
			case checked:
				logger.Info("mac remote control: agent signature checked ahead of time", "agent", name, "ms", ms)
			}
		}
	}
}

// confirmDialog asks the person at the Mac, in their own session, whether this Mac may be
// controlled remotely while nobody is there. Closing the box, cancelling or ignoring it
// for two minutes all mean no.
func confirmDialog(ctx context.Context) (bool, error) {
	return confirmWith(ctx, `要允许你的其他设备在无人值守时远程控制这台 Mac 吗？

远程控制期间，这台 Mac 的屏幕会被遮住，本机键盘和鼠标暂时不可用；结束后 Mac 会自动锁屏。你可以随时在 Calabi 里关闭此功能。

Allow your other devices to control this Mac remotely while nobody is here? The screen is covered and local input is blocked during a session, and the Mac locks when it ends.`)
}

// confirmWith shows a yes/no box with the given text in the console user's own session. The
// default and cancel buttons are "no"; ignoring the box for two minutes also means no.
func confirmWith(ctx context.Context, text string) (bool, error) {
	uid, err := macremote.ConsoleUID()
	if err != nil {
		return false, err
	}
	const allow = "允许 / Allow"
	text = strings.ReplaceAll(strings.ReplaceAll(text, `"`, `\"`), "\n", `\n`)
	script := `display dialog "` + text + `" with title "Calabi" buttons {"不允许 / Don't Allow", "` + allow + `"} default button "不允许 / Don't Allow" cancel button "不允许 / Don't Allow" with icon caution giving up after 120`
	cmd := exec.CommandContext(ctx, "/bin/launchctl", "asuser", strconv.Itoa(uid), "/usr/bin/osascript", "-e", script)
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && strings.Contains(string(ee.Stderr), "-128") { // cancelled
			return false, nil
		}
		return false, fmt.Errorf("showing the confirmation box: %w", err)
	}
	s := string(out)
	return strings.Contains(s, "button returned:"+allow) && !strings.Contains(s, "gave up:true"), nil
}

func osVersion() (string, error) { return unix.Sysctl("kern.osproductversion") }

// openPane opens a privacy pane of System Settings in the console user's session.
func openPane(ctx context.Context, pane string) error {
	url := SettingsURL(pane)
	if url == "" {
		return fmt.Errorf("unknown pane %q", pane)
	}
	uid, err := macremote.ConsoleUID()
	if err != nil {
		return err
	}
	if out, err := exec.CommandContext(ctx, "/bin/launchctl", "asuser", strconv.Itoa(uid), "/usr/bin/open", url).CombinedOutput(); err != nil {
		return fmt.Errorf("opening System Settings: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// displayKeeper wakes the display and holds it on with /usr/bin/caffeinate. The hold is tied
// to this daemon with -w, so a crash of the daemon cannot leave the display awake forever.
type displayKeeper struct{}

// Wake declares user activity, which turns a sleeping display on.
func (displayKeeper) Wake() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "/usr/bin/caffeinate", "-u", "-t", "2").Run()
}

// BeginLoginWake starts the same activity assertion as Wake without waiting
// for its expiration. Reap the child and join it before any subsequent lock.
func (displayKeeper) BeginLoginWake() (func(), error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	cmd := exec.CommandContext(ctx, "/usr/bin/caffeinate", "-u", "-t", "2")
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		_ = cmd.Wait()
	}()
	return func() { cancel(); <-done }, nil
}

// Hold keeps the display (and the system) from idle-sleeping until release is called.
func (displayKeeper) Hold() (func(), error) {
	cmd := exec.Command("/usr/bin/caffeinate", "-d", "-i", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		})
	}, nil
}

// Allow a controller restart while the display is locked and asleep. No -d or -u:
// this must never light the panel, change power settings or override lid sleep.
func (displayKeeper) HoldForReconnect() error {
	cmd := exec.Command("/usr/bin/caffeinate", "-i", "-t", "60")
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// blackoutLimit bounds one blackout helper; the daemon normally lets go long before.
const blackoutLimit = "3600"

// loginLayout asks the capture helper for the physical displays' arrangement. It runs as root
// outside every login session, which can see the displays at the login window too.
func loginLayout(app string) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, app+"/Contents/MacOS/calabi-capture", "--layout").Output()
	if err != nil {
		return nil, fmt.Errorf("layout helper: %w", err)
	}
	var v struct {
		Screens json.RawMessage `json:"screens"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, fmt.Errorf("layout helper answered %q", strings.TrimSpace(string(out)))
	}
	return v.Screens, nil
}

// startBlackout runs the agent's capture executable in its blackout mode.
// The
// helper holds the physical displays black until its standard input closes: release closes it,
// and so does this daemon dying, so a crash cannot leave the screens black.
func startBlackout(app string) (func(), error) {
	cmd := exec.Command(app+"/Contents/MacOS/calabi-capture", "--blackout", blackoutLimit)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting the blackout helper: %w", err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	var once sync.Once
	release := func() {
		once.Do(func() {
			_ = stdin.Close()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				_ = cmd.Process.Kill()
				<-done
			}
		})
	}
	// The helper prints "on" once the displays are black ("none" when there was no display to
	// black out). Wait for it briefly so the caller wakes the display only after the black.
	answer := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		answer <- strings.TrimSpace(line)
		_, _ = io.Copy(io.Discard, stdout)
	}()
	select {
	case a := <-answer:
		if a != "on" {
			release()
			return nil, fmt.Errorf("blackout helper answered %q", a)
		}
	case <-done:
		return nil, errors.New("blackout helper exited")
	case <-time.After(3 * time.Second):
		// Still running and maybe black already; keep it, the caller holds the release.
	}
	return release, nil
}

// verifyWithAgent asks the agent's capture executable whether the password is right for the
// account. The executable runs as the daemon (root), reads the password from its standard input
// (never a command line) and answers "ok", "bad" or "error"; see tools/mac-remote-agent/Capture/Verify.swift.
func verifyWithAgent(ctx context.Context, app, account, password string) (bool, error) {
	if account == "" || password == "" || strings.ContainsAny(account, "\x00\r\n") || strings.ContainsAny(password, "\x00\r\n") {
		return false, nil
	}
	cmd := exec.CommandContext(ctx, app+"/Contents/MacOS/calabi-capture", "--verify", account)
	cmd.Stdin = strings.NewReader(password + "\n")
	out, err := cmd.Output()
	answer := strings.TrimSpace(string(out))
	switch answer {
	case "ok":
		return true, nil
	case "bad":
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("password check failed: %w", err)
	}
	return false, fmt.Errorf("password check gave no answer")
}
