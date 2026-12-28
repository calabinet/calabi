package macremote

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"
)

// State of one guard session.
type State string

const (
	StateIdle     State = "idle"
	StateStarting State = "starting"
	StatePrepared State = "prepared" // connected and waiting; nothing is covered yet
	StateArmed    State = "armed"
	StateClosed   State = "closed"
)

// Event is what the controller reports to whoever owns the session.
type Event struct {
	Kind   string // armed, displays, tap-reenabled, local-exit, fail, closed
	Detail string
}

// Config wires the controller to the platform. Listen is called once per session and the
// controller closes the listener when the session ends.
type Config struct {
	Listen   func() (net.Listener, error)
	Launcher Launcher
	Locker   Locker
	Peer     PeerChecker
	Logger   *slog.Logger

	// Zero values mean the protocol defaults; tests shorten them.
	HelloTimeout, ArmTimeout, HeartbeatInterval, HeartbeatTimeout, DisarmTimeout time.Duration
}

// Controller runs one guard session at a time.
type Controller struct {
	cfg    Config
	events chan Event

	// arming is held from setting armSent until the outcome of sending arm is known, so that a
	// guard leaving meanwhile is not taken for one that may have covered the screen.
	arming sync.Mutex

	mu       sync.Mutex
	state    State
	conn     net.Conn
	ln       net.Listener
	guardPid int  // from the guard's hello, so the capture process can leave its windows out
	armSent  bool // from here on the screen may already be shielded, so losing the guard must lock
	stopping bool
	lockOnce *sync.Once
	closing  chan struct{}
	closed   chan struct{}
	lines    chan GuardMessage
	startup  map[string]int64
}

// New returns an idle controller.
func New(cfg Config) *Controller {
	def := func(d *time.Duration, v time.Duration) {
		if *d == 0 {
			*d = v
		}
	}
	def(&cfg.HelloTimeout, HelloTimeout)
	def(&cfg.ArmTimeout, ArmTimeout)
	def(&cfg.HeartbeatInterval, HeartbeatInterval)
	def(&cfg.HeartbeatTimeout, HeartbeatTimeout)
	def(&cfg.DisarmTimeout, DisarmTimeout)
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Controller{cfg: cfg, state: StateIdle, events: make(chan Event, 32)}
}

// State returns the current state.
func (c *Controller) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// GuardPID is the guard process id announced in its hello, 0 before that.
func (c *Controller) GuardPID() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.guardPid
}

// Events delivers session events. Events are dropped, not blocked on, if nobody reads.
func (c *Controller) Events() <-chan Event { return c.events }

func (c *Controller) emit(kind, detail string) {
	select {
	case c.events <- Event{Kind: kind, Detail: detail}:
	default:
		c.cfg.Logger.Warn("macremote: event dropped, nobody is reading", "kind", kind)
	}
}

// StartupMillis returns the last completed Start's read-only stage timings.
func (c *Controller) StartupMillis() map[string]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.startup
}

// Prepare launches the guard ahead of time and returns once it is connected and waiting. It
// covers nothing and blocks no input: that is Start, which then only has to arm. The launch is
// patient (Launch). A prepared guard that is not needed must be let go with Release.
func (c *Controller) Prepare(ctx context.Context) error { return c.prepare(ctx, true) }

// Prepared reports whether a prepared guard is still connected and waiting.
func (c *Controller) Prepared() bool { return c.State() == StatePrepared }

// Release lets a prepared guard go without ever arming it; it exits by itself, with no lock.
func (c *Controller) Release() {
	c.mu.Lock()
	if c.state != StatePrepared {
		c.mu.Unlock()
		return
	}
	conn, ln, closed := c.conn, c.ln, c.closed
	c.mu.Unlock()
	c.teardown(conn, ln)
	<-closed
}

