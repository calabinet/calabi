package session

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/calabinet/calabi/apps/client/internal/macremote"
	"github.com/calabinet/calabi/apps/client/internal/remote/video"
)

// run is one controller session from admission to the end.
type run struct {
	m    *Manager
	conn net.Conn
	addr netip.Addr
	name string

	// guarded by Manager.mu
	active bool
	login  bool // a connection through the login window option
	since  int64

	cancelMu sync.Mutex
	cancel   context.CancelFunc
	stopCh   chan string
	done     chan struct{}
	stopOnce sync.Once
	probe    chan struct{} // another connection asked about this desktop; never a takeover

	// session goroutine only
	trace     *handoverTrace
	guard     Guard
	link      CaptureLink
	guardLost bool
	audio     bool // the controller asked for the Mac's sound in its hello
	files     bool // the controller's hello allowed copying files
	guardUp   bool
	// releaseDisplay lets go of the display hold taken at the start of the session.
	releaseDisplay     func()
	controllerLost     bool
	displaysRaw        json.RawMessage // the capture process's displays payload, passed on as it is
	displaysArr        json.RawMessage // just the array, for the ready frame
	virtualOK          bool            // the Mac can make up a display of any size
	evictedVideo       atomic.Bool     // queued picture frames were thrown away to fit a control frame: a key frame is needed
	displayIDs         map[uint32]bool
	config             []byte
	display            []byte // last select-display payload
	virtual            []byte // last virtual-display request, asked again of a new capture process
	displayModeChanged bool   // fallback path changed a real display's mode
	out                *outQueue
	needKey            bool
	lastKeyReq         time.Time
	lastCtl            time.Time
	lastCap            time.Time
	displayBusyUntil   time.Time // the capture process was asked to change displays
	wantBitrate        int
	curBitrate         int
	lastCongestion     time.Time
	lastBitrateStep    time.Time
	writeSlow          atomic.Bool
	restarted          bool
	disable            bool // switch the setting off when the session ends (local exit)

	// Phase 1 unified video negotiation state.
	ctlVideoProtos     []int
	captureVideoProtos []int
	captureEncoders    []video.CodecCapability
	videoProto         int
	videoSelector      *video.Selector
	videoSelect        *video.Select
	lastForwardedGen   uint32
	activeCodecID      uint8
	activeCodec        string
	displayW           int
	displayH           int
}

const (
	defaultAdaptiveBitrate   = 6_000_000
	minAdaptiveBitrate       = 800_000
	congestionWriteThreshold = 250 * time.Millisecond
	congestionCooldown       = 2 * time.Second
	bitrateRecoverWait       = 8 * time.Second
	bitrateRecoverEvery      = 4 * time.Second
)

// outQueue is a bounded FIFO queue for frames going to the controller. Unlike draining and
// refilling a buffered channel concurrently with a reader goroutine, all eviction happens
// under one mutex so non-video control frames never lose FIFO order.
type outQueue struct {
	mu     sync.Mutex
	frames []Frame
	cap    int
	closed bool
	notify chan struct{}
}

func newOutQueue(capacity int) *outQueue {
	return &outQueue{
		frames: make([]Frame, 0, capacity),
		cap:    capacity,
		notify: make(chan struct{}, 1),
	}
}

func (q *outQueue) signal() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

// push enqueues f. Droppable frames (video, sound) are refused when full. Non-droppable frames
// atomically drop queued video and sound frames while preserving the exact FIFO order of all other frames.
// Enqueueing TypeVideoConfig proactively strips all queued video frames so stale frames from a
// prior generation are never sent after a new config (without flagging congestion).
func (q *outQueue) push(f Frame, droppable bool) (ok bool, evictedVideo bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false, false
	}
	if f.Type == TypeVideoConfig {
		kept := q.frames[:0]
		for _, item := range q.frames {
			if item.Type == TypeVideo || item.Type == TypeVideoV2 {
				continue
			}
			kept = append(kept, item)
		}
		clear(q.frames[len(kept):])
		q.frames = kept
	}
	if len(q.frames) >= q.cap {
		if droppable {
			return false, false
		}
		kept := q.frames[:0]
		dropped := 0
		for _, item := range q.frames {
			switch item.Type {
			case TypeVideo, TypeVideoV2:
				dropped++
			case TypeAudio:
				// Sound makes room too; losing it needs no key frame.
			default:
				kept = append(kept, item)
			}
		}
		// Zero trailing slots so dropped video payloads can be garbage collected.
		clear(q.frames[len(kept):])
		q.frames = kept
		evictedVideo = dropped > 0
		if len(q.frames) >= q.cap {
			return false, evictedVideo
		}
	}
	q.frames = append(q.frames, f)
	q.signal()
	return true, evictedVideo
}

// pop blocks until a frame is available or the queue is closed and drained.
func (q *outQueue) pop() (Frame, bool) {
	for {
		q.mu.Lock()
		if len(q.frames) > 0 {
			f := q.frames[0]
			copy(q.frames, q.frames[1:])
			q.frames[len(q.frames)-1] = Frame{}
			q.frames = q.frames[:len(q.frames)-1]
			q.mu.Unlock()
			return f, true
		}
		if q.closed {
			q.mu.Unlock()
			return Frame{}, false
		}
		q.mu.Unlock()
		<-q.notify
	}
}

func (q *outQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.signal()
}

func (r *run) stop(reason string) {
	r.stopOnce.Do(func() { r.stopCh <- reason })
	r.cancelMu.Lock()
	if r.cancel != nil {
		r.cancel() // also interrupts a start that is still waiting for the guard or capture
	}
	r.cancelMu.Unlock()
}

func (r *run) wait(d time.Duration) {
	select {
	case <-r.done:
	case <-time.After(d):
	}
}

// admit decides whether a new connection may become the session.
func (m *Manager) admit(conn net.Conn) {
	log := m.d.Logger
	ta, ok := conn.RemoteAddr().(*net.TCPAddr)
	var src netip.Addr
	if ok {
		src, _ = netip.AddrFromSlice(ta.IP)
		src = src.Unmap()
	}
	if !ok || !src.IsValid() || m.d.IsOwnDevice == nil || !m.d.IsOwnDevice(src) {
		log.Warn("mac remote control: refused a connection from a device that is not the owner's", "from", conn.RemoteAddr().String())
		conn.Close()
		return
	}
	r := &run{m: m, conn: conn, addr: src, stopCh: make(chan string, 1), done: make(chan struct{}), probe: make(chan struct{}, 1)}
	m.mu.Lock()
	if !m.enabled || m.cur != nil {
		busy := m.cur != nil
		if cur := m.cur; m.enabled && cur != nil && cur.active && cur.addr == src && !cur.login {
			// Only the existing session can determine liveness. Never replace m.cur
			// or stop its guard here, even if the new connection is from the same IP.
			select {
			case cur.probe <- struct{}{}:
			default:
			}
		}
		m.mu.Unlock()
		if busy {
			_ = conn.SetWriteDeadline(time.Now().Add(m.d.HandshakeTimeout))
			_, _ = conn.Write(Frame{Type: TypeBusy}.Encode())
		}
		conn.Close()
		return
	}
	m.cur = r
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		if m.cur == r {
			m.cur = nil
		}
		m.mu.Unlock()
		close(r.done)
	}()
	reason := r.serve()
	m.recordEnd(reason)
	log.Info("mac remote control session ended", "controller", r.name, "from", src.String(), "reason", reason)
	if r.disable {
		go func() { _ = m.Disable() }()
	}
}

// consoleProblem is non-empty when the user at the console is not the one who switched remote
// control on (or nobody is logged in).
func (r *run) consoleProblem() string {
	d := r.m.d
	if d.ConsoleUID == nil || d.Store == nil {
		return ""
	}
	uid, err := d.ConsoleUID()
	if err != nil {
		return "no user is logged in at the Mac"
	}
	want := d.Store.Load().EnabledUID
	if want == 0 {
		return "remote control was switched on before this Mac recorded who did: switch it on again"
	}
	if uid != want {
		return "another user is using this Mac"
	}
	return ""
}

