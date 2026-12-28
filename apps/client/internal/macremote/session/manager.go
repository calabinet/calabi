package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/macremote"
	"github.com/calabinet/calabi/apps/client/internal/remote/video"
)

// Port is the mesh port the Mac remote-control service listens on (pkg/mesh-proto/remotelogin.go).
const Port = 17403

// Guard is the part of the guard controller a session needs.
type Guard interface {
	Start(ctx context.Context) error
	Stop() error
	// Ending says the session is ending, before the real screens come back (best effort).
	Ending()
	Events() <-chan macremote.Event
	GuardPID() int
	Closing() <-chan struct{}
}

// Deps wires the manager to the platform; tests replace every piece.
type Deps struct {
	Store *Store
	// NewGuard makes the guard for one session. helloWait is how long it may take to connect;
	// zero means the protocol default.
	NewGuard func(helloWait time.Duration) Guard
	Capture  Capture
	Locker   macremote.Locker
	// Preflight runs before remote control may be switched on and before every session:
	// the lock setting and, later, the permissions (6). nil means nothing to check.
	Preflight func() error
	// Readiness, when set, becomes Preflight (OS version, screen lock, permissions) and also
	// supplies Permissions and OSVersion; tests that set Preflight directly leave it nil.
	Readiness *Readiness
	// Permissions and OpenPane serve the status and the grant helpers (6); nil means unsupported.
	Permissions PermissionChecker
	OpenPane    func(ctx context.Context, pane string) error
	// OSVersion reports the macOS version for the status.
	OSVersion func() (string, error)
	// ConsoleUID reports the user at the console. When set, sessions run only for the user who
	// switched remote control on. nil means no check (tests).
	ConsoleUID func() (int, error)
	// ConfirmLogin asks the person at the Mac before the login window option is switched on.
	ConfirmLogin func(context.Context) (bool, error)
	// DialScreenSharing connects to the system's Screen Sharing; LoginWatcher reports the
	// hand-over from the login window to a desktop. Both nil means no login window option.
	DialScreenSharing func() (net.Conn, error)
	LoginWatcher      LoginWatcher
	// SuppressEvery and SuppressFor shape the repeated display sleep during the hand-over;
	// zero means the defaults (0.15 s, 90 s).
	SuppressEvery time.Duration
	SuppressFor   time.Duration
	// HandoverWait is how long the permission check, the guard and the capture process together may take to come up
	// in the session that follows a login at the login window: for about half a minute after a
	// login macOS starts no new agents in the user's session (real Mac, 2026-12-15), and their
	// usual waits turned the hand-over away. Zero means 90 s, bounded by the remaining suppression time.
	HandoverWait time.Duration
	// LockScreenWait is how long the end of a session waits for the guard to report the lock
	// screen (zero means 3 s); PostLockHold is how long the pure-black guard overlay and capture
	// process stay up after the lock screen is reported so the display actually sleeps before they
	// exit and restore gamma (zero means 1.2 s); EndBlackoutHold is how long the physical displays
	// then stay black (zero means 2 s): the system calls the session locked at once (~0.2 s) but
	// the display goes dark about a second later (real Mac, 2026-12-16).
	LockScreenWait  time.Duration
	PostLockHold    time.Duration
	EndBlackoutHold time.Duration
	// LoginLayout describes the physical displays for the login window mode (a JSON array of
	// {main, x, y, w, h in points, pw, ph in pixels}): the system's Screen Sharing sends all of
	// them as one picture and the controller shows only the main one, where the login window
	// is. nil, or an error, means the controller shows the whole picture.
	LoginLayout func() (json.RawMessage, error)
	// Display wakes the display when a session starts and keeps it awake while the session
	// runs: an unattended Mac is usually locked with the display asleep, and a sleeping display
	// delivers no picture. nil means nothing to do.
	Display DisplayKeeper
	// Blackout blacks out the physical displays from
	// outside any login session until release is called. It covers the login window and the
	// hand-over to the desktop, which draw above any window the guard could put up; the system's
	// Screen Sharing and the capture still see the real picture. nil means nothing to do.
	Blackout func() (release func(), err error)
	// Verify checks an account and password against the Mac's account directory: ok is true
	// when the pair is right, err is set when the directory could not be asked. nil means a
	// controller cannot have its password checked.
	Verify func(ctx context.Context, account, password string) (ok bool, err error)
	// WarmAgents prepares the code signature checks of a hand-over. It runs in the background: at
	// the start, every WarmEvery while remote control is on, and in a login window session.
	// It returns quickly when there is nothing to do. Optional.
	WarmAgents func(ctx context.Context)
	WarmEvery  time.Duration // default 1 h
	// Confirm asks the person at the Mac to allow remote control. Required to switch it on.
	Confirm func(ctx context.Context) (bool, error)
	// IsOwnDevice says whether the overlay address belongs to a device of the same account.
	IsOwnDevice func(netip.Addr) bool
	// OverlayAddr returns this device's overlay address once the mesh is up.
	OverlayAddr func() (netip.Addr, bool)
	Listen      func(addr string) (net.Listener, error)
	Logger      *slog.Logger
	// Port overrides the service port; tests use 0.
	Port *int
	// VideoPolicy overrides the video codec allowlist; nil reads CALABI_REMOTE_ALLOWED_CODECS
	// (defaulting to h264, hevc, av1).
	VideoPolicy *video.Policy

	// Zero values mean the defaults; tests shorten them.
	HandshakeTimeout time.Duration // controller hello, default 5 s
	StartTimeout     time.Duration // guard and capture start, default 25 s
	HeartbeatEvery   time.Duration // default 2 s
	SilenceTimeout   time.Duration // default 10 s
	// DisplayChangeSilence is how long the capture process may be silent while it changes
	// displays: right after a login one system call has held it for more than 10 s, and
	// restarting it then destroys the virtual display it is making.
	DisplayChangeSilence time.Duration // default 40 s
	// CaptureRestartDelay is how long a lost capture process is left alone before it is
	// started again, to see whether the whole user session is going away.
	CaptureRestartDelay time.Duration // default 3 s
	DisarmWait          time.Duration // default 5 s
}

