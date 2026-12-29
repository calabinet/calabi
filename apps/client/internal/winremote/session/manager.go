package session

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/remote/video"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// Port is the mesh port the Windows native remote-control host listens on.
const Port = int(meshproto.WinRemotePort) // 17404

// Locker locks the active Windows console workstation (used on privacy end or agent crash).
type Locker interface {
	LockNow(ctx context.Context) error
}

// Deps wires Manager to the Windows service / host OS. Every dependency is replaceable in tests.
type Deps struct {
	Store *Store
	Agent AgentStarter
	// FocusHelper says whether taps hit a text field (focus.go); nil leaves that out.
	FocusHelper UserHelperStarter
	UserHelper  UserHelperStarter
	Locker      Locker

	// SendSAS triggers the Secure Attention Sequence (Ctrl+Alt+Del) from Session 0 LocalSystem.
	// nil means unsupported on this host.
	SendSAS func() error

	// Verify optionally checks local/domain credentials before starting capture when hello.verify=true.
	// Note: Windows Hello PIN / passwordless accounts cannot be verified via LogonUserW; controllers
	// may omit hello.verify=true to interact directly with the Winlogon desktop.
	Verify func(ctx context.Context, account, password string) (ok bool, err error)

	// IsOwnDevice reports whether the mesh peer address belongs to the same account (Mode A unattended).
	IsOwnDevice func(netip.Addr) bool
	// OverlayAddr returns this host's current mesh IP once the overlay is up.
	OverlayAddr func() (netip.Addr, bool)
	// Firewall toggles the installer-enrolled 17404/TCP inbound rule on calabi-mesh.
	Firewall func(ctx context.Context, open bool) error
	Listen   func(addr string) (net.Listener, error)
	Logger   *slog.Logger
	// GammaRestartPending reports that Windows has yet to read the setting that lets a privacy
	// session black the screens at the video card, which takes a restart. nil means it never is.
	GammaRestartPending func() bool

	// Port overrides the default 17404 port; tests use 0.
	Port *int
	// VideoPolicy overrides the codec allowlist; nil reads CALABI_REMOTE_ALLOWED_CODECS.
	VideoPolicy *video.Policy

	HandshakeTimeout time.Duration // default 5s
	StartTimeout     time.Duration // default 25s
	HeartbeatEvery   time.Duration // default 2s
	SilenceTimeout   time.Duration // default 10s
}

// ControllerInfo describes the currently connected controller.
type ControllerInfo struct {
	Name  string `json:"name"`
	Addr  string `json:"addr"`
	Since int64  `json:"since"`
}

// Status reports the Windows native remote host state for the local API.
type Status struct {
	Supported         bool            `json:"supported"`
	UnsupportedReason string          `json:"unsupported_reason,omitempty"`
	Enabled           bool            `json:"enabled"`
	State             string          `json:"state"` // off, waiting-network, listening, starting, active
	Controller        *ControllerInfo `json:"controller,omitempty"`
	LastEnd           string          `json:"last_end,omitempty"`
	LastEndAt         int64           `json:"last_end_at,omitempty"`
	Problem           string          `json:"problem,omitempty"`
	// PrivacyLimit is why a privacy session cannot hide these screens completely: "restart"
	// (needed first), or what the last one ran into, "hdr" or "unsupported".
	PrivacyLimit string `json:"privacy_limit,omitempty"`
}

// Manager owns the 17404/TCP listener and enforces at most one active unattended session.
type Manager struct {
	d Deps

	mu       sync.Mutex
	enabled  bool
	ln       net.Listener
	bound    netip.Addr
	cur      *run
	guarding bool
	shutdown chan struct{}
	lastEnd  string
	lastEndT int64
	// privacyLimit is what the last privacy session reported.
	privacyLimit string
	problem      string
	stopped      bool
	badTries     []time.Time
}

// NewManager creates a Windows native remote-control session manager.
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
	m := &Manager{d: d, shutdown: make(chan struct{})}
	if d.Store != nil && d.Agent != nil {
		m.enabled = d.Store.Load().Enabled
	}
	return m
}

func (m *Manager) videoPolicy() video.Policy {
	if m.d.VideoPolicy != nil {
		return *m.d.VideoPolicy
	}
	return video.PolicyFromEnv()
}

func (m *Manager) port() int {
	if m.d.Port != nil {
		return *m.d.Port
	}
	return Port
}

// Enable allows incoming sessions and opens the listener immediately if an overlay address is ready.
func (m *Manager) Enable() error {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return fmt.Errorf("winremote manager is stopped")
	}
	if m.d.Agent == nil {
		m.mu.Unlock()
		return fmt.Errorf("calabi-win-remote-host.exe is not available on this host")
	}
	m.enabled = true
	m.problem = ""
	m.mu.Unlock()
	if m.d.Store != nil {
		_ = m.d.Store.Save(Settings{Enabled: true})
	}
	m.ensureListener()
	return nil
}

// Disable stops accepting new sessions and terminates any active session.
func (m *Manager) Disable() error {
	m.mu.Lock()
	m.enabled = false
	ln := m.ln
	m.ln = nil
	m.bound = netip.Addr{}
	cur := m.cur
	m.mu.Unlock()
	if m.d.Store != nil {
		_ = m.d.Store.Save(Settings{Enabled: false})
	}
	if ln != nil {
		_ = ln.Close()
	}
	m.setFirewall(false)
	if cur != nil {
		cur.stop("remote control disabled")
		cur.wait(5 * time.Second)
	}
	return nil
}