// handoverTrace is local to one desktop admission. Only timings and fixed result codes
// diagnostics ride the existing ready/reject frame. No extra handshake or IO.
type handoverTrace struct {
	ctx             context.Context // ends with the session
	by              time.Time       // when the hand-over is given up
	lockOK          bool            // the screen lock setting was read and is right
	start, last     time.Time
	ms              map[string]int64
	rounds          []preflightRound
	captureAttempts int
}

type preflightRound struct {
	MS     map[string]int64 `json:"ms"`
	Result string           `json:"result"`
}

// Never forward raw launcher errors, paths or command output in the trace.
func preflightResult(err error) string {
	if err == nil {
		return "ok"
	}
	var nr *NotReadyError
	if !errors.As(err, &nr) {
		return "failed"
	}
	switch nr.Code {
	case "unsupported-os", "no-console-user":
		return nr.Code
	case "screen-lock":
		if nr.Unanswered {
			return "lock-timeout"
		}
		return "screen-lock"
	case "permissions":
		if len(nr.Missing) > 0 {
			return "missing"
		}
		msg := strings.TrimPrefix(nr.Msg, "could not check the permissions: ")
		switch {
		case msg == "the permission check did not connect in time":
			return "connect-timeout"
		case strings.HasPrefix(msg, "start the permission check:"):
			return "launch-failed"
		case strings.HasPrefix(msg, "listen for the permission check:"):
			return "listen-failed"
		case strings.HasPrefix(msg, "no answer from the permission check:"):
			return "no-answer"
		case strings.HasPrefix(msg, "unreadable permission check:"), msg == "incomplete permission check":
			return "invalid-answer"
		}
		return "permissions"
	}
	return "failed"
}

func (t *handoverTrace) checkOnce(check func() error) error {
	if t == nil {
		return check()
	}
	ms := make(map[string]int64)
	t.rounds = append(t.rounds, preflightRound{MS: ms})
	start := time.Now()
	err := check()
	ms["total"] = time.Since(start).Milliseconds()
	t.rounds[len(t.rounds)-1].Result = preflightResult(err)
	return err
}

func (t *handoverTrace) mark(stage string) {
	if t == nil {
		return
	}
	now := time.Now()
	t.ms[stage] = now.Sub(t.last).Milliseconds()
	t.last = now
}

// Substeps are included in preflight and accumulate over all retries.
func (t *handoverTrace) add(stage string, since time.Time) {
	t.addMillis(stage, time.Since(since).Milliseconds())
}

func (t *handoverTrace) addMillis(stage string, elapsed int64) {
	if t != nil {
		t.ms[stage] += elapsed
		if n := len(t.rounds); n > 0 {
			t.rounds[n-1].MS[stage] += elapsed
		}
	}
}

// addAll adds the parts of a step. Like add, they accumulate over all retries.
func (t *handoverTrace) addAll(parts map[string]int64) {
	for stage, ms := range parts {
		t.ms[stage] += ms
	}
}

func (t *handoverTrace) attach(payload map[string]any) {
	if t == nil {
		return
	}
	t.ms["total"] = time.Since(t.start).Milliseconds()
	payload["handover_ms"] = t.ms
	payload["preflight_attempts"] = len(t.rounds)
	if len(t.rounds) > 0 {
		payload["preflight_rounds"] = t.rounds
	}
	payload["capture_attempts"] = t.captureAttempts
}

func (r *run) reject(reason string) string { return r.rejectWith(reason, "", nil) }

// rejectWith tells the controller why, with a code and the missing permissions when there are any.
func (r *run) rejectWith(reason, code string, missing []string) string {
	v := map[string]any{"reason": reason}
	if code != "" {
		v["code"] = code
	}
	if len(missing) > 0 {
		v["missing"] = missing
	}
	r.trace.attach(v)
	_, _ = r.conn.Write(JSONFrame(TypeReject, v).Encode())
	r.conn.Close()
	return "rejected: " + reason
}

