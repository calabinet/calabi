package session

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"
)

// ErrNoInteractiveUser indicates no unlocked console user is currently logged in to host the user helper.
var ErrNoInteractiveUser = errors.New("no unlocked interactive console user")

// AgentLink is the live framed IPC connection to calabi-win-remote-host.exe.
type AgentLink interface {
	Frames() <-chan Frame
	Send(Frame) error
	Close() error
}

// AgentStartOptions passes initial session parameters when spawning the host agent.
type AgentStartOptions struct {
	Privacy bool
	Audio   bool
	Files   bool
	// SignedIn marks a restart after the remote user signed in at the logon screen: the
	// session they just opened must not be locked while the previous agent's leftovers are cleared.
	SignedIn bool
	// GammaRestartPending passes on Deps.GammaRestartPending.
	GammaRestartPending bool

	// DisplayWidth and DisplayHeight are the size the controller is going to ask for, if it said:
	// the virtual monitor is plugged in at it, sparing the unplug and replug a change would take.
	DisplayWidth, DisplayHeight int
	DisplayHz, DisplayScale     int
}

// AgentStarter spawns or connects to the Windows capture/input host agent for one session.
type AgentStarter interface {
	Start(ctx context.Context, opts AgentStartOptions) (AgentLink, error)
}

// SessionCover is a black window waiting in a disconnected user session, so that signing in at
// the console never shows that desktop on the physical screens before privacy is engaged.
type SessionCover interface {
	Session() uint32
	// Close removes the cover; with lock it first locks the session if it is on the console.
	Close(lock bool)
}

// sessionCoverer is implemented by an AgentStarter that can cover other sessions.
type sessionCoverer interface {
	CoverDisconnected(ctx context.Context, skip map[uint32]SessionCover) []SessionCover
}

// UserHelperOptions passes session capabilities to the ordinary-user clipboard & file helper.
type UserHelperOptions struct {
	Files bool
}

// UserHelperStarter spawns the ordinary-user-token clipboard and file helper inside the active
// unlocked interactive console session.
type UserHelperStarter interface {
	StartUserHelper(ctx context.Context, opts UserHelperOptions) (AgentLink, error)
}

// StreamAgentLink adapts any bidirectional byte stream (Windows Named Pipe or TCP loopback)
// into a framed AgentLink speaking the Calabi [type u8][len u32 BE][payload] protocol.
type StreamAgentLink struct {
	rwc      io.ReadWriteCloser
	frames   chan Frame
	done     chan struct{}
	writeMu  sync.Mutex
	closeMu  sync.Mutex
	closed   bool
	onClose  func()
	onDetach func()
	onRetire func()
}

// NewStreamAgentLink starts a reader goroutine enforcing AgentLimit on incoming frames.
func NewStreamAgentLink(rwc io.ReadWriteCloser, onClose func()) *StreamAgentLink {
	l := &StreamAgentLink{
		rwc:     rwc,
		frames:  make(chan Frame, 64),
		done:    make(chan struct{}),
		onClose: onClose,
	}
	go l.readLoop()
	return l
}

func (l *StreamAgentLink) readLoop() {
	defer close(l.frames)
	for {
		f, err := ReadFrame(l.rwc, AgentLimit)
		if err != nil {
			return
		}
		select {
		case l.frames <- f:
		case <-l.done:
			return
		}
	}
}

func (l *StreamAgentLink) Frames() <-chan Frame { return l.frames }

func (l *StreamAgentLink) Send(f Frame) error {
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	if conn, ok := l.rwc.(interface{ SetWriteDeadline(time.Time) error }); ok {
		_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
	}
	buf := f.Encode()
	if f.Type == TypeUnlock {
		defer clear(buf)
	}
	_, err := l.rwc.Write(buf)
	return err
}

func (l *StreamAgentLink) Close() error { return l.closeWith(l.onClose) }

// The privacy-capable agent keeps its shield and emergency hooks on IPC loss.
func (l *StreamAgentLink) detachPrivacy() bool {
	if l.onDetach == nil {
		return false
	}
	_ = l.closeWith(l.onDetach)
	return true
}

func (l *StreamAgentLink) closeWith(cleanup func()) error {
	l.closeMu.Lock()
	if l.closed {
		l.closeMu.Unlock()
		return nil
	}
	l.closed = true
	close(l.done)
	l.closeMu.Unlock()
	err := l.rwc.Close()
	if cleanup != nil {
		cleanup()
	}
	return err
}

// retire closes the link to an agent whose guard is no longer needed, the computer being
// locked: one that does not exit is ended, or it would keep the screens black.
func (l *StreamAgentLink) retire() error {
	if l.onRetire == nil {
		return l.Close()
	}
	return l.closeWith(l.onRetire)
}

// IPC has closed. Let the agent confirm the lock, restore the saved topology
// and release its monitor. Never kill an outstanding local privacy guard.
func finishCaptureProcess(privacy bool, wait func() bool, release, kill func()) {
	if wait() || privacy {
		release()
		return
	}
	kill()
}
