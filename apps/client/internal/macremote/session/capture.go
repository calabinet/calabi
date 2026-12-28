package session

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/macremote"
)

// CaptureLink is the daemon's end of one capture process.
type CaptureLink interface {
	// Send writes a frame to the capture process.
	Send(Frame) error
	// Frames delivers what the capture process sends; it is closed when the process is gone.
	Frames() <-chan Frame
	// Close asks the process to leave and drops the connection.
	Close()
}

// Capture starts capture processes.
type Capture interface {
	Start(ctx context.Context) (CaptureLink, error)
}

// patientCapture is a Capture that can wait for its process in a user session that is still
// coming up after a login.
type patientCapture interface {
	StartPatiently(ctx context.Context) (CaptureLink, error)
}

// SocketCapture starts the capture process through a launcher and talks to it over a local
// socket whose peer is verified, the same way the guard is handled.
type SocketCapture struct {
	Listen   func() (net.Listener, error)
	Launcher macremote.Launcher
	Peer     macremote.PeerChecker
	// ConnectTimeout bounds how long the process may take to connect; default 5 s.
	ConnectTimeout time.Duration
}

// Start listens, launches the process and returns once it connected.
func (c *SocketCapture) Start(ctx context.Context) (CaptureLink, error) {
	return c.start(ctx, false)
}

// StartPatiently implements patientCapture: it waits for as long as ctx lasts and never launches
// over a process that is still starting.
func (c *SocketCapture) StartPatiently(ctx context.Context) (CaptureLink, error) {
	return c.start(ctx, true)
}

func (c *SocketCapture) start(ctx context.Context, patient bool) (CaptureLink, error) {
	ln, err := c.Listen()
	if err != nil {
		return nil, fmt.Errorf("listen for the capture process: %w", err)
	}
	type accepted struct {
		conn   net.Conn
		err    error
		verify macremote.PeerTimes
	}
	// Cancellation can race an accepted peer while the launcher is still
	// running. Never leave that connection parked in an unread buffer.
	got := make(chan accepted)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				select {
				case got <- accepted{err: err}:
				case <-done:
				}
				return
			}
			verify, err := macremote.CheckPeer(c.Peer, conn)
			if err != nil {
				conn.Close()
				continue
			}
			select {
			case got <- accepted{conn: conn, verify: verify}:
			case <-done:
				conn.Close()
			}
			return
		}
	}()
	launching := time.Now()
	launched, stopNudging := macremote.Launch(ctx, c.Launcher, patient)
	defer stopNudging()
	defer ln.Close()
	times := map[string]int64{}
	timeout := c.ConnectTimeout
	if timeout == 0 {
		timeout = 5 * time.Second
	}
	var late <-chan time.Time // counts from the end of the launch command
	for {
		select {
		case a := <-got:
			if a.err != nil {
				return nil, a.err
			}
			times["capture_connect"] = time.Since(launching).Milliseconds()
			a.verify.Record(times, "capture")
			select { // the command may have ended just now too
			case end := <-launched:
				times["capture_launch"] = end.Took.Milliseconds()
			default:
			}
			link := newSocketLink(a.conn)
			link.startup = times
			return link, nil
		case end := <-launched:
			times["capture_launch"] = end.Took.Milliseconds()
			if end.Err != nil {
				return nil, fmt.Errorf("start the capture process: %w", end.Err)
			}
			if !patient {
				t := time.NewTimer(timeout)
				defer t.Stop()
				late = t.C
			}
		case <-late:
			return nil, errors.New("the capture process did not connect in time")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

type socketLink struct {
	conn    net.Conn
	frames  chan Frame
	startup map[string]int64
	wmu     sync.Mutex
	once    sync.Once
}

func newSocketLink(conn net.Conn) *socketLink {
	l := &socketLink{conn: conn, frames: make(chan Frame, 64)}
	go func() {
		defer close(l.frames)
		for {
			f, err := ReadFrame(conn, captureLimit)
			if err != nil {
				return
			}
			l.frames <- f
		}
	}()
	return l
}

// StartupMillis says how long the process took to come up, stage by stage.
func (l *socketLink) StartupMillis() map[string]int64 { return l.startup }

func (l *socketLink) Frames() <-chan Frame { return l.frames }

func (l *socketLink) Send(f Frame) error {
	l.wmu.Lock()
	defer l.wmu.Unlock()
	_ = l.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	_, err := l.conn.Write(f.Encode())
	return err
}

func (l *socketLink) Close() {
	l.once.Do(func() {
		_ = l.Send(Frame{Type: TypeBye})
		l.conn.Close()
	})
}