// serve runs the whole session and returns why it ended.
func (r *run) serve() string {
	m, d := r.m, r.m.d
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.cancelMu.Lock()
	r.cancel = cancel
	r.cancelMu.Unlock()

	// 1. The controller must introduce itself.
	_ = r.conn.SetReadDeadline(time.Now().Add(d.HandshakeTimeout))
	f, err := ReadFrame(r.conn, func(t byte) int {
		if t == TypeHello {
			return controllerLimit(t)
		}
		return -1
	})
	_ = r.conn.SetReadDeadline(time.Time{})
	if err != nil {
		r.conn.Close()
		return "no hello from the controller"
	}
	var hello struct {
		Version       int    `json:"version"`
		Name          string `json:"name"`
		Verify        bool   `json:"verify"`
		Audio         bool   `json:"audio"`          // play the Mac's sound on the controller for this session
		Files         bool   `json:"files"`          // copying files is allowed in this session
		VideoProtocol []int  `json:"video_protocol"` // optional V2 video protocol negotiation
	}
	if json.Unmarshal(f.Payload, &hello) != nil || hello.Version != ProtocolVersion {
		return r.reject("unsupported protocol version")
	}
	r.name = hello.Name
	r.audio = hello.Audio
	r.files = hello.Files
	r.ctlVideoProtos = hello.VideoProtocol
	if len(r.name) > 64 {
		r.name = r.name[:64]
	}

	// How long each stage takes, for working out what makes a session slow to come up.
	began := time.Now()
	step := func(name string) {
		d.Logger.Info("mac remote control: step", "step", name, "ms", time.Since(began).Milliseconds())
	}
	step("hello")

	// 0. A controller that brings an account and password has it checked first, in every state
	// of the Mac, before anything is covered or captured.
	if hello.Verify {
		if why := r.verifyPassword(ctx); why != "" {
			return why
		}
		step("password verified")
	}

	// 1a. Nobody logged in: the login window option, or a refusal.
	if d.ConsoleUID != nil {
		if _, err := d.ConsoleUID(); errors.Is(err, macremote.ErrNoConsoleUser) {
			r.login = true
			return r.serveLogin(ctx)
		}
	}

	// 1b. Only the user who switched remote control on may be at the console.
	if why := r.consoleProblem(); why != "" {
		return r.rejectWith(why, "other_user", nil)
	}

	// 1c. Enforce codec policy before starting guard or capture:
	// if this host disables all codecs, or disables H.264 while the controller only speaks V1,
	// reject immediately without covering or capturing the screen.
	policy := m.videoPolicy()
	if !policy.AnyAllowed() {
		return r.rejectWith("video codecs are disabled by policy", video.CodeCodecPolicy, nil)
	}
	if video.NegotiateProtocol(r.ctlVideoProtos, policy.ProtocolVersions(true)) == 0 {
		return r.rejectWith("H.264 is disabled by policy; controller must support video protocol v2", video.CodeCodecPolicy, nil)
	}

	// Right after a login at the login window the user's session starts no new agents for about
	// half a minute (real Mac, 2026-12-15): the permission check and the guard are both agents
	// there, so a hand-over gives them until handoverBy instead of their usual few seconds. The
	// displays stay held down and black meanwhile.
	m.mu.Lock()
	handover, handoverBy := m.suppressStop, m.suppressBy
	handingOver := handover != nil
	handoverStart := m.suppressSince
	m.mu.Unlock()
	if limit := time.Now().Add(d.HandoverWait); handingOver && limit.Before(handoverBy) {
		handoverBy = limit
	}

	preflight := d.Preflight
	if handingOver {
		r.trace = &handoverTrace{ctx: ctx, by: handoverBy, start: handoverStart, last: began, ms: map[string]int64{
			"login_reconnect": max(0, began.Sub(handoverStart).Milliseconds()),
		}}
		r.trace.mark("admission")
		if m.timedPreflight != nil {
			preflight = func() error { return m.timedPreflight(r.trace) }
		}
	}

	// 2. The Mac must be able to lock itself and have what the session needs. During a hand-over
	// the guard is started meanwhile: every new process waits for the user's session to come up,
	// and one after the other they would wait in turn. It covers nothing before the checks passed.
	var warm *guardWarmup
	if handingOver {
		warm = r.warmGuard(ctx, handoverBy)
		defer warm.drop()
	}
	if preflight != nil {
		for {
			err := r.trace.checkOnce(preflight)
			if err == nil {
				break
			}
			var nr *NotReadyError
			if errors.As(err, &nr) {
				// A check that did not answer (as opposed to a permission missing or a setting
				// that is wrong): during a hand-over that is the session still starting up, so
				// it is asked again.
				unanswered := (nr.Code == "permissions" && len(nr.Missing) == 0) || nr.Unanswered
				if handingOver && unanswered && time.Now().Before(handoverBy) {
					d.Logger.Info("mac remote control: a check is not up yet after the login; trying again", "code", nr.Code, "err", nr.Msg)
					select {
					case <-ctx.Done():
						return "controller went away"
					case <-time.After(time.Second):
					}
					continue
				}
				r.trace.mark("preflight")
				return r.rejectWith("this Mac is not ready: "+nr.Msg, nr.Code, nr.Missing)
			}
			r.trace.mark("preflight")
			return r.reject("this Mac is not ready: " + err.Error())
		}
	}

	r.trace.mark("preflight")
	step("preflight done")

	// 3. Guard first: nothing is captured before the screen is covered.
	startWait, helloWait := d.StartTimeout, time.Duration(0)
	if handingOver {
		startWait = time.Until(handoverBy)
		if startWait <= 0 {
			return r.reject("login handover expired")
		}
		helloWait = startWait
	}
	startCtx, startCancel := context.WithTimeout(ctx, startWait)
	defer startCancel()
	if g, ahead := warm.take(startCtx); g != nil {
		r.guard = g
		r.trace.ms["guard_ahead"] = ahead.Milliseconds()
	} else {
		r.guard = d.NewGuard(helloWait)
	}
	guardErr := r.guard.Start(startCtx)
	if timed, ok := r.guard.(interface{ StartupMillis() map[string]int64 }); handingOver && ok {
		for stage, ms := range timed.StartupMillis() {
			r.trace.ms[stage] = ms
		}
	}
	if guardErr != nil {
		r.trace.mark("guard")
		return r.reject("could not cover the screen: " + guardErr.Error())
	}
	r.guardUp = true
	r.trace.mark("guard")
	step("guard up")
	if handingOver {
		if !m.stopSuppressIf(handover) || !time.Now().Before(handoverBy) {
			return r.finish("login handover expired before the guard took over")
		}
		if reason := r.recoveryProblem(startCtx); reason != "" {
			return r.finish(reason)
		}
	} else {
		m.stopSuppress()
	}

	r.trace.mark("release")
	// 3b. The screen is covered: now wake the display (an unattended Mac is usually asleep) and
	// keep it awake. The overlay is already up, so waking never shows the desktop or lock screen.
	if d.Display != nil {
		var stopWake func()
		var err error
		if handingOver {
			stopWake, err = d.Display.BeginLoginWake()
		} else {
			err = d.Display.Wake()
		}
		if err != nil {
			d.Logger.Warn("mac remote control: waking the display failed", "err", err)
		}
		release, err := d.Display.Hold()
		if err != nil {
			d.Logger.Warn("mac remote control: could not keep the display awake", "err", err)
		}
		r.releaseDisplay = func() {
			if stopWake != nil {
				stopWake()
			}
			if release != nil {
				release()
			}
		}
	}

	r.trace.mark("wake_hold")
	// 4. Then the capture process, another agent in the user's session: during a hand-over it may
	// still not be let start (real Mac, 2026-12-16: the guard came up, the capture did not within
	// its 5 s), so it is tried again until the hand-over's time is up.
	startCapture := d.Capture.Start
	if handingOver {
		r.trace.captureAttempts++
		if pc, ok := d.Capture.(patientCapture); ok {
			startCapture = pc.StartPatiently
		}
	}
	link, err := startCapture(startCtx)
	for err != nil && handingOver && time.Now().Before(handoverBy) && startCtx.Err() == nil {
		d.Logger.Info("mac remote control: the capture process is not up yet after the login; trying again", "err", err)
		select {
		case <-startCtx.Done():
			return r.finish("login handover cancelled or timed out")
		case <-time.After(time.Second):
		}
		if why := r.recoveryProblem(startCtx); why != "" {
			return r.finish(why)
		}
		r.trace.captureAttempts++
		link, err = startCapture(startCtx)
	}
	if err != nil {
		return r.finish("capture process did not start: " + err.Error())
	}
	r.link = link
	if handingOver {
		if why := r.recoveryProblem(startCtx); why != "" {
			return r.finish(why)
		}
	}
	if timed, ok := link.(interface{ StartupMillis() map[string]int64 }); handingOver && ok {
		for stage, ms := range timed.StartupMillis() {
			r.trace.ms[stage] = ms
		}
	}
	r.trace.mark("capture")
	step("capture process up")
	if reason := r.prepareCapture(startCtx); reason != "" {
		if reason == video.CodeCodecPolicy {
			_, _ = r.conn.Write(JSONFrame(TypeReject, map[string]any{
				"reason": "video codec disallowed by policy",
				"code":   video.CodeCodecPolicy,
			}).Encode())
			return r.finish("rejected: video codec disallowed by policy")
		}
		return r.finish(reason)
	}
	r.trace.mark("displays")
	step("displays known")

	// 5. Tell the controller it is on.
	r.out = newOutQueue(64)
	writeFail := make(chan error, 1)
	go r.writer(writeFail)
	readyPayload := map[string]any{
		"version":         ProtocolVersion,
		"displays":        r.displaysArr,
		"virtual":         r.virtualOK,
		"clipboard":       true,
		"clipboard_image": true,
		"audio":           true,
		"files":           true,
	}
	if r.videoProto == video.ProtocolV2 {
		readyPayload["video_protocol"] = video.ProtocolV2
		if codecs := r.allowedHostCodecs(); len(codecs) > 0 {
			readyPayload["video_codecs"] = codecs
		}
	}
	r.trace.attach(readyPayload)
	r.sendCtl(JSONFrame(TypeReady, readyPayload), false)
	m.mu.Lock()
	r.active, r.since = true, time.Now().Unix()
	m.mu.Unlock()
	m.d.Logger.Info("mac remote control session started", "controller", r.name, "from", r.addr.String())
	r.lastCtl, r.lastCap = time.Now(), time.Now()

	ctl := make(chan Frame)
	ctlErr := make(chan error, 1)
	// Only launch off-loop. A pending agent cannot receive input or display
	// changes until the owner and guard are checked against its first display list.
	type launchResult struct {
		link CaptureLink
		err  error
	}
	var launched <-chan launchResult
	var settle, guardDeadline <-chan time.Time
	var recoveryDone, guardClosing <-chan struct{}
	var pending CaptureLink
	var recoveryCtx context.Context
	var cancelRecovery context.CancelFunc
	clearRecovery := func() {
		if cancelRecovery != nil {
			cancelRecovery()
			cancelRecovery = nil
		}
		if pending != nil {
			pending.Close()
			pending = nil
		}
		// Stop receiving before the next select. Otherwise a cancelled launch
		// can win over the guard's final event and replace its exit reason.
		launched = nil
		recoveryDone, guardClosing, settle = nil, nil, nil
	}
	end := func(why string) string {
		clearRecovery()
		return r.finish(why)
	}
	recoverCapture := func() string {
		r.link.Close()
		r.link = nil
		if r.restarted {
			return "capture process failed twice"
		}
		r.restarted = true
		recoveryCtx, cancelRecovery = context.WithTimeout(ctx, d.StartTimeout)
		recoveryDone = recoveryCtx.Done()
		guardClosing = r.guard.Closing()
		settle = time.After(d.CaptureRestartDelay)
		return r.consoleProblem()
	}
	quit := make(chan struct{})
	defer close(quit)
	go func() {
		for {
			// Bound a silent peer even when the session loop is awaiting a new
			// capture agent. Allow the full existing heartbeat detection window.
			_ = r.conn.SetReadDeadline(time.Now().Add(d.SilenceTimeout + d.HeartbeatEvery))
			f, err := ReadFrame(r.conn, controllerLimit)
			if err != nil {
				ctlErr <- err
				return
			}
			select {
			case ctl <- f:
			case <-quit:
				return
			}
		}
	}()

	tick := time.NewTicker(d.HeartbeatEvery)
	defer tick.Stop()
	var lastProbe time.Time
	// A user switch hands the screen to another account, whose desktop our overlay (in the
	// first user's session) does not cover: end and lock quickly.
	ownerTick := time.NewTicker(300 * time.Millisecond)
	defer ownerTick.Stop()
	for {
		var frames, starting <-chan Frame
		if pending != nil {
			starting = pending.Frames()
		}
		if r.link != nil {
			frames = r.link.Frames()
		}
		select {
		case reason := <-r.stopCh:
			return end(reason)
		case <-r.probe:
			now := time.Now()
			if now.Sub(r.lastCtl) >= d.HeartbeatEvery && now.Sub(lastProbe) >= d.HeartbeatEvery {
				lastProbe = now
				// Optional: a reconnect must never evict video or close a full queue.
				r.sendCtl(Frame{Type: TypePing}, true)
			}
		case err := <-ctlErr:
			if errors.Is(err, errFrameTooLarge) {
				return end("controller sent a frame that is not allowed")
			}
			r.controllerLost = true
			if errors.Is(err, os.ErrDeadlineExceeded) {
				return end("controller silent for too long")
			}
			return end("controller disconnected")
		case err := <-writeFail:
			r.controllerLost = true
			return end("controller connection failed: " + err.Error())
		case f := <-ctl:
			r.lastCtl = time.Now()
			if reason := r.fromController(f); reason != "" {
				return end(reason)
			}
		case f, ok := <-frames:
			if !ok {
				if reason := recoverCapture(); reason != "" {
					return end(reason)
				}
				continue
			}
			r.lastCap = time.Now()
			r.fromCapture(f)
		case ev := <-r.guard.Events():
			if reason := r.guardProblem(ev); reason != "" {
				return end(reason)
			}
		case <-settle:
			settle = nil
			if reason := r.recoveryProblem(recoveryCtx); reason != "" {
				return end(reason)
			}
			d.Logger.Warn("mac remote control: capture process lost, starting it again")
			resultCh := make(chan launchResult)
			launched = resultCh
			go func(start context.Context) {
				link, err := d.Capture.Start(start)
				select {
				case resultCh <- launchResult{link, err}:
				case <-start.Done():
					if link != nil {
						link.Close()
					}
				}
			}(recoveryCtx)
		case <-guardClosing:
			// Cancel immediately. Keep a deadline in case the final closed event is lost.
			clearRecovery()
			guardDeadline = time.After(d.StartTimeout)
		case <-guardDeadline:
			r.guardLost = true
			return end("the guard exited")
		case <-recoveryDone:
			return end("capture recovery timed out or was cancelled")
		case result := <-launched:
			pending = result.link
			if reason := r.recoveryProblem(recoveryCtx); reason != "" {
				return end(reason)
			}
			if result.err != nil {
				return end("capture process did not restart: " + result.err.Error())
			}
			r.captureVideoProtos, r.captureEncoders = nil, nil
		case f, ok := <-starting:
			if !ok {
				return end("capture process exited while restarting")
			}
			switch f.Type {
			case TypeCaptureHello:
				r.takeCaptureHello(f.Payload)
			case TypeDisplays:
				r.displayIDs = nil
				r.takeDisplays(f.Payload)
				if len(r.displayIDs) == 0 {
					continue
				}
				if reason := r.recoveryProblem(recoveryCtx); reason != "" {
					return end(reason)
				}
				r.link, pending = pending, nil
				if why := r.configureCapture(recoveryCtx); why != "" {
					r.link.Close()
					r.link = nil
					return end(why)
				}
				clearRecovery()
				if reason := r.finalizeCaptureStart(); reason != "" {
					return end(reason)
				}
				r.sendCtl(Frame{Type: TypeDisplays, Payload: r.displaysRaw}, false)
				r.lastCap = time.Now()
			}
		case <-ownerTick.C:
			if why := r.consoleProblem(); why != "" {
				return end(why)
			}
		case <-tick.C:
			now := time.Now()
			if now.Sub(r.lastCtl) > d.SilenceTimeout {
				r.controllerLost = true
				return end("controller silent for too long")
			}
			r.sendCtl(Frame{Type: TypePing}, false)
			r.maybeAdaptBitrate(now)
			if r.link != nil {
				limit := d.SilenceTimeout
				if now.Before(r.displayBusyUntil) {
					limit = d.DisplayChangeSilence
				}
				if now.Sub(r.lastCap) > limit {
					if reason := recoverCapture(); reason != "" {
						return end(reason)
					}
					continue
				}
				_ = r.link.Send(Frame{Type: TypePing})
			}
		}
	}
}

