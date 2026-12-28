package session

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/macremote"
)

// SocketChecker asks the agent application for its permissions the way the daemon talks to the
// guard: it listens on a local socket, starts the agent in the console user's session through
// launchd, and the agent connects, reads one line ("check" or "request") and answers with one
// line of JSON. Running the check directly as root does not work: the grants are counted
// against whoever started the process.
type SocketChecker struct {
	Listen   func() (net.Listener, error)
	Launcher macremote.Launcher
	Peer     macremote.PeerChecker

	mu sync.Mutex

	times atomic.Pointer[map[string]int64]
}

// StartupMillis says how long the last check's agent took, stage by stage.
func (c *SocketChecker) StartupMillis() map[string]int64 {
	if p := c.times.Load(); p != nil {
		return maps.Clone(*p)
	}
	return nil
}

// Check implements PermissionChecker.
func (c *SocketChecker) Check(ctx context.Context, request bool) (Permissions, error) {
	return c.check(ctx, request, false)
}

// CheckStarting implements startingChecker: it waits for the agent for as long as ctx lasts and
// never launches over one that is still starting.
func (c *SocketChecker) CheckStarting(ctx context.Context) (Permissions, error) {
	return c.check(ctx, false, true)
}

func (c *SocketChecker) check(ctx context.Context, request, patient bool) (Permissions, error) {
	c.mu.Lock() // one check at a time: they share one socket
	defer c.mu.Unlock()
	timeout := 10 * time.Second
	ask := "check"
	if request {
		timeout, ask = 40*time.Second, "request"
	}
	if !patient {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	ln, err := c.Listen()
	if err != nil {
		return UnknownPermissions(), fmt.Errorf("listen for the permission check: %w", err)
	}
	defer ln.Close()
	type accepted struct {
		conn   net.Conn
		err    error
		verify macremote.PeerTimes
	}
	got := make(chan accepted)
	done := make(chan struct{})
	defer close(done)
	hand := func(a accepted) {
		select {
		case got <- a:
		case <-done: // nobody waits any more; do not leave the agent hanging
			if a.conn != nil {
				a.conn.Close()
			}
		}
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				hand(accepted{err: err})
				return
			}
			verify, err := macremote.CheckPeer(c.Peer, conn)
			if err != nil {
				conn.Close()
				continue
			}
			hand(accepted{conn: conn, verify: verify})
			return
		}
	}()
	times := map[string]int64{}
	defer c.times.Store(&times) // complete by then, and never changed again
	launching := time.Now()
	launched, stopNudging := macremote.Launch(ctx, c.Launcher, patient)
	defer stopNudging()
	var conn net.Conn
	for conn == nil {
		select {
		case a := <-got:
			if a.err != nil {
				return UnknownPermissions(), a.err
			}
			conn = a.conn
			times["check_connect"] = time.Since(launching).Milliseconds()
			a.verify.Record(times, "check")
		case end := <-launched:
			times["check_launch"] = end.Took.Milliseconds()
			if errors.Is(end.Err, macremote.ErrNoConsoleUser) {
				return UnknownPermissions(), errNoConsoleUser
			}
			if end.Err != nil {
				return UnknownPermissions(), fmt.Errorf("start the permission check: %w", end.Err)
			}
		case <-ctx.Done():
			return UnknownPermissions(), errors.New("the permission check did not connect in time")
		}
	}
	stopNudging()
	defer conn.Close()
	// Once connected the answer takes no time, however long the start was allowed to take.
	answerBy := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(answerBy) {
		answerBy = dl
	}
	_ = conn.SetDeadline(answerBy)
	asked := time.Now()
	defer func() { times["check_answer"] = time.Since(asked).Milliseconds() }()
	if _, err := conn.Write([]byte(ask + "\n")); err != nil {
		return UnknownPermissions(), err
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return UnknownPermissions(), fmt.Errorf("no answer from the permission check: %w", err)
	}
	return ParseCheck(line)
}