// DisplayKeeper wakes the display and holds it awake.
type DisplayKeeper interface {
	// Wake turns the display on if it is asleep.
	Wake() error
	// BeginLoginWake overlaps the two-second activity assertion with startup. Stop is idempotent.
	BeginLoginWake() (stop func(), err error)
	// Hold keeps the display from sleeping until the returned function is called.
	Hold() (release func(), err error)
	// Briefly defer idle system sleep on transport loss without holding the screen on.
	HoldForReconnect() error
}

// ControllerInfo describes the connected controller.
type ControllerInfo struct {
	Name  string `json:"name"`
	Addr  string `json:"addr"`
	Since int64  `json:"since"`
}

// Status is what the local status interface reports. It never carries secrets or screen content.
type Status struct {
	Supported  bool            `json:"supported"`
	Enabled    bool            `json:"enabled"`
	State      string          `json:"state"` // off, waiting-network, listening, starting, active
	Controller *ControllerInfo `json:"controller,omitempty"`
	// Permissions is the last check, nil before the first one.
	Permissions *Permissions `json:"permissions,omitempty"`
	// UnsupportedReason is set when this Mac cannot do remote control at all.
	UnsupportedReason string `json:"unsupported_reason,omitempty"`
	LastEnd           string `json:"last_end,omitempty"`
	LastEndAt         int64  `json:"last_end_at,omitempty"`
	Problem           string `json:"problem,omitempty"`
	// LoginWindow is true when remote login at the login window is switched on; ScreenSharing is
	// "on" or "off" while it is (the system's Screen Sharing is what carries it).
	LoginWindow   bool   `json:"login_window,omitempty"`
	ScreenSharing string `json:"screen_sharing,omitempty"`
}