func (r *run) configureCapture(ctx context.Context) string {
	d := r.m.d
	if pid := r.guard.GuardPID(); pid > 0 {
		_ = r.link.Send(JSONFrame(TypeExcludePid, map[string]int{"pid": pid}))
	}
	if r.display != nil {
		_ = r.link.Send(Frame{Type: TypeSelectDisplay, Payload: r.display})
	}
	if r.virtual != nil {
		// Previous socket writes can block. Recheck immediately before replay.
		if why := r.recoveryProblem(ctx); why != "" {
			return why
		}
		r.displayBusyUntil = time.Now().Add(d.DisplayChangeSilence)
		_ = r.link.Send(Frame{Type: TypeVirtualDisplay, Payload: r.virtual})
	}
	if r.audio {
		_ = r.link.Send(JSONFrame(TypeAudioOn, map[string]bool{"on": true}))
	}
	if r.files {
		_ = r.link.Send(JSONFrame(TypeFilesOn, map[string]bool{"on": true}))
	}
	return ""
}

// prepareCapture tells a fresh capture process what to leave out and how to run, and waits
// for its hello + display list. In V2 sessions it does NOT send legacy TypeConfig or TypeKeyframe
// before TypeVideoCapabilities/TypeVideoSelect so the capture process never races ahead with
// default H.264 frames.
func (r *run) prepareCapture(ctx context.Context) string {
	d := r.m.d
	if why := r.configureCapture(ctx); why != "" {
		return why
	}
	r.captureVideoProtos = nil
	r.captureEncoders = nil

	wait := time.NewTimer(d.StartTimeout)
	defer wait.Stop()
	for {
		select {
		case f, ok := <-r.link.Frames():
			if !ok {
				return "capture process exited while starting"
			}
			switch f.Type {
			case TypeCaptureHello:
				r.takeCaptureHello(f.Payload)
			case TypeDisplays:
				r.takeDisplays(f.Payload)
				return r.finalizeCaptureStart()
			}
		case reason := <-r.stopCh:
			return reason
		case <-wait.C:
			return "capture process sent no display list"
		case <-ctx.Done():
			return "starting was cancelled"
		}
	}
}