func (c *Controller) prepare(ctx context.Context, patient bool) error {
	c.mu.Lock()
	if c.state == StateStarting || c.state == StatePrepared || c.state == StateArmed {
		c.mu.Unlock()
		return errors.New("a guard session is already running")
	}
	c.state = StateStarting
	c.armSent, c.stopping = false, false
	c.lockOnce = new(sync.Once)
	c.closing = make(chan struct{})
	c.closed = make(chan struct{})
	c.lines = make(chan GuardMessage, 16)
	closed := c.closed
	c.mu.Unlock()

	fail := func(err error) error {
		c.mu.Lock()
		c.state = StateIdle
		c.mu.Unlock()
		return err
	}
	times := make(map[string]int64)
	defer func() {
		c.mu.Lock()
		c.startup = times
		c.mu.Unlock()
	}()
	last := time.Now()
	mark := func(stage string) {
		now := time.Now()
		times[stage] = now.Sub(last).Milliseconds()
		last = now
	}
	ln, err := c.cfg.Listen()
	mark("guard_listen")
	if err != nil {
		return fail(fmt.Errorf("listen for the guard: %w", err))
	}
	conns := make(chan verifiedConn, 1)
	go c.acceptLoop(ln, conns)
	// A guard that connects just as we give up must not stay behind, waiting for ever.
	abandon := func() {
		ln.Close()
		go func() {
			for got := range conns {
				got.conn.Close()
			}
		}()
	}
	launching := time.Now()
	launched, stopNudging := Launch(ctx, c.cfg.Launcher, patient)
	defer stopNudging()
	var conn net.Conn
	var late <-chan time.Time // counts from the end of the launch command
	for conn == nil {
		select {
		case got, ok := <-conns:
			if !ok {
				ln.Close()
				return fail(errors.New("the guard socket closed"))
			}
			conn = got.conn
			times["guard_connect"] = time.Since(launching).Milliseconds()
			got.verify.Record(times, "guard")
			select { // the command may have ended just now too
			case end := <-launched:
				times["guard_launch"] = end.Took.Milliseconds()
			default:
			}
		case end := <-launched:
			times["guard_launch"] = end.Took.Milliseconds()
			if end.Err != nil {
				abandon()
				return fail(fmt.Errorf("start the guard: %w", end.Err))
			}
			hello := time.NewTimer(c.cfg.HelloTimeout)
			defer hello.Stop()
			late = hello.C
		case <-late:
			abandon()
			return fail(errors.New("the guard did not connect in time"))
		case <-ctx.Done():
			abandon()
			return fail(ctx.Err())
		}
	}
	stopNudging()
	last = time.Now()
	c.mu.Lock()
	c.conn, c.ln = conn, ln
	c.mu.Unlock()
	go c.readLoop(conn, ln, closed)

	// The hello must arrive before we ask for anything.
	err = c.expect(ctx, closed, MsgHello, c.cfg.HelloTimeout, nil)
	mark("guard_hello")
	if err != nil {
		c.teardown(conn, ln)
		return fail(fmt.Errorf("guard handshake: %w", err))
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != StateStarting { // it left right after its hello
		return errors.New("guard handshake: the guard disconnected")
	}
	c.state = StatePrepared
	return nil
}

// Start launches the guard, unless Prepare already did, and returns once it reports that every
// display is covered and input is blocked. It returns an error, with the screen locked if it may
// have been shielded, when anything goes wrong.
func (c *Controller) Start(ctx context.Context) error {
	if !c.Prepared() {
		if err := c.prepare(ctx, false); err != nil {
			return err
		}
	}
	c.arming.Lock()
	c.mu.Lock()
	if c.state != StatePrepared {
		c.mu.Unlock()
		c.arming.Unlock()
		return errors.New("the guard disconnected")
	}
	c.state = StateStarting
	c.armSent = true
	conn, ln, closed := c.conn, c.ln, c.closed
	times := make(map[string]int64, len(c.startup)+5)
	for stage, ms := range c.startup {
		times[stage] = ms
	}
	c.mu.Unlock()
	fail := func(err error) error {
		c.mu.Lock()
		c.state = StateIdle
		c.mu.Unlock()
		return err
	}
	defer func() {
		c.mu.Lock()
		c.startup = times
		c.mu.Unlock()
	}()
	began := time.Now()
	err := c.send(CmdArm)
	if err != nil {
		// The guard never saw arm, so nothing was shielded and there is nothing to lock.
		c.mu.Lock()
		c.armSent = false
		c.mu.Unlock()
	}
	c.arming.Unlock()
	if err != nil {
		c.teardown(conn, ln)
		return fail(fmt.Errorf("sending arm: %w", err))
	}
	err = c.expect(ctx, closed, MsgArmed, c.cfg.ArmTimeout, times)
	times["guard_arm"] = time.Since(began).Milliseconds()
	if err != nil {
		c.loseGuard("guard did not arm: " + err.Error())
		return fail(fmt.Errorf("arming the guard: %w", err))
	}
	c.mu.Lock()
	c.state = StateArmed
	c.mu.Unlock()
	c.emit("armed", "")
	go c.heartbeat(conn, closed)
	return nil
}

// Stop ends the session on purpose: ask the guard to uncover the screen and wait for it.
// If the guard does not answer, lock instead of leaving things half done.
// Ending tells an armed guard the session is ending (CmdEnding). Best effort: an older guard
// ignores the line, and a failure here changes nothing about how the session ends.
func (c *Controller) Ending() {
	c.mu.Lock()
	armed := c.state == StateArmed
	c.mu.Unlock()
	if armed {
		_ = c.send(CmdEnding)
	}
}

func (c *Controller) Stop() error {
	c.mu.Lock()
	if c.state != StateArmed {
		c.mu.Unlock()
		return nil
	}
	c.stopping = true
	conn, closed := c.conn, c.closed
	c.mu.Unlock()
	if err := c.send(CmdDisarm); err != nil {
		c.loseGuard("could not send disarm: " + err.Error())
		return err
	}
	select {
	case <-closed:
		return nil
	case <-time.After(c.cfg.DisarmTimeout):
		c.loseGuard("guard did not confirm disarm")
		_ = conn.Close()
		return errors.New("the guard did not confirm disarm; the screen was locked")
	}
}

// verifiedConn is a connection from the real guard and how long checking that took.
type verifiedConn struct {
	conn   net.Conn
	verify PeerTimes
}

func (c *Controller) acceptLoop(ln net.Listener, conns chan<- verifiedConn) {
	defer close(conns)
	accepted := false
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		if accepted {
			c.cfg.Logger.Warn("macremote: second connection to the guard socket refused")
			conn.Close()
			continue
		}
		verify, err := CheckPeer(c.cfg.Peer, conn)
		if err != nil {
			c.cfg.Logger.Warn("macremote: connection refused", "err", err)
			conn.Close()
			continue
		}
		accepted = true
		conns <- verifiedConn{conn, verify}
	}
}

