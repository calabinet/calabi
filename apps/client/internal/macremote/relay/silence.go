package relay

import (
	"context"
	"net"
	"sync/atomic"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/macremote/session"
)

// A host sends something every 2 seconds. A line that breaks without a word (Wi-Fi lost, cable
// out) leaves the connection standing until TCP gives up, which can take minutes.
const (
	defaultQuietAfter   = 7 * time.Second
	defaultProbeTimeout = 3 * time.Second
	// A host that keeps answering for its session but never says anything in it is stuck.
	maxQuietProbes = 6
)

// heardConn remembers when anything last arrived, a part of a large frame included.
type heardConn struct {
	net.Conn
	heard atomic.Int64 // UnixNano
}

func newHeardConn(c net.Conn) *heardConn {
	h := &heardConn{Conn: c}
	h.heard.Store(time.Now().UnixNano())
	return h
}

func (c *heardConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.heard.Store(time.Now().UnixNano())
	}
	return n, err
}

// watch closes conn once its host is gone. Silence alone does not say so: a Windows host is quiet
// for up to 25 seconds while it changes agents during a sign-in, so it is asked first.
func (s *Service) watch(conn *heardConn, addr string, stop <-chan struct{}) {
	var last int64
	probes := 0
	wait := s.cfg.QuietAfter
	for {
		select {
		case <-stop:
			return
		case <-time.After(wait):
		}
		heard := conn.heard.Load()
		if heard != last {
			last, probes = heard, 0
		}
		if wait = s.cfg.QuietAfter - time.Since(time.Unix(0, heard)); probes == 0 && wait > 0 {
			continue
		}
		wait = s.cfg.QuietAfter
		probes++
		alive := s.sessionAlive(addr)
		if conn.heard.Load() != heard || (alive && probes < maxQuietProbes) {
			continue
		}
		select {
		case <-stop: // ended meanwhile
			return
		default:
		}
		s.cfg.Logger.Info("remote relay: host went silent, closing the connection",
			"target", s.cfg.TargetLabel, "silent_ms", time.Since(time.Unix(0, heard)).Milliseconds(), "answered_probe", alive)
		_ = conn.Close()
		return
	}
}

// sessionAlive asks the host on a second connection. One that still has a session says "busy" at
// once; one that has none waits for a hello instead, and an unreachable one says nothing.
func (s *Service) sessionAlive(addr string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.ProbeTimeout)
	defer cancel()
	c, err := s.cfg.Dial(ctx, addr)
	if err != nil {
		return false
	}
	defer c.Close()
	deadline, _ := ctx.Deadline()
	_ = c.SetReadDeadline(deadline)
	f, err := session.ReadFrame(c, func(byte) int { return 1 << 10 })
	return err == nil && f.Type == session.TypeBusy
}