func (r *run) takeCaptureHello(payload []byte) {
	var h struct {
		VideoProtocol []int                   `json:"video_protocol"`
		VideoEncoders []video.CodecCapability `json:"video_encoders"`
	}
	if json.Unmarshal(payload, &h) != nil {
		return
	}
	r.captureVideoProtos = h.VideoProtocol
	var valid []video.CodecCapability
	for _, enc := range h.VideoEncoders {
		if enc.Validate() == nil {
			valid = append(valid, enc)
		}
	}
	r.captureEncoders = valid
}

func (r *run) finalizeCaptureStart() string {
	policy := r.m.videoPolicy()
	capSupportsV2 := false
	for _, v := range r.captureVideoProtos {
		if v == video.ProtocolV2 {
			capSupportsV2 = true
			break
		}
	}
	hostProtos := policy.ProtocolVersions(capSupportsV2)
	proto := video.NegotiateProtocol(r.ctlVideoProtos, hostProtos)
	if proto == 0 {
		return video.CodeCodecPolicy
	}
	if r.videoProto == 0 {
		r.videoProto = proto
	} else if r.videoProto == video.ProtocolV2 && proto != video.ProtocolV2 {
		return "restarted capture process does not support video protocol v2"
	}

	if r.videoProto == video.ProtocolV2 {
		// On restart after captureLost, resume encoding with min_generation = lastForwardedGen + 1.
		// On initial handshake, wait for controller TypeVideoCapabilities before sending TypeVideoSelect.
		if r.videoSelect != nil {
			sel := *r.videoSelect
			sel.MinGeneration = r.lastForwardedGen + 1
			if r.curBitrate > 0 {
				sel.Bitrate = r.curBitrate
			}
			r.videoSelect = &sel
			_ = r.link.Send(JSONFrame(TypeVideoSelect, sel))
		}
		return ""
	}

	// Legacy V1 startup: send TypeConfig and TypeKeyframe immediately.
	cfg := r.config
	if cfg == nil {
		cfg = []byte("{}")
	}
	_ = r.link.Send(Frame{Type: TypeConfig, Payload: cfg})
	_ = r.link.Send(Frame{Type: TypeKeyframe})
	return ""
}

func (r *run) takeDisplays(payload []byte) {
	var v struct {
		Displays json.RawMessage `json:"displays"`
		Virtual  bool            `json:"virtual"`
	}
	var list []struct {
		ID    uint32  `json:"id"`
		W     int     `json:"w"`
		H     int     `json:"h"`
		Scale float64 `json:"scale"`
		Main  bool    `json:"main"`
	}
	if json.Unmarshal(payload, &v) != nil || json.Unmarshal(v.Displays, &list) != nil {
		return
	}
	r.displayIDs = map[uint32]bool{}
	for _, x := range list {
		r.displayIDs[x.ID] = true
		if x.Main || (r.displayW == 0 && x.W > 0 && x.H > 0) {
			scale := x.Scale
			if scale <= 0 {
				scale = 1
			}
			r.displayW = int(float64(x.W) * scale)
			r.displayH = int(float64(x.H) * scale)
		}
	}
	r.displaysRaw = append(json.RawMessage(nil), payload...)
	r.displaysArr = append(json.RawMessage(nil), v.Displays...)
	r.virtualOK = v.Virtual
}

func (r *run) guardProblem(ev macremote.Event) string {
	switch ev.Kind {
	case "local-exit":
		r.disable = true
		return "the person at the Mac used the exit gesture"
	case "fail":
		r.guardLost = true
		return "the guard failed: " + ev.Detail
	case "closed":
		if ev.Detail != "stopped" {
			r.guardLost = true
			return "the guard exited"
		}
	}
	return ""
}

// A queued logout must win even when select picked the launch result or displays first.
func (r *run) recoveryProblem(ctx context.Context) string {
	if reason := r.consoleProblem(); reason != "" {
		return reason
	}
	for {
		select {
		case ev := <-r.guard.Events():
			if reason := r.guardProblem(ev); reason != "" {
				return reason
			}
		case reason := <-r.stopCh:
			return reason
		case <-r.guard.Closing():
			r.guardLost = true
			return "the guard exited"
		case <-ctx.Done():
			return "capture recovery cancelled"
		default:
			return ""
		}
	}
}

// fromController applies one frame from the controller; it returns a reason to end the session.
func (r *run) fromController(f Frame) string {
	switch f.Type {
	case TypePing:
		r.sendCtl(Frame{Type: TypePong}, false)
	case TypePong:
	case TypeKeyframe:
		if r.link != nil && (r.videoProto != video.ProtocolV2 || r.videoSelect != nil) {
			_ = r.link.Send(f)
		}
	case TypeInput:
		if r.link != nil {
			_ = r.link.Send(f)
		}
	case TypeUnlock:
		// The password goes straight through; it is never stored or logged here.
		if r.link != nil {
			_ = r.link.Send(f)
		}
		for i := range f.Payload {
			f.Payload[i] = 0
		}
	case TypeConfig:
		clean, err := sanitizeConfig(f.Payload)
		if err != nil {
			return "controller sent a malformed config"
		}
		r.config = clean
		want := parseConfigBitrate(clean)
		r.setWantedBitrate(want, time.Now())
		if r.link != nil && (r.videoProto != video.ProtocolV2 || r.videoSelect != nil) {
			payload := clean
			if r.curBitrate > 0 && r.curBitrate < want {
				payload = r.configWithBitrate(r.curBitrate)
			}
			_ = r.link.Send(Frame{Type: TypeConfig, Payload: payload})
		}
	case TypeVirtualDisplay:
		var v struct {
			Off   bool `json:"off"`
			W     int  `json:"w"`
			H     int  `json:"h"`
			Scale int  `json:"scale"`
		}
		if json.Unmarshal(f.Payload, &v) != nil {
			return ""
		}
		if !v.Off && (v.W < 320 || v.W > 4096 || v.H < 200 || v.H > 4096 || v.Scale < 100 || v.Scale > 500) {
			return ""
		}
		if v.Off {
			r.virtual = nil
		} else {
			r.virtual = append([]byte(nil), f.Payload...)
		}
		if r.m != nil && r.m.d.Logger != nil {
			r.m.d.Logger.Info("mac remote control: virtual display request",
				"off", v.Off, "w", v.W, "h", v.H, "scale", v.Scale)
		}
		if r.link != nil {
			r.displayBusyUntil = time.Now().Add(r.m.d.DisplayChangeSilence)
			_ = r.link.Send(f)
		}
	case TypeDisplayMode:
		var v struct {
			ID uint32 `json:"id"`
			W  int    `json:"w"`
			H  int    `json:"h"`
		}
		if json.Unmarshal(f.Payload, &v) != nil || !r.displayIDs[v.ID] || v.W < 320 || v.W > 16384 || v.H < 200 || v.H > 16384 {
			return ""
		}
		if r.link != nil {
			r.displayModeChanged = true
			_ = r.link.Send(f)
		}
	case TypeSelectDisplay:
		var v struct {
			ID uint32 `json:"id"`
		}
		if json.Unmarshal(f.Payload, &v) != nil || !r.displayIDs[v.ID] {
			return ""
		}
		r.display = append([]byte(nil), f.Payload...)
		if r.link != nil {
			_ = r.link.Send(f)
		}
	case TypeClipboard:
		// Text only: the capture process puts it on the clipboard as it is. Never logged.
		if r.link != nil && utf8.Valid(f.Payload) {
			_ = r.link.Send(f)
		}
	case TypeClipboardImage:
		// PNG image bytes for the Mac clipboard. Never logged.
		if r.link != nil && isValidPNG(f.Payload) {
			_ = r.link.Send(f)
		}
	case TypeFileOffer, TypeFileData, TypeFileCancel, TypeMacFileRead:
		// Only when the controller allowed files; the capture process checks the offer itself.
		// Nothing about the files is logged.
		if r.files && r.link != nil {
			_ = r.link.Send(f)
		}
	case TypeVideoCapabilities:
		if r.videoProto != video.ProtocolV2 {
			return "controller sent a frame that is not allowed"
		}
		return r.handleVideoCapabilities(f.Payload)
	case TypeVideoReady:
		if r.videoProto != video.ProtocolV2 {
			return "controller sent a frame that is not allowed"
		}
		if ready, err := video.ParseReady(f.Payload); err != nil {
			r.m.d.Logger.Warn("mac remote control: malformed video_ready", "err", err)
		} else if ready.Generation >= r.lastForwardedGen {
			r.m.d.Logger.Info("mac remote control: video ready",
				"generation", ready.Generation, "codec", ready.Codec,
				"acceleration", ready.Acceleration, "first_frame_ms", ready.FirstFrameMs)
		}
	case TypeVideoFallback:
		if r.videoProto != video.ProtocolV2 {
			return "controller sent a frame that is not allowed"
		}
		return r.handleVideoFallback(f.Payload)
	case TypeVideoFeedback:
		if r.videoProto != video.ProtocolV2 {
			return "controller sent a frame that is not allowed"
		}
		// Phase 1: log and observe only; never trigger automatic codec switching.
		if fb, err := video.ParseFeedback(f.Payload); err == nil && fb.Generation >= r.lastForwardedGen {
			r.m.d.Logger.Debug("mac remote control: video feedback",
				"generation", fb.Generation, "interval_ms", fb.IntervalMs,
				"received", fb.ReceivedFrames, "decoded", fb.DecodedFrames,
				"rendered", fb.RenderedFrames, "decode_p95_us", fb.DecodeP95Us,
				"queue_depth", fb.QueueDepth, "dropped", fb.DroppedFrames)
		}
	default:
		return "controller sent a frame that is not allowed"
	}
	return ""
}