func (c *Controller) readLoop(conn net.Conn, ln net.Listener, closed chan struct{}) {
	sc := bufio.NewScanner(conn)
	for sc.Scan() {
		msg, err := ParseGuardLine(sc.Text())
		if err != nil {
			continue
		}
		c.handle(msg)
	}
	c.arming.Lock()
	c.mu.Lock()
	armSent, stopping := c.armSent, c.stopping
	c.mu.Unlock()
	c.arming.Unlock()
	if armSent && !stopping {
		c.lockNow("connection to the guard ended")
	}
	c.teardown(conn, ln)
	c.mu.Lock()
	if c.closed == closed {
		c.state = StateClosed
	}
	c.mu.Unlock()
	reason := "guard exited"
	if stopping {
		reason = "stopped"
	}
	c.emit("closed", reason)
	close(closed)
}

func (c *Controller) handle(msg GuardMessage) {
	switch msg.Kind {
	case MsgDisplays:
		c.emit("displays", msg.Args["n"])
	case MsgTapReenable:
		c.emit("tap-reenabled", msg.Args["count"])
	case MsgLocalExit:
		c.emit("local-exit", "")
	case MsgFail:
		c.emit("fail", msg.Args["reason"])
	case MsgBlackout:
		c.cfg.Logger.Info("macremote: guard blackout", "state", msg.Args["state"])
		// The session waits for "on" at its end: it means the lock screen is up.
		c.emit("blackout", msg.Args["state"])
	case MsgHello, MsgArmed, MsgDisarmed, MsgPong:
		if msg.Kind == MsgHello {
			if pid, err := strconv.Atoi(msg.Args["pid"]); err == nil && pid > 0 {
				c.mu.Lock()
				c.guardPid = pid
				c.mu.Unlock()
			}
		}
		select {
		case c.lines <- msg:
		default:
		}
	default:
		c.cfg.Logger.Warn("macremote: unknown message from the guard", "kind", msg.Kind)
	}
}