// Manager owns the listener and at most one session.
type Manager struct {
	d              Deps
	timedPreflight func(*handoverTrace) error

	// listenMu makes opening and closing the listener one step. The switch and the loop in Run
	// both do it; side by side each opened one, and the one that lost was never closed. Taken
	// before mu, and never held while a session ends.
	listenMu sync.Mutex

	mu       sync.Mutex
	enabled  bool
	ln       net.Listener
	bound    netip.Addr
	cur      *run
	lastEnd  string
	lastEndT int64
	problem  string
	perm     *Permissions
	stopped  bool
	cancel   context.CancelFunc
	// suppressStop is non-nil while the display is being held asleep during a login hand-over.
	suppressStop  chan struct{}
	suppressDone  chan struct{}
	suppressBy    time.Time
	suppressSince time.Time
	// blackoutRelease is non-nil while the daemon holds the physical displays black (login window
	// and hand-over); calling it gives them back.
	blackoutRelease func()
	// badTries holds the times of recent wrong passwords, newest last (see tooManyBadPasswords).
	badTries []time.Time
}

// NewManager returns a manager with the saved settings loaded; it does not listen until Run.
func NewManager(d Deps) *Manager {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.Listen == nil {
		d.Listen = func(addr string) (net.Listener, error) { return net.Listen("tcp", addr) }
	}
	def := func(p *time.Duration, v time.Duration) {
		if *p == 0 {
			*p = v
		}
	}
	def(&d.HandshakeTimeout, 5*time.Second)
	def(&d.StartTimeout, 25*time.Second)
	def(&d.HeartbeatEvery, 2*time.Second)
	def(&d.SilenceTimeout, 10*time.Second)
	def(&d.CaptureRestartDelay, 3*time.Second)
	def(&d.DisplayChangeSilence, 40*time.Second)
	def(&d.DisarmWait, 5*time.Second)
	def(&d.WarmEvery, time.Hour)
	def(&d.SuppressEvery, 150*time.Millisecond)
	def(&d.SuppressFor, 90*time.Second)
	def(&d.HandoverWait, 90*time.Second)
	def(&d.LockScreenWait, 3*time.Second)
	def(&d.PostLockHold, 1200*time.Millisecond)
	def(&d.EndBlackoutHold, 2*time.Second)
	m := &Manager{d: d}
	if rd := d.Readiness; rd != nil {
		ready := *rd
		ready.Seen = m.notePermissions
		if m.d.Permissions == nil {
			m.d.Permissions = ready.Permissions
		}
		if m.d.OSVersion == nil {
			m.d.OSVersion = ready.OSVersion
		}
		if m.d.Preflight == nil {
			m.timedPreflight = func(trace *handoverTrace) error {
				parent, by := context.Background(), time.Now().Add(20*time.Second)
				if trace != nil && trace.ctx != nil {
					parent, by = trace.ctx, trace.by // a hand-over waits for the session to come up
				}
				ctx, cancel := context.WithDeadline(parent, by)
				defer cancel()
				return ready.check(ctx, trace)
			}
			m.d.Preflight = func() error { return m.timedPreflight(nil) }
		}
	}
	if d.Store != nil {
		m.enabled = d.Store.Load().Enabled
	}
	return m
}

func (m *Manager) videoPolicy() video.Policy {
	if m != nil && m.d.VideoPolicy != nil {
		return *m.d.VideoPolicy
	}
	return video.PolicyFromEnv()
}

// Run keeps the listener in step with the switch and the overlay address until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	m.cancel = cancel
	m.mu.Unlock()
	m.reconcile()
	var warmed time.Time
	warm := func() {
		m.mu.Lock()
		on := m.enabled
		m.mu.Unlock()
		// The wall clock, so that a Mac that slept is not left with hashes that ran out.
		if now := time.Now().Round(0); on && m.d.WarmAgents != nil && (now.Before(warmed) || now.Sub(warmed) >= m.d.WarmEvery) {
			warmed = now
			go m.d.WarmAgents(ctx)
		}
	}
	warm()
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			m.mu.Lock()
			m.stopped = true
			m.mu.Unlock()
			m.shutdown("daemon stopping")
			return
		case <-t.C:
			m.reconcile()
			warm()
		}
	}
}