func (r *run) allowedHostCodecs() []string {
	policy := r.m.videoPolicy()
	seen := make(map[string]bool, len(r.captureEncoders))
	var out []string
	for _, enc := range r.captureEncoders {
		if !policy.Allows(enc.Codec) || seen[enc.Codec] {
			continue
		}
		if enc.Codec == video.CodecAV1 && enc.Acceleration != video.AccelHardware {
			continue
		}
		seen[enc.Codec] = true
		out = append(out, enc.Codec)
	}
	return out
}

func (r *run) currentVideoTarget() video.Target {
	w, h := r.displayW, r.displayH
	if w <= 0 || h <= 0 {
		w, h = 1920, 1080
	}
	fps := 60
	var cfg captureConfig
	if len(r.config) > 0 && json.Unmarshal(r.config, &cfg) == nil {
		if cfg.FPS != nil && *cfg.FPS > 0 {
			fps = *cfg.FPS
		}
		if cfg.MaxEdge != nil && *cfg.MaxEdge > 0 {
			long := max(w, h)
			if long > *cfg.MaxEdge {
				w = max(video.MinWidthHeight, w*(*cfg.MaxEdge)/long)
				h = max(video.MinWidthHeight, h*(*cfg.MaxEdge)/long)
			}
		}
	}
	return video.Target{Width: w, Height: h, FPS: fps}
}

func (r *run) buildVideoSelect(ch video.Choice) video.Select {
	bitrate := r.curBitrate
	if bitrate <= 0 {
		bitrate = r.targetBitrate()
	}
	maxEdge := 2560
	kf := 10.0
	var cfg captureConfig
	if len(r.config) > 0 && json.Unmarshal(r.config, &cfg) == nil {
		if cfg.MaxEdge != nil && *cfg.MaxEdge > 0 {
			maxEdge = *cfg.MaxEdge
		}
		if cfg.KeyFrames != nil && *cfg.KeyFrames >= video.MinKeyframeSeconds {
			kf = *cfg.KeyFrames
		}
	}
	return video.Select{
		Codec:           ch.Codec,
		Profile:         ch.Profile,
		MinGeneration:   r.lastForwardedGen + 1,
		FPS:             ch.FPS,
		Bitrate:         bitrate,
		MaxEdge:         maxEdge,
		KeyframeSeconds: kf,
		LowLatency:      ch.LowLatency,
	}
}

func (r *run) handleVideoCapabilities(payload []byte) string {
	caps, err := video.ParseCapabilities(payload)
	if err != nil {
		return "controller sent malformed video capabilities"
	}
	r.videoSelector = video.NewSelector(r.m.videoPolicy(), r.captureEncoders, caps, r.currentVideoTarget())
	ch, err := r.videoSelector.Select()
	if err != nil {
		code := video.ReasonCodecUnsupported
		if errors.Is(err, video.ErrDisallowedByPolicy) {
			code = video.CodeCodecPolicy
		}
		r.sendCtl(JSONFrame(TypeError, map[string]string{"code": code, "detail": err.Error()}), false)
		return "no mutually supported allowed video codec"
	}
	sel := r.buildVideoSelect(ch)
	r.videoSelect = &sel
	if r.m != nil && r.m.d.Logger != nil {
		r.m.d.Logger.Info("mac remote control: video selected",
			"preference", caps.Preference, "codec", sel.Codec, "profile", sel.Profile,
			"fps", sel.FPS, "bitrate", sel.Bitrate, "max_edge", sel.MaxEdge, "min_generation", sel.MinGeneration)
	}
	if r.link != nil {
		_ = r.link.Send(JSONFrame(TypeVideoSelect, sel))
	}
	return ""
}

func (r *run) handleVideoFallback(payload []byte) string {
	fb, err := video.ParseFallback(payload)
	if err != nil {
		r.m.d.Logger.Warn("mac remote control: malformed video_fallback", "err", err)
		return ""
	}
	if r.videoSelector == nil {
		return ""
	}
	next, err := r.videoSelector.HandleFallback(fb, r.lastForwardedGen)
	if errors.Is(err, video.ErrStaleGeneration) {
		r.m.d.Logger.Info("mac remote control: ignoring stale video fallback",
			"got_gen", fb.Generation, "active_gen", r.lastForwardedGen, "codec", fb.FailedCodec, "reason", fb.Reason)
		return ""
	}
	if err != nil {
		code := video.ReasonCodecUnsupported
		if errors.Is(err, video.ErrDisallowedByPolicy) {
			code = video.CodeCodecPolicy
		}
		r.m.d.Logger.Warn("mac remote control: video fallback exhausted",
			"failed_codec", fb.FailedCodec, "reason", fb.Reason, "err", err)
		r.sendCtl(JSONFrame(TypeError, map[string]string{"code": code, "detail": err.Error()}), false)
		return "no fallback video codec available"
	}
	sel := r.buildVideoSelect(next)
	r.videoSelect = &sel
	r.m.d.Logger.Info("mac remote control: switching video codec after fallback",
		"failed_codec", fb.FailedCodec, "reason", fb.Reason,
		"next_codec", sel.Codec, "min_generation", sel.MinGeneration)
	if r.link != nil {
		_ = r.link.Send(JSONFrame(TypeVideoSelect, sel))
	}
	return ""
}