// expect waits for one specific message, skipping pongs that overtook it.
func (c *Controller) expect(ctx context.Context, closed <-chan struct{}, kind string, timeout time.Duration, times map[string]int64) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		select {
		case m := <-c.lines:
			if m.Kind == kind {
				if times != nil {
					for _, key := range []string{"blackout", "overlay", "input", "visible"} {
						if ms, err := strconv.ParseInt(m.Args[key+"_ms"], 10, 64); err == nil && ms >= 0 && ms <= 600000 {
							times["guard_"+key] = ms
						}
					}
				}
				return nil
			}
		case <-closed:
			return errors.New("the guard disconnected")
		case <-deadline.C:
			return fmt.Errorf("no %q within %s", kind, timeout)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (c *Controller) send(line string) error {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn == nil {
		return errors.New("no guard connection")
	}
	// A wedged guard must not block the session's lock and cleanup indefinitely.
	_ = conn.SetWriteDeadline(time.Now().Add(c.cfg.DisarmTimeout))
	_, err := conn.Write([]byte(line + "\n"))
	return err
}

func (c *Controller) heartbeat(conn net.Conn, closed chan struct{}) {
	t := time.NewTicker(c.cfg.HeartbeatInterval)
	defer t.Stop()
	last := time.Now()
	for {
		select {
		case <-closed:
			return
		case <-t.C:
			// Drain pongs; any pong counts.
			for drained := false; !drained; {
				select {
				case m := <-c.lines:
					if m.Kind == MsgPong {
						last = time.Now()
					}
				default:
					drained = true
				}
			}
			if time.Since(last) > c.cfg.HeartbeatTimeout {
				c.loseGuard("the guard stopped answering")
				_ = conn.Close()
				return
			}
			if err := c.send(CmdPing); err != nil {
				return // the read loop sees the broken connection and locks
			}
		}
	}
}

// loseGuard locks and drops the connection: the guard cannot be trusted any more.
func (c *Controller) loseGuard(reason string) {
	c.lockNow(reason)
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

// lockNow locks the screen exactly once per session, retrying a failed attempt.
func (c *Controller) lockNow(reason string) {
	c.mu.Lock()
	once := c.lockOnce
	closing := c.closing
	c.mu.Unlock()
	if once == nil {
		return
	}
	once.Do(func() {
		if closing != nil {
			close(closing)
		}
		c.cfg.Logger.Warn("macremote: locking the screen", "reason", reason)
		var err error
		for i := 0; i < 3; i++ {
			if err = c.cfg.Locker.LockNow(); err == nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		c.cfg.Logger.Error("macremote: could not lock the screen", "err", err)
	})
}

func (c *Controller) teardown(conn net.Conn, ln net.Listener) {
	_ = conn.Close()
	_ = ln.Close()
}

// Closing signals loss before a potentially slow lock operation delays the closed event.
func (c *Controller) Closing() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closing
}