// Enable switches remote control on after the person at the Mac confirmed it.
func (m *Manager) Enable(ctx context.Context) error {
	if m.d.Confirm == nil {
		return errors.New("no way to ask the person at the Mac")
	}
	if m.d.Preflight != nil {
		if err := m.d.Preflight(); err != nil {
			return fmt.Errorf("not ready for remote control: %w", err)
		}
	}
	ok, err := m.d.Confirm(ctx)
	if err != nil {
		return fmt.Errorf("asking the person at the Mac: %w", err)
	}
	if !ok {
		return errors.New("not allowed on this Mac")
	}
	if m.d.Store != nil {
		set := Settings{Enabled: true, EnabledAt: time.Now().Unix(), LoginWindow: true}
		if m.d.ConsoleUID != nil {
			// The confirmation was shown to whoever is at the console right now.
			uid, err := m.d.ConsoleUID()
			if err != nil {
				return fmt.Errorf("finding the user at the Mac: %w", err)
			}
			set.EnabledUID = uid
		}
		if err := m.d.Store.Save(set); err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.enabled = true
	m.problem = ""
	m.mu.Unlock()
	m.d.Logger.Info("mac remote control switched on")
	m.reconcile()
	return nil
}

// EnableLogin switches the login window option on after the person at the Mac confirmed it.
// Remote control itself must be on already; switching that off switches this off too.
func (m *Manager) EnableLogin(ctx context.Context) error {
	m.mu.Lock()
	on := m.enabled
	m.mu.Unlock()
	if !on || m.d.Store == nil {
		return errors.New("switch remote control on first")
	}
	if m.d.ConfirmLogin == nil || m.d.DialScreenSharing == nil || m.d.LoginWatcher == nil {
		return errors.New("remote login at the login window is not available on this Mac")
	}
	ok, err := m.d.ConfirmLogin(ctx)
	if err != nil {
		return fmt.Errorf("asking the person at the Mac: %w", err)
	}
	if !ok {
		return errors.New("not allowed on this Mac")
	}
	set := m.d.Store.Load()
	if !set.Enabled {
		return errors.New("switch remote control on first")
	}
	set.LoginWindow = true
	set.LoginWindowDisabled = false
	if err := m.d.Store.Save(set); err != nil {
		return err
	}
	m.d.Logger.Info("mac remote login at the login window switched on")
	return nil
}

// DisableLogin switches the login window option off; a connection that is using it ends now.
func (m *Manager) DisableLogin() error {
	var saveErr error
	if m.d.Store != nil {
		set := m.d.Store.Load()
		set.LoginWindow = false
		set.LoginWindowDisabled = true
		saveErr = m.d.Store.Save(set)
	}
	m.mu.Lock()
	cur := m.cur
	m.mu.Unlock()
	if cur != nil && cur.login {
		go cur.stop("remote login at the login window was switched off")
	}
	m.stopSuppress()
	m.d.Logger.Info("mac remote login at the login window switched off")
	return saveErr
}

// Disable switches remote control off: the listener closes and a running session ends now.
func (m *Manager) Disable() error {
	var saveErr error
	if m.d.Store != nil {
		saveErr = m.d.Store.Save(Settings{})
	}
	m.mu.Lock()
	m.enabled = false
	m.mu.Unlock()
	m.stopSuppress()
	m.d.Logger.Info("mac remote control switched off")
	m.reconcile()
	return saveErr
}

// Status reports the current state.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := Status{Supported: true, Enabled: m.enabled, LastEnd: m.lastEnd, LastEndAt: m.lastEndT, Problem: m.problem, Permissions: m.perm}
	if m.d.OSVersion != nil {
		if v, err := m.d.OSVersion(); err == nil {
			if err := SupportedOS(v); err != nil {
				s.Supported, s.UnsupportedReason = false, err.Error()
			}
		}
	}
	if m.enabled {
		if m.d.Store != nil {
			saved := m.d.Store.Load()
			if saved.Enabled && !saved.LoginWindowDisabled {
				s.LoginWindow = true
			}
		}
		if m.d.DialScreenSharing != nil {
			s.ScreenSharing = "off"
			if c, err := m.d.DialScreenSharing(); err == nil {
				c.Close()
				s.ScreenSharing = "on"
			}
		}
	}
	switch {
	case !m.enabled:
		s.State = "off"
	case m.cur != nil && m.cur.active:
		s.State = "active"
		s.Controller = &ControllerInfo{Name: m.cur.name, Addr: m.cur.addr.String(), Since: m.cur.since}
	case m.cur != nil:
		s.State = "starting"
	case m.ln != nil:
		s.State = "listening"
	default:
		s.State = "waiting-network"
	}
	return s
}