// fromCapture forwards what the capture process produced.
func (r *run) fromCapture(f Frame) {
	switch f.Type {
	case TypeVideo:
		if r.videoProto == video.ProtocolV2 || !r.m.videoPolicy().AllowsH264() {
			return
		}
		if len(f.Payload) < video.V1HeaderSize {
			return
		}
		key := f.Payload[16]&1 == 1
		r.forwardVideoFrame(f, key)
	case TypeVideoConfig:
		if r.videoProto != video.ProtocolV2 {
			return
		}
		cfg, err := video.ParseConfig(f.Payload)
		if err != nil || !r.m.videoPolicy().Allows(cfg.Codec) || cfg.Generation <= r.lastForwardedGen {
			return
		}
		r.lastForwardedGen = cfg.Generation
		r.activeCodecID = cfg.CodecID
		r.activeCodec = cfg.Codec
		if r.m != nil && r.m.d.Logger != nil {
			r.m.d.Logger.Info("mac remote control: video config",
				"generation", cfg.Generation, "codec", cfg.Codec,
				"width", cfg.Width, "height", cfg.Height, "fps", cfg.FPS, "bitrate", cfg.Bitrate)
		}
		// Reset congestion/keyframe gate and proactively evict stale queued video frames.
		r.evictedVideo.Store(false)
		r.needKey = false
		r.sendCtl(f, false)
	case TypeVideoV2:
		if r.videoProto != video.ProtocolV2 {
			return
		}
		hdr, err := video.DecodeV2Header(f.Payload)
		if err != nil || r.lastForwardedGen == 0 || hdr.Generation != r.lastForwardedGen || hdr.CodecID != r.activeCodecID {
			return
		}
		if !r.m.videoPolicy().Allows(hdr.Codec()) {
			return
		}
		r.forwardVideoFrame(f, hdr.Keyframe())
	case TypeDisplays:
		r.takeDisplays(f.Payload)
		r.sendCtl(f, false)
	case TypeUnlockResult, TypeError:
		r.sendCtl(f, false)
	case TypeStats, TypeCursor:
		// High-frequency periodic updates (1–10 Hz): drop when the queue is full so a brief Wi-Fi
		// hiccup never trips "controller too slow" and tears down the session.
		r.sendCtl(f, true)
	case TypeCaptureClipboard:
		if utf8.Valid(f.Payload) {
			r.sendCtl(f, false)
		}
	case TypeCaptureClipboardImage:
		if isValidPNG(f.Payload) {
			r.sendCtl(f, false)
		}
	case TypeAudio:
		// Sound the controller did not ask for is not passed on; sound that does not fit is dropped.
		if r.audio && len(f.Payload) > 8 {
			r.sendCtl(f, true)
		}
	case TypeAudioState:
		r.sendCtl(f, false)
	case TypeFileRead, TypeFileState, TypeMacFileOffer, TypeMacFileData:
		if r.files {
			r.sendCtl(f, false)
		}
	}
}

func (r *run) forwardVideoFrame(f Frame, key bool) {
	if r.evictedVideo.Swap(false) {
		r.needKey = true // pictures were thrown away from the queue: wait for the next key frame
		r.onCongestion(time.Now())
		if r.link != nil {
			r.lastKeyReq = time.Now()
			_ = r.link.Send(Frame{Type: TypeKeyframe})
		}
	}
	if r.needKey && !key {
		return
	}
	if r.sendCtl(f, true) {
		if key {
			r.needKey = false
		}
		return
	}
	// The controller cannot keep up: drop until the next key frame, ask for one, and lower bitrate.
	r.needKey = true
	r.onCongestion(time.Now())
	if time.Since(r.lastKeyReq) > time.Second && r.link != nil {
		r.lastKeyReq = time.Now()
		_ = r.link.Send(Frame{Type: TypeKeyframe})
	}
}

// sendCtl queues a frame for the controller; droppable frames are refused when the queue is full.
func (r *run) sendCtl(f Frame, droppable bool) bool {
	ok, evicted := r.out.push(f, droppable)
	if evicted {
		r.evictedVideo.Store(true)
	}
	if ok {
		return true
	}
	if droppable {
		return false
	}
	// Even dropping all queued picture frames did not make room: the controller is far behind.
	go r.stop("controller too slow")
	return false
}

func (r *run) writer(fail chan<- error) {
	for {
		f, ok := r.out.pop()
		if !ok {
			return
		}
		_ = r.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		start := time.Now()
		if _, err := r.conn.Write(f.Encode()); err != nil {
			select {
			case fail <- err:
			default:
			}
			return
		}
		if time.Since(start) >= congestionWriteThreshold {
			r.writeSlow.Store(true)
		}
	}
}

func parseConfigBitrate(raw []byte) int {
	var v struct {
		Bitrate int `json:"bitrate"`
	}
	if json.Unmarshal(raw, &v) == nil && v.Bitrate > 0 {
		return v.Bitrate
	}
	return defaultAdaptiveBitrate
}

func (r *run) targetBitrate() int {
	if r.wantBitrate > 0 {
		return r.wantBitrate
	}
	return defaultAdaptiveBitrate
}

func (r *run) configWithBitrate(bps int) []byte {
	m := map[string]any{}
	if len(r.config) > 0 {
		_ = json.Unmarshal(r.config, &m)
	}
	m["bitrate"] = bps
	b, err := json.Marshal(m)
	if err != nil {
		return r.config
	}
	return b
}

// onCongestion backs off the encoder bitrate multiplicatively so a congested Wi-Fi / overlay link
// drains its bufferbloat instead of accumulating multi-second latency.
// setWantedBitrate takes the controller's own choice. Only a rate that congestion brought down
// climbs back in steps: a phone returning from the background asked for the low rate itself, and
// a slow write while it slept says nothing about the link now.
func (r *run) setWantedBitrate(want int, now time.Time) {
	lowered := r.curBitrate > 0 && r.curBitrate < r.targetBitrate()
	r.wantBitrate = want
	if !lowered || r.curBitrate > want || now.Sub(r.lastCongestion) >= bitrateRecoverWait {
		r.curBitrate = want
	}
}

func (r *run) onCongestion(now time.Time) {
	r.lastCongestion = now
	if !r.lastBitrateStep.IsZero() && now.Sub(r.lastBitrateStep) < congestionCooldown {
		return
	}
	base := r.curBitrate
	if base <= 0 {
		base = r.targetBitrate()
	}
	next := base / 2
	if next < minAdaptiveBitrate {
		next = minAdaptiveBitrate
	}
	if next >= base {
		return
	}
	r.curBitrate = next
	r.lastBitrateStep = now
	if r.link != nil {
		_ = r.link.Send(Frame{Type: TypeConfig, Payload: r.configWithBitrate(next)})
	}
	if r.m != nil && r.m.d.Logger != nil {
		r.m.d.Logger.Info("mac remote control: lowered bitrate due to congestion", "bitrate", next)
	}
}

// maybeAdaptBitrate checks for slow TCP writes and gradually restores bitrate once the link has
// stayed clear of congestion.
func (r *run) maybeAdaptBitrate(now time.Time) {
	if r.writeSlow.Swap(false) {
		r.onCongestion(now)
		return
	}
	want := r.targetBitrate()
	if r.curBitrate <= 0 || r.curBitrate >= want {
		return
	}
	if now.Sub(r.lastCongestion) < bitrateRecoverWait || now.Sub(r.lastBitrateStep) < bitrateRecoverEvery {
		return
	}
	step := r.curBitrate / 4
	if step < 500_000 {
		step = 500_000
	}
	next := r.curBitrate + step
	if next > want {
		next = want
	}
	r.curBitrate = next
	r.lastBitrateStep = now
	if r.link != nil {
		_ = r.link.Send(Frame{Type: TypeConfig, Payload: r.configWithBitrate(next)})
	}
	if r.m != nil && r.m.d.Logger != nil {
		r.m.d.Logger.Info("mac remote control: raised bitrate after recovery", "bitrate", next)
	}
}

// isValidPNG checks the 8-byte PNG signature and non-trivial length.
func isValidPNG(b []byte) bool {
	return len(b) >= 24 &&
		b[0] == 0x89 && b[1] == 'P' && b[2] == 'N' && b[3] == 'G' &&
		b[4] == 0x0d && b[5] == 0x0a && b[6] == 0x1a && b[7] == 0x0a
}