// Stop shuts down the manager permanently without overwriting the persisted enabled setting.
func (m *Manager) Stop() {
	m.mu.Lock()
	if !m.stopped && m.shutdown != nil {
		close(m.shutdown)
	}
	m.stopped = true
	m.enabled = false
	ln := m.ln
	m.ln = nil
	m.bound = netip.Addr{}
	cur := m.cur
	m.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	m.setFirewall(false)
	if cur != nil {
		cur.stop("daemon stopping")
		cur.wait(5 * time.Second)
	}
}

func (m *Manager) setFirewall(open bool) {
	if m.d.Firewall == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.d.Firewall(ctx, open); err != nil {
		m.d.Logger.Warn("winremote: firewall update failed", "open", open, "err", err)
	}
}

// Supervision of a legacy agent, or during a temporary Disable, is separate
// from admission. Never allow a new session to overlap an unconfirmed shield.
func (m *Manager) guardPrivacy(r *run) {
	guard := &run{m: m, link: r.link, privacy: true, privacyLocker: r.privacyLocker, localRecovery: r.localRecovery}
	r.link = nil
	m.mu.Lock()
	m.guarding = true
	m.mu.Unlock()
	go func() {
		guard.recoverPrivacy()
		m.mu.Lock()
		m.guarding = false
		m.mu.Unlock()
	}()
}

// ListenAddr returns the currently bound TCP address, or "" if not listening.
func (m *Manager) ListenAddr() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ln == nil {
		return ""
	}
	return m.ln.Addr().String()
}

// Status returns a snapshot of the host's current remote-control state.
func (m *Manager) Status() Status {
	restart := m.gammaRestartPending()
	m.mu.Lock()
	defer m.mu.Unlock()
	st := Status{
		Supported: m.d.Agent != nil,
		Enabled:   m.enabled,
		State:     "off",
		LastEnd:   m.lastEnd,
		LastEndAt: m.lastEndT,
		Problem:   m.problem,
	}
	if restart {
		st.PrivacyLimit = "restart"
	} else if m.privacyLimit != "restart" {
		st.PrivacyLimit = m.privacyLimit
	}
	if !st.Supported {
		st.UnsupportedReason = "calabi-win-remote-host.exe not found"
	}
	if !m.enabled {
		return st
	}
	if m.cur != nil {
		if m.cur.active {
			st.State = "active"
			st.Controller = &ControllerInfo{
				Name:  m.cur.name,
				Addr:  m.cur.addr.String(),
				Since: m.cur.since,
			}
		} else {
			st.State = "starting"
		}
		return st
	}
	if m.ln != nil {
		st.State = "listening"
	} else {
		st.State = "waiting-network"
	}
	return st
}

func (m *Manager) gammaRestartPending() bool {
	return m.d.GammaRestartPending != nil && m.d.GammaRestartPending()
}

// Run polls for overlay IP changes until ctx is cancelled, binding/rebinding the listener.
func (m *Manager) Run(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	m.ensureListener()
	for {
		select {
		case <-ctx.Done():
			m.Stop()
			return
		case <-tick.C:
			m.ensureListener()
		}
	}
}

func (m *Manager) ensureListener() {
	m.mu.Lock()
	if !m.enabled || m.stopped {
		m.mu.Unlock()
		return
	}
	curBound := m.bound
	curLn := m.ln
	m.mu.Unlock()

	if m.d.OverlayAddr == nil {
		return
	}
	ip, ok := m.d.OverlayAddr()
	if !ok || !ip.IsValid() {
		if curLn != nil {
			m.mu.Lock()
			if m.ln == curLn {
				m.ln = nil
				m.bound = netip.Addr{}
			}
			m.mu.Unlock()
			_ = curLn.Close()
			m.setFirewall(false)
		}
		return
	}
	ip = ip.Unmap()
	if curLn != nil && curBound == ip {
		return
	}
	addr := net.JoinHostPort(ip.String(), strconv.Itoa(m.port()))
	ln, err := m.d.Listen(addr)
	if err != nil {
		m.d.Logger.Warn("winremote: failed to bind listener", "addr", addr, "err", err)
		m.mu.Lock()
		m.problem = "listen failed: " + err.Error()
		m.mu.Unlock()
		return
	}
	m.mu.Lock()
	if !m.enabled || m.stopped {
		m.mu.Unlock()
		_ = ln.Close()
		return
	}
	old := m.ln
	m.ln = ln
	m.bound = ip
	m.problem = ""
	m.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	m.setFirewall(true)
	m.d.Logger.Info("winremote: listening", "addr", ln.Addr().String())
	go m.acceptLoop(ln)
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

func (m *Manager) recordEnd(reason string) {
	m.mu.Lock()
	m.lastEnd = reason
	m.lastEndT = time.Now().Unix()
	m.mu.Unlock()
}

// Wrong password throttling: 5 failures within 5 minutes blocks further attempts.
const (
	maxBadPasswords = 5
	badPasswordSpan = 5 * time.Minute
)

var badPasswordWait = time.Second

func (m *Manager) tooManyBadPasswords(add bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	keep := m.badTries[:0]
	for _, t := range m.badTries {
		if now.Sub(t) < badPasswordSpan {
			keep = append(keep, t)
		}
	}
	if add {
		keep = append(keep, now)
	}
	m.badTries = keep
	return len(keep) >= maxBadPasswords
}