// reconcile brings the listener in line with the switch and the overlay address.
func (m *Manager) reconcile() {
	if cur := m.reconcileListener(); cur != nil {
		cur.stop("switched off")
		cur.wait(m.d.DisarmWait + 10*time.Second)
	}
}

// reconcileListener returns the session to end when remote control is switched off.
func (m *Manager) reconcileListener() *run {
	m.listenMu.Lock()
	defer m.listenMu.Unlock()
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return nil
	}
	if !m.enabled {
		ln, cur := m.ln, m.cur
		m.ln, m.bound = nil, netip.Addr{}
		m.mu.Unlock()
		if ln != nil {
			ln.Close()
		}
		return cur
	}
	addr, ok := netip.Addr{}, false
	if m.d.OverlayAddr != nil {
		addr, ok = m.d.OverlayAddr()
	}
	if !ok {
		old := m.ln
		m.ln, m.bound = nil, netip.Addr{}
		m.mu.Unlock()
		if old != nil {
			old.Close()
		}
		return nil
	}
	if m.ln != nil && m.bound == addr {
		m.mu.Unlock()
		return nil
	}
	old := m.ln
	m.mu.Unlock()
	if old != nil {
		old.Close()
	}
	ln, err := m.d.Listen(net.JoinHostPort(addr.String(), strconv.Itoa(m.port())))
	m.mu.Lock()
	if err != nil {
		m.problem = "cannot listen: " + err.Error()
		m.ln, m.bound = nil, netip.Addr{}
		m.mu.Unlock()
		m.d.Logger.Warn("mac remote control: cannot listen", "err", err)
		return nil
	}
	if !m.enabled || m.stopped {
		m.mu.Unlock()
		ln.Close()
		return nil
	}
	m.ln, m.bound, m.problem = ln, addr, ""
	m.mu.Unlock()
	go m.acceptLoop(ln)
	return nil
}

func (m *Manager) acceptLoop(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go m.admit(conn)
	}
}

func (m *Manager) shutdown(reason string) {
	m.mu.Lock()
	ln, cur := m.ln, m.cur
	m.ln, m.bound = nil, netip.Addr{}
	m.mu.Unlock()
	if ln != nil {
		ln.Close()
	}
	if cur != nil {
		cur.stop(reason)
		cur.wait(m.d.DisarmWait + 10*time.Second)
	}
}

func (m *Manager) recordEnd(reason string) {
	m.mu.Lock()
	m.lastEnd, m.lastEndT = reason, time.Now().Unix()
	m.mu.Unlock()
}

func (m *Manager) port() int {
	if m.d.Port != nil {
		return *m.d.Port
	}
	return Port
}

// ListenAddr returns the address the service is listening on, "" when it is not.
func (m *Manager) ListenAddr() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ln == nil {
		return ""
	}
	return m.ln.Addr().String()
}

// notePermissions remembers the latest permission result for the status.
func (m *Manager) notePermissions(p Permissions) {
	m.mu.Lock()
	m.perm = &p
	m.mu.Unlock()
}

// CheckPermissions asks the agent app what it may do; with request it also asks the system
// for what is missing, which makes the app appear in System Settings.
func (m *Manager) CheckPermissions(ctx context.Context, request bool) (Permissions, error) {
	if m.d.Permissions == nil {
		return UnknownPermissions(), errors.New("permission checks are not available on this platform")
	}
	p, err := m.d.Permissions.Check(ctx, request)
	if err != nil {
		return UnknownPermissions(), err
	}
	m.notePermissions(p)
	return p, nil
}

// OpenSettings opens one privacy pane of System Settings for the person at the Mac.
func (m *Manager) OpenSettings(ctx context.Context, pane string) error {
	if SettingsURL(pane) == "" {
		return fmt.Errorf("unknown pane %q", pane)
	}
	if m.d.OpenPane == nil {
		return errors.New("opening System Settings is not available on this platform")
	}
	return m.d.OpenPane(ctx, pane)
}