// isDisplayRestoreAck reports whether a TypeDisplays payload confirms that virtual display and
// real display modes have been restored (ignoring older display lists already queued in the pipe).
func isDisplayRestoreAck(payload []byte) bool {
	var v struct {
		VirtualActive bool `json:"virtual_active"`
		Restored      bool `json:"restored"`
	}
	return json.Unmarshal(payload, &v) == nil && !v.VirtualActive && v.Restored
}

// finish ends the session the same way for every reason: restore real screens while awake,
// release the display hold, lock the Mac, then uncover, stop capture, and hang up.
func (r *run) finish(reason string) string {
	d := r.m.d
	log := d.Logger
	began := time.Now()
	defer func() {
		log.Info("mac remote control: cleanup complete", "ms", time.Since(began).Milliseconds())
	}()
	if r.out != nil {
		_, _ = r.out.push(JSONFrame(TypeEnd, map[string]string{"reason": reason}), false)
	}
	// The real screens come back from mirroring before the lock, and the guard has to cover each
	// of them again: on a slow round the desktop showed for a moment (real Mac, 2026-12-15). So
	// the physical displays are held black from here until the screen is locked and uncovered.
	if r.guardUp && !r.guardLost {
		r.guard.Ending()
	}
	if r.guardUp && !r.guardLost && d.Blackout != nil {
		if release, err := d.Blackout(); err != nil {
			log.Warn("mac remote control: could not black out the displays for the ending", "err", err)
		} else {
			// Held on after the end: the system calls the session locked at once (the guard reports
			// it within 0.2 s) but the display only goes dark about a second later, and in between
			// the desktop showed (real Mac, 2026-12-16). Once the display sleeps, letting go shows nothing.
			hold := d.EndBlackoutHold
			defer func() { go func() { time.Sleep(hold); release() }() }()
		}
	}
	// Give the real screens back their sizes while the display is still held awake: once it is
	// locked the display sleeps and a mode can no longer be set. Wait specifically for the
	// capture process's restore confirmation rather than any stale queued display list.
	if (r.virtual != nil || r.displayModeChanged) && r.link != nil {
		r.virtual = nil
		r.displayModeChanged = false
		if err := r.link.Send(JSONFrame(TypeVirtualDisplay, map[string]bool{"off": true, "ending": true})); err == nil {
			deadline := time.After(6 * time.Second)
		wait:
			for {
				select {
				case f, ok := <-r.link.Frames():
					if !ok || (f.Type == TypeDisplays && isDisplayRestoreAck(f.Payload)) {
						break wait
					}
				case <-deadline:
					log.Warn("mac remote control: the capture process did not confirm the real screens were restored")
					break wait
				}
			}
		}
	}
	// Let go of the display hold now: locking puts it to sleep, and the hold must not outlive us.
	if r.controllerLost && d.Display != nil {
		if err := d.Display.HoldForReconnect(); err != nil {
			log.Warn("mac remote control: could not defer idle sleep for reconnect", "err", err)
		}
	}
	if r.releaseDisplay != nil {
		r.releaseDisplay()
		r.releaseDisplay = nil
	}
	locked := true
	if r.guardUp && !r.guardLost {
		locked = false
		for i := 0; i < 3 && !locked; i++ {
			if err := d.Locker.LockNow(); err != nil {
				log.Warn("mac remote control: locking the screen failed", "err", err, "attempt", i+1)
				time.Sleep(200 * time.Millisecond)
				continue
			}
			locked = true
		}
		if locked {
			// Locking only starts here: the lock screen comes a moment later. Stopping the guard
			// and capture process before the display finishes sleeping removes the black overlay
			// and triggers macOS's per-process gamma restore while the panel is still lit, flashing
			// the desktop (real Mac, 2026-12-17). Wait for the lock screen report, then keep the
			// pure-black overlay up for PostLockHold so the display goes dark before tearing down.
			r.waitForLockScreen()
			if d.PostLockHold > 0 {
				time.Sleep(d.PostLockHold)
			}
			if err := r.guard.Stop(); err != nil {
				log.Warn("mac remote control: stopping the guard", "err", err)
			}
		} else {
			// Never uncover an unlocked screen: it stays covered until the exit gesture.
			log.Error("mac remote control: could not lock the screen, keeping it covered; the person at the Mac can use the exit gesture")
			r.m.mu.Lock()
			r.m.problem = "the screen could not be locked and stays covered; use the exit gesture"
			r.m.mu.Unlock()
		}
	}
	if r.link != nil {
		r.link.Close()
		r.link = nil
	}
	if r.out != nil {
		r.out.close()
		time.Sleep(50 * time.Millisecond) // let the end frame out
	}
	r.conn.Close()
	return reason
}

// Wrong passwords: this many within the window and the Mac stops answering until it is over.
const (
	maxBadPasswords = 5
	badPasswordSpan = 5 * time.Minute
)

// badPasswordWait slows a guessing controller down; tests shorten it.
var badPasswordWait = time.Second

// tooManyBadPasswords records a wrong password and says whether the limit is reached.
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
	m.badTries = keep
	if add {
		m.badTries = append(m.badTries, now)
	}
	return len(m.badTries) >= maxBadPasswords
}

// verifyPassword reads the controller's account and password and checks them. It returns a reason
// to end the session, or "" when the pair is right.
func (r *run) verifyPassword(ctx context.Context) string {
	d := r.m.d
	_ = r.conn.SetReadDeadline(time.Now().Add(d.HandshakeTimeout))
	f, err := ReadFrame(r.conn, func(t byte) int {
		if t == TypeVerify {
			return controllerLimit(t)
		}
		return -1
	})
	_ = r.conn.SetReadDeadline(time.Time{})
	if err != nil {
		r.conn.Close()
		return "no account and password from the controller"
	}
	var cred struct {
		Account  string `json:"account"`
		Password string `json:"password"`
	}
	err = json.Unmarshal(f.Payload, &cred)
	for i := range f.Payload {
		f.Payload[i] = 0
	}
	defer func() { cred.Password = "" }()
	if err != nil || cred.Account == "" || cred.Password == "" {
		return r.rejectWith("an account and password are needed", "login_failed", nil)
	}
	if d.Verify == nil {
		return r.rejectWith("this Mac cannot check passwords", "verify_unavailable", nil)
	}
	if r.m.tooManyBadPasswords(false) {
		return r.rejectWith("too many wrong passwords: try again in a few minutes", "too_many_attempts", nil)
	}
	vctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ok, err := d.Verify(vctx, cred.Account, cred.Password)
	if err != nil {
		d.Logger.Warn("mac remote control: could not check the password", "err", err)
		return r.rejectWith("could not check the password", "verify_unavailable", nil)
	}
	if !ok {
		r.m.tooManyBadPasswords(true)
		time.Sleep(badPasswordWait)
		return r.rejectWith("wrong account or password", "login_failed", nil)
	}
	return ""
}

// waitForLockScreen waits for the guard to black out the displays, which it does once the system
// calls the session locked (or the screen saver runs), or gives up after Deps.LockScreenWait: the
// guard and the blackout then let go anyway, as before.
func (r *run) waitForLockScreen() {
	start := time.Now()
	deadline := time.NewTimer(r.m.d.LockScreenWait)
	defer deadline.Stop()
	for {
		select {
		case ev := <-r.guard.Events():
			if ev.Kind == "blackout" && ev.Detail == "on" {
				r.m.d.Logger.Info("mac remote control: the lock screen is up", "ms", time.Since(start).Milliseconds())
				return
			}
			if ev.Kind == "closed" || ev.Kind == "fail" {
				return
			}
		case <-deadline.C:
			r.m.d.Logger.Warn("mac remote control: the lock screen did not show in time; ending anyway")
			return
		}
	}
}
