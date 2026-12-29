package session

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/calabinet/calabi/apps/client/internal/remote/video"
)

const (
	defaultAdaptiveBitrate   = 6_000_000
	minAdaptiveBitrate       = 800_000
	congestionWriteThreshold = 250 * time.Millisecond
	congestionCooldown       = 2 * time.Second
	bitrateRecoverWait       = 8 * time.Second
	bitrateRecoverEvery      = 4 * time.Second
)

type run struct {
	m    *Manager
	conn net.Conn
	addr netip.Addr
	name string

	// guarded by Manager.mu
	active bool
	since  int64

	cancelMu      sync.Mutex
	cancel        context.CancelFunc
	stopCh        chan string
	stopping      chan struct{}
	localRecovery bool
	done          chan struct{}
	stopOnce      sync.Once

	// session goroutine only
	privacyLocker     Locker
	covers            map[uint32]SessionCover
	coverLock         bool
	link              AgentLink
	userLink          AgentLink
	userReady         bool
	userReadyDeadline time.Time
	desktopReported   bool
	userDesktop       string
	// lockScreen: the lock screen's first page, which is still on the Default desktop.
	lockScreen bool
	// Ctrl+Alt+Del for an automatic unlock is sometimes ignored right after connecting,
	// while Windows is still rearranging the displays: it is sent again.
	sasAgain           <-chan time.Time
	sasLeft            int
	userHelperStarting bool
	userHelperRetryAt  time.Time
	userHelperReady    chan userHelperResult
	wantFocus          bool
	focus              *focusWatch
	userHelperCancel   context.CancelFunc
	privacy            bool // requested privacy black screen + physical input block
	audio              bool
	files              bool
	localExit          bool

	displaysRaw json.RawMessage
	displaysArr json.RawMessage
	virtualOK   bool
	displayIDs  map[uint32]bool
	displayW    int
	displayH    int
	config      []byte
	display     []byte
	virtual     []byte
	mode        []byte // the physical screen as last asked for, without a virtual one

	out        *outQueue
	writerDone chan struct{}
	// beforeAgentClose reports the outcome of ending the session while the agent is still open.
	beforeAgentClose func(lockOutcome)
	evictedVideo     atomic.Bool
	needKey          bool
	lastKeyReq       time.Time
	lastCtl          time.Time
	lastAgent        time.Time
	wantBitrate      int
	curBitrate       int
	lastCongestion   time.Time
	lastBitrateStep  time.Time
	writeSlow        atomic.Bool
	restarted        bool
	handoffs         int

	askedHz, askedScale int
	askedW, askedH      int // the display size the controller said it will ask for

	// Unified V2 video negotiation state.
	ctlVideoProtos         []int
	agentVideoProtos       []int
	agentEncoders          []video.CodecCapability
	agentPrivacyState      string
	agentCapClipboard      bool
	agentCapClipboardImage bool
	agentCapAudio          bool
	agentCapFiles          bool
	videoProto             int
	videoSelector          *video.Selector
	videoSelect            *video.Select
	failedCodecs           map[string]bool
	negotiatedChoiceW      int
	negotiatedChoiceH      int
	negotiatedMaxEdge      int
	negotiatedCapFPS       int
	negotiatedCapMaxEdge   int
	lastVideoCaps          []byte
	selectionID            uint64 // daemon-agent only; identifies superseded selections even across A -> B -> A
	lastObservedGen        uint32
	lastForwardedGen       uint32
	activeCodecID          uint8
	activeCodec            string
}

func (r *run) stop(reason string) {
	r.stopOnce.Do(func() {
		if r.stopping != nil {
			close(r.stopping)
		}
		r.stopCh <- reason
	})
	r.cancelMu.Lock()
	if r.cancel != nil {
		r.cancel()
	}
	r.cancelMu.Unlock()
}

func (r *run) wait(d time.Duration) {
	select {
	case <-r.done:
	case <-time.After(d):
	}
}

func (m *Manager) admit(conn net.Conn) {
	log := m.d.Logger
	ta, ok := conn.RemoteAddr().(*net.TCPAddr)
	var src netip.Addr
	if ok {
		src, _ = netip.AddrFromSlice(ta.IP)
		src = src.Unmap()
	}
	if !ok || !src.IsValid() || m.d.IsOwnDevice == nil || !m.d.IsOwnDevice(src) {
		log.Warn("winremote: refused connection from non-owner device", "from", conn.RemoteAddr().String())
		_ = conn.Close()
		return
	}
	r := &run{
		m:        m,
		conn:     conn,
		addr:     src,
		stopCh:   make(chan string, 1),
		stopping: make(chan struct{}),
		done:     make(chan struct{}),
	}
	m.mu.Lock()
	if !m.enabled || m.cur != nil || m.guarding {
		busy := m.cur != nil || m.guarding
		m.mu.Unlock()
		if busy {
			_, _ = conn.Write(Frame{Type: TypeBusy}.Encode())
		}
		_ = conn.Close()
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
	log.Info("winremote: session ended", "controller", r.name, "from", src.String(), "reason", reason)
}

func (r *run) reject(reason, code string) string {
	// Ensure any already-started host agent is cleanly torn down (with privacy lock discipline)
	// before closing the controller connection so rejected sessions never leak orphan agents.
	v := map[string]any{"reason": reason}
	if r.link != nil && r.teardownAgent() == lockFailed {
		v["lock_confirmed"] = false
		reason += " (privacy lock UNCONFIRMED)"
		v["reason"] = reason
	}
	if code != "" {
		v["code"] = code
	}
	_, _ = r.conn.Write(JSONFrame(TypeReject, v).Encode())
	_ = r.conn.Close()
	return "rejected: " + reason
}

func (r *run) verifyPassword(ctx context.Context) string {
	d := r.m.d
	if d.Verify == nil {
		return r.reject("credential verification is not configured on this host", "verify_unavailable")
	}
	if r.m.tooManyBadPasswords(false) {
		return r.reject("too many failed login attempts; try again later", "rate_limited")
	}
	_ = r.conn.SetReadDeadline(time.Now().Add(d.HandshakeTimeout))
	f, err := ReadFrame(r.conn, func(t byte) int {
		if t == TypeVerify {
			return ControllerLimit(t)
		}
		return -1
	})
	_ = r.conn.SetReadDeadline(time.Time{})
	if err != nil {
		_ = r.conn.Close()
		return "no verify credentials from controller"
	}
	var cred struct {
		Account  string `json:"account"`
		Password string `json:"password"`
	}
	err = json.Unmarshal(f.Payload, &cred)
	for i := range f.Payload {
		f.Payload[i] = 0
	}
	if err != nil || cred.Account == "" {
		return r.reject("malformed verify credentials", "login_failed")
	}
	ok, verr := d.Verify(ctx, cred.Account, cred.Password)
	cred.Password = ""
	if verr != nil {
		return r.reject("credential check error: "+verr.Error(), "login_failed")
	}
	if !ok {
		r.m.tooManyBadPasswords(true)
		select {
		case <-time.After(badPasswordWait):
		case <-ctx.Done():
		}
		return r.reject("invalid account or password", "login_failed")
	}
	return ""
}

func (r *run) serve() string {
	m, d := r.m, r.m.d
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.cancelMu.Lock()
	r.cancel = cancel
	r.cancelMu.Unlock()

	// 1. Read controller Hello (201).
	_ = r.conn.SetReadDeadline(time.Now().Add(d.HandshakeTimeout))
	f, err := ReadFrame(r.conn, func(t byte) int {
		if t == TypeHello {
			return ControllerLimit(t)
		}
		return -1
	})
	_ = r.conn.SetReadDeadline(time.Time{})
	if err != nil {
		_ = r.conn.Close()
		return "no hello from controller"
	}
	var hello struct {
		Version       int    `json:"version"`
		Name          string `json:"name"`
		Verify        bool   `json:"verify"`
		Privacy       *bool  `json:"privacy"`
		Audio         bool   `json:"audio"`
		Files         bool   `json:"files"`
		Focus         bool   `json:"focus"`
		VideoProtocol []int  `json:"video_protocol"`
		Display       struct {
			W     int `json:"w"`
			H     int `json:"h"`
			Hz    int `json:"hz"`
			Scale int `json:"scale"`
		} `json:"display"`
	}
	if json.Unmarshal(f.Payload, &hello) != nil || (hello.Version != ProtocolVersion && hello.Version != 1) {
		return r.reject("unsupported protocol version", "unsupported_version")
	}
	r.name = hello.Name
	if len(r.name) > 64 {
		r.name = r.name[:64]
	}
	if hello.Privacy != nil {
		r.privacy = *hello.Privacy
	} else {
		r.privacy = true // unattended default: privacy on
	}
	r.audio = hello.Audio
	r.files = hello.Files
	r.wantFocus = hello.Focus
	r.ctlVideoProtos = hello.VideoProtocol
	if w, h := hello.Display.W, hello.Display.H; w >= 320 && w <= 4096 && h >= 320 && h <= 4096 {
		r.askedW, r.askedH = w, h
		switch hello.Display.Hz {
		case 30, 60, 120:
			r.askedHz = hello.Display.Hz
		}
		switch hello.Display.Scale {
		case 100, 125, 150, 175, 200, 225, 250, 300, 350, 400, 450, 500:
			r.askedScale = hello.Display.Scale
		}
	}

	// 2. Optional pre-capture password verification (skipped for Windows Hello PIN / direct Winlogon).
	if hello.Verify {
		if why := r.verifyPassword(ctx); why != "" {
			return why
		}
	}

	if d.Agent == nil {
		return r.reject("windows host agent starter is not configured", "agent_unavailable")
	}

	if r.privacy {
		r.privacyLocker = d.Locker
		if binder, ok := d.Locker.(interface{ bindConsole() (Locker, error) }); ok {
			locker, err := binder.bindConsole()
			if err != nil {
				return r.reject("cannot identify privacy console", "privacy_unavailable")
			}
			r.privacyLocker = locker
		}
		if r.privacyLocker == nil {
			return r.reject("privacy lock unavailable", "privacy_unavailable")
		}
	}

	// Before anything can sign in: the desktop a sign-in switches to is covered first.
	defer r.closeCovers()
	r.coverSessions(ctx)

	// 3. Start host agent in active Console Session.
	startCtx, startCancel := context.WithTimeout(ctx, d.StartTimeout)
	link, err := d.Agent.Start(startCtx, AgentStartOptions{
		Privacy:             r.privacy,
		GammaRestartPending: r.m.gammaRestartPending(),
		Audio:               r.audio,
		Files:               r.files,
		DisplayWidth:        r.askedW,
		DisplayHeight:       r.askedH,
		DisplayHz:           r.askedHz,
		DisplayScale:        r.askedScale,
	})
	startCancel()
	if err != nil {
		return r.finish("host agent did not start: " + err.Error())
	}
	r.link = link
	defer r.recoverPrivacy()

	// 4. Wait for CaptureHello (101) + Displays (102) and negotiate video protocol V2.
	if reason := r.prepareAgent(ctx); reason != "" {
		if reason == "privacy_unavailable" {
			return r.reject("requested privacy protection unavailable", reason)
		}
		if reason == video.CodeCodecPolicy {
			return r.reject("video codec disallowed by policy", video.CodeCodecPolicy)
		}
		return r.finish(reason)
	}

	// 5. Send Ready (202) with Windows v2 metadata & negotiated video_protocol.
	r.out = newOutQueue(64)
	writeFail := make(chan error, 1)
	r.writerDone = make(chan struct{})
	go func() {
		defer close(r.writerDone)
		r.writer(writeFail)
	}()

	privacyMode := "none"
	if r.agentPrivacyState != "" {
		privacyMode = r.agentPrivacyState
	} else if r.privacy {
		privacyMode = "unknown"
	}

	readyPayload := map[string]any{
		"version":          ProtocolVersion,
		"protocol_version": ProtocolVersion,
		"os":               "windows",
		"session_mode":     "unattended",
		"user_ready":       r.m.d.UserHelper == nil,
		"displays":         r.displaysArr,
		"virtual":          r.virtualOK,
		"privacy":          privacyMode,
		"clipboard":        r.agentCapClipboard || r.m.d.UserHelper != nil,
		"clipboard_image":  r.agentCapClipboardImage || r.m.d.UserHelper != nil,
		"audio":            r.agentCapAudio,
		"files":            r.agentCapFiles || (r.files && r.m.d.UserHelper != nil),
	}
	if r.videoProto == video.ProtocolV2 {
		readyPayload["video_protocol"] = video.ProtocolV2
		if codecs := r.allowedHostCodecs(); len(codecs) > 0 {
			readyPayload["video_codecs"] = codecs
		}
	}
	r.sendCtl(JSONFrame(TypeReady, readyPayload), false)
	r.userHelperReady = make(chan userHelperResult)
	// The capture handshake took the first report without passing it on.
	if r.desktopReported {
		r.publishUserState()
	}
	r.syncUserHelper(ctx)
	if r.wantFocus && d.FocusHelper != nil {
		r.focus = startFocusWatch(ctx, d.FocusHelper, d.Logger)
	}

	m.mu.Lock()
	r.active = true
	r.since = time.Now().Unix()
	m.mu.Unlock()
	d.Logger.Info("winremote: session started",
		"controller", r.name, "from", r.addr.String(),
		"video_proto", r.videoProto, "privacy", r.privacy)

	r.lastCtl, r.lastAgent = time.Now(), time.Now()

	ctl := make(chan Frame)
	ctlErr := make(chan error, 1)
	quit := make(chan struct{})
	defer close(quit)
	go func() {
		for {
			f, err := ReadFrame(r.conn, ControllerLimit)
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

	for {
		var agentFrames <-chan Frame
		if r.link != nil {
			agentFrames = r.link.Frames()
		}
		var userFrames <-chan Frame
		if r.userLink != nil {
			userFrames = r.userLink.Frames()
		}
		var focusAnswers <-chan Frame
		if r.focus != nil {
			focusAnswers = r.focus.answers
		}
		select {
		case f := <-focusAnswers:
			if r.desktopAllowsUserHelper() {
				r.sendCtl(f, false)
			}
		case reason := <-r.stopCh:
			return r.finish(reason)
		case err := <-ctlErr:
			if errors.Is(err, errFrameTooLarge) {
				return r.finish("controller sent a disallowed or oversized frame")
			}
			return r.finish("controller disconnected")
		case err := <-writeFail:
			return r.finish("controller write failed: " + err.Error())
		case f := <-ctl:
			r.lastCtl = time.Now()
			if reason := r.fromController(f); reason != "" {
				return r.finish(reason)
			}
		case <-r.sasAgain:
			r.repeatSAS()
		case res := <-r.userHelperReady:
			r.onUserHelperReady(res)
		case f, ok := <-userFrames:
			if !ok {
				r.closeUserHelper()
				r.userHelperRetryAt = time.Now().Add(2 * time.Second)
				continue
			}
			r.fromUserHelper(f)
		case f, ok := <-agentFrames:
			if !ok {
				if reason := r.agentLost(ctx); reason != "" {
					return r.finish(reason)
				}
				continue
			}
			r.lastAgent = time.Now()
			if reason := r.fromAgent(f); reason != "" {
				return r.finish(reason)
			}
			r.syncUserHelper(ctx)
		case <-tick.C:
			now := time.Now()
			if now.Sub(r.lastCtl) > d.SilenceTimeout {
				return r.finish("controller silent for too long")
			}
			r.sendCtl(Frame{Type: TypePing}, false)
			r.maybeAdaptBitrate(now)
			r.syncUserHelper(ctx)
			if r.checkUserLink() {
				_ = r.userLink.Send(Frame{Type: TypePing})
			}
			if r.link != nil {
				if r.needKey && time.Since(r.lastKeyReq) > time.Second {
					r.lastKeyReq = now
					_ = r.link.Send(Frame{Type: TypeKeyframe})
				}
				if now.Sub(r.lastAgent) > d.SilenceTimeout {
					if reason := r.agentLost(ctx); reason != "" {
						return r.finish(reason)
					}
					continue
				}
				_ = r.link.Send(Frame{Type: TypePing})
			}
		}
	}
}

func (r *run) prepareAgent(ctx context.Context) string {
	r.lastObservedGen = r.lastForwardedGen
	d := r.m.d
	_ = r.link.Send(JSONFrame(TypePrivacyControl, map[string]any{"on": r.privacy}))
	if r.display != nil {
		_ = r.link.Send(Frame{Type: TypeSelectDisplay, Payload: r.display})
	}
	if r.virtual != nil {
		_ = r.link.Send(Frame{Type: TypeVirtualDisplay, Payload: r.virtual})
	}
	if r.mode != nil {
		// The agent before this one put the screen back as it went away.
		_ = r.link.Send(Frame{Type: TypeDisplayMode, Payload: r.mode})
	}
	if r.files {
		_ = r.link.Send(JSONFrame(TypeFilesOn, map[string]bool{"on": true}))
	}

	r.agentVideoProtos = nil
	r.agentEncoders = nil
	r.agentPrivacyState = ""
	r.localRecovery = false
	r.agentCapClipboard = false
	r.agentCapClipboardImage = false
	r.agentCapAudio = false
	r.agentCapFiles = false

	haveDisplays := false
	wait := time.NewTimer(d.StartTimeout)
	defer wait.Stop()
	for {
		select {
		case f, ok := <-r.link.Frames():
			if !ok {
				return "host agent exited while starting"
			}
			switch f.Type {
			case TypeCaptureHello:
				r.takeCaptureHello(f.Payload)
			case TypeDisplays:
				r.takeDisplays(f.Payload)
				haveDisplays = true
			case TypeUserState:
				r.takeDesktop(f)
			case TypeStats:
				var st struct{ Privacy string }
				if json.Unmarshal(f.Payload, &st) == nil {
					r.agentPrivacyState = st.Privacy
				}
			}
			if haveDisplays {
				if r.privacy {
					switch r.agentPrivacyState {
					case "initializing":
						continue
					case "overlay", "idd_off":
					default:
						return "privacy_unavailable"
					}
				}
				return r.finalizeAgentStart()
			}
		case reason := <-r.stopCh:
			return reason
		case <-wait.C:
			if haveDisplays && r.privacy {
				return "privacy_unavailable"
			}
			return "host agent sent no display list"
		case <-ctx.Done():
			return "starting was cancelled"
		}
	}
}

func (r *run) takeCaptureHello(payload []byte) {
	var h struct {
		LocalRecovery  bool                    `json:"local_privacy_recovery"`
		VideoProtocol  []int                   `json:"video_protocol"`
		VideoEncoders  []video.CodecCapability `json:"video_encoders"`
		Privacy        string                  `json:"privacy"`
		PrivacyExposed string                  `json:"privacy_exposed"`
		Clipboard      bool                    `json:"clipboard"`
		ClipboardImage bool                    `json:"clipboard_image"`
		Audio          bool                    `json:"audio"`
		Files          bool                    `json:"files"`
	}
	if json.Unmarshal(payload, &h) != nil {
		return
	}
	r.localRecovery = h.LocalRecovery
	r.agentVideoProtos = h.VideoProtocol
	switch h.Privacy {
	case "none", "overlay", "idd_off", "failed", "initializing":
		r.agentPrivacyState = h.Privacy
	}
	if r.privacy && r.m != nil {
		switch h.PrivacyExposed {
		case "", "hdr", "restart", "unsupported":
			r.m.mu.Lock()
			r.m.privacyLimit = h.PrivacyExposed
			r.m.mu.Unlock()
		}
		if h.PrivacyExposed != "" {
			r.m.d.Logger.Warn("winremote: privacy cannot hide everything on the physical screens", "reason", h.PrivacyExposed)
		}
	}
	r.agentCapClipboard = h.Clipboard
	r.agentCapClipboardImage = h.ClipboardImage
	r.agentCapAudio = h.Audio
	r.agentCapFiles = h.Files
	var valid []video.CodecCapability
	for _, enc := range h.VideoEncoders {
		if enc.Validate() == nil {
			valid = append(valid, enc)
		}
	}
	r.agentEncoders = valid
}

func (r *run) finalizeAgentStart() string {
	policy := r.m.videoPolicy()
	agentSupportsV2 := false
	for _, v := range r.agentVideoProtos {
		if v == video.ProtocolV2 {
			agentSupportsV2 = true
			break
		}
	}
	hostProtos := policy.ProtocolVersions(agentSupportsV2)
	proto := video.NegotiateProtocol(r.ctlVideoProtos, hostProtos)
	if proto == 0 {
		return video.CodeCodecPolicy
	}
	if r.videoProto == 0 {
		r.videoProto = proto
	} else if r.videoProto == video.ProtocolV2 && proto != video.ProtocolV2 {
		return "restarted host agent does not support video protocol v2"
	}

	if r.videoProto == video.ProtocolV2 {
		if r.audio && r.agentCapAudio {
			_ = r.link.Send(JSONFrame(TypeAudioOn, map[string]bool{"on": true}))
		}
		// On restart after agentLost, resume with min_generation = lastForwardedGen + 1.
		// On initial handshake, wait for controller TypeVideoCapabilities before sending TypeVideoSelect.
		if r.videoSelect != nil {
			sel := *r.videoSelect
			sel.MinGeneration = max(sel.MinGeneration, r.lastForwardedGen+1)
			r.applyCurrentPreferences(&sel)
			r.videoSelect = &sel
			_ = r.link.Send(r.selectionFrame(sel))
		}
		return ""
	}

	// Legacy V1 startup (only when policy allows H.264 and controller did not negotiate V2).
	if r.audio && r.agentCapAudio {
		_ = r.link.Send(JSONFrame(TypeAudioOn, map[string]bool{"on": true}))
	}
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
		Active   uint32          `json:"active_display_id"`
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
	sizes := map[uint32][2]int{}
	r.displayW = 0
	r.displayH = 0
	for _, x := range list {
		r.displayIDs[x.ID] = true
		if x.W > 0 && x.H > 0 {
			// Windows DxgiCapturer runs PER_MONITOR_AWARE_V2 and reports physical pixel dimensions
			// in DesktopCoordinates; never multiply by DPI scale again.
			sizes[x.ID] = [2]int{x.W, x.H}
			if x.Main || r.displayW == 0 {
				r.displayW = x.W
				r.displayH = x.H
			}
		}
	}
	// Only commit the dimensions of a display the agent actually acquired.
	// A rejected switch must not constrain the restored encoder to the failed
	// target's aspect ratio.
	if sz, ok := sizes[v.Active]; ok {
		r.displayW, r.displayH = sz[0], sz[1]
		r.display, _ = json.Marshal(map[string]uint32{"id": v.Active})
	} else if len(list) == 0 {
		r.display = nil
	}
	r.displaysRaw = append(json.RawMessage(nil), payload...)
	r.displaysArr = append(json.RawMessage(nil), v.Displays...)
	r.virtualOK = v.Virtual
}

// agentLost handles host agent termination:
//   - If Windows performed a console session handoff (e.g. Winlogon temporary session destroyed
//     when signing into an existing user session / Fast User Switching / prior RDP session),
//     re-bind the privacy locker to the new active console session and seamlessly restart the agent.
//   - Otherwise in privacy mode, lock immediately (watchdog).
//   - In non-privacy mode, allow at most one restart preserving generation monotonicity.
func (r *run) agentLost(ctx context.Context) string {
	r.userDesktop = ""
	r.lockScreen = false
	r.desktopReported = false
	r.closeUserHelper()
	r.publishUserState()

	handoff := false
	if watcher, ok := r.privacyLocker.(interface{ consoleSessionChanged() bool }); ok && watcher.consoleSessionChanged() {
		handoff = true
	}

	// A silent agent may still own a live shield. Let finish lock before closing it,
	// unless Windows just handed the console to a new session during user sign-in.
	if r.privacy && !handoff {
		return "host agent crashed during privacy session"
	}
	r.closeAgent()
	signedIn := false
	if handoff {
		if r.handoffs >= 2 {
			return "host agent failed during console session handoff"
		}
		r.handoffs++
		if r.privacy {
			if binder, ok := r.m.d.Locker.(interface{ bindConsole() (Locker, error) }); ok {
				locker, err := binder.bindConsole()
				if err != nil {
					return "cannot rebind privacy console after session handoff: " + err.Error()
				}
				r.privacyLocker = locker
			}
			// Only a covered session may skip the lock: it was disconnected, so it took a
			// password to reach, and its desktop has stayed hidden.
			if at, ok := r.privacyLocker.(interface{ consoleSession() uint32 }); ok {
				signedIn = r.covers[at.consoleSession()] != nil
			}
		}
		r.m.d.Logger.Info("winremote: console session changed during sign-in, restarting host agent in active console")
	} else {
		if r.restarted {
			return "host agent failed twice"
		}
		r.restarted = true
		r.m.d.Logger.Warn("winremote: host agent lost, attempting restart")
	}
	startCtx, cancel := context.WithTimeout(ctx, r.m.d.StartTimeout)
	link, err := r.m.d.Agent.Start(startCtx, AgentStartOptions{
		Privacy:             r.privacy,
		GammaRestartPending: r.m.gammaRestartPending(),
		Audio:               r.audio,
		Files:               r.files,
		SignedIn:            signedIn,
		DisplayWidth:        r.askedW,
		DisplayHeight:       r.askedH,
		DisplayHz:           r.askedHz,
		DisplayScale:        r.askedScale,
	})
	cancel()
	if err != nil {
		return "host agent did not restart: " + err.Error()
	}
	r.link = link
	if reason := r.prepareAgent(ctx); reason != "" {
		return reason
	}
	if signedIn {
		// Privacy is engaged in this session now; the one just left may need a cover.
		if at, ok := r.privacyLocker.(interface{ consoleSession() uint32 }); ok {
			id := at.consoleSession()
			r.covers[id].Close(false)
			delete(r.covers, id)
		}
	}
	if handoff {
		r.coverSessions(ctx)
	}
	r.sendCtl(Frame{Type: TypeDisplays, Payload: r.displaysRaw}, false)
	now := time.Now()
	r.lastAgent = now
	r.lastCtl = now
	return ""
}

func (r *run) fromController(f Frame) string {
	switch f.Type {
	case TypePing:
		r.sendCtl(Frame{Type: TypePong}, false)
	case TypePong:
	case TypeBye:
		return "controller closed session"
	case TypeKeyframe:
		if time.Since(r.lastKeyReq) < 100*time.Millisecond {
			return ""
		}
		r.lastKeyReq = time.Now()
		if r.link != nil && (r.videoProto != video.ProtocolV2 || r.videoSelect != nil) {
			_ = r.link.Send(f)
		}
	case TypeInput:
		if r.link != nil && ValidateInputPayload(f.Payload) {
			_ = r.link.Send(f)
			if r.focus != nil && isTap(f.Payload) && r.desktopAllowsUserHelper() {
				r.focus.tap()
			}
		}
	case TypeSystemAction:
		return r.handleSystemAction(f.Payload)
	case TypeUnlock:
		defer clear(f.Payload)
		if len(f.Payload) == 0 || len(f.Payload) > 256 || !utf8.Valid(f.Payload) {
			r.sendCtl(JSONFrame(TypeUnlockResult, map[string]any{"ok": false, "reason": "unsupported_characters"}), false)
			return ""
		}
		// Never forward unlock credentials onto an unlocked interactive desktop.
		if r.userDesktop != "winlogon" && !r.lockScreen {
			r.m.d.Logger.Info("winremote: auto-unlock not needed", "desktop", r.userDesktop)
			r.sendCtl(JSONFrame(TypeUnlockResult, map[string]any{"ok": false, "reason": "not-locked"}), false)
			return ""
		}
		if r.m.d.SendSAS != nil {
			if err := r.m.d.SendSAS(); err != nil {
				r.m.d.Logger.Warn("winremote: auto-unlock SendSAS failed", "err", err)
			}
		}
		r.m.d.Logger.Info("winremote: auto-unlock started", "lock_screen", r.lockScreen)
		if r.lockScreen && r.m.d.SendSAS != nil {
			r.sasLeft, r.sasAgain = sasRepeats, time.After(sasRepeatAfter)
		}
		if r.link != nil {
			_ = r.link.Send(Frame{Type: TypeUnlock, Payload: f.Payload})
		}
	case TypeConfig:
		clean, err := sanitizeConfig(f.Payload)
		if err != nil {
			return "controller sent malformed config"
		}
		// Controller updates are patches. Keep the user's other preferences for
		// subsequent selections without echoing them on adaptive bitrate changes.
		var desired captureConfig
		if len(r.config) != 0 {
			_ = json.Unmarshal(r.config, &desired)
		}
		tier := r.selectionTier()
		_ = json.Unmarshal(clean, &desired)
		r.config, _ = json.Marshal(desired)
		want := parseConfigBitrate(r.config)
		r.setWantedBitrate(want, time.Now())
		// A new selection carries the whole configuration to the agent.
		if r.videoSelect != nil && len(r.lastVideoCaps) > 0 && tier != r.selectionTier() {
			previous := r.videoSelect
			if why := r.handleVideoCapabilities(r.lastVideoCaps); why != "" {
				return why
			}
			if r.videoSelect != previous {
				return ""
			}
		}
		if r.link != nil && (r.videoProto != video.ProtocolV2 || r.videoSelect != nil) {
			payload := clean
			if r.curBitrate > 0 && r.curBitrate < want {
				payload = withBitrate(clean, r.curBitrate)
			}
			if r.videoProto == video.ProtocolV2 && r.maxAllowedEdge() > 0 {
				payload = clampConfigMaxEdge(payload, r.maxAllowedEdge())
				var cfg captureConfig
				if json.Unmarshal(payload, &cfg) == nil && cfg.FPS != nil && *cfg.FPS > r.maxAllowedFPS() {
					*cfg.FPS = r.maxAllowedFPS()
					payload, _ = json.Marshal(cfg)
				}
			}
			_ = r.link.Send(Frame{Type: TypeConfig, Payload: payload})
		}
	case TypeSelectDisplay:
		var v struct {
			ID        uint32 `json:"id"`
			RequestID uint64 `json:"request_id"`
		}
		if json.Unmarshal(f.Payload, &v) != nil || v.ID == 0 || !r.displayIDs[v.ID] {
			r.sendCtl(JSONFrame(TypeError, map[string]any{
				"code": "display_switch_failed", "display_id": v.ID, "request_id": v.RequestID,
			}), false)
			return ""
		}
		if r.link != nil {
			_ = r.link.Send(f)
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
		if r.link != nil {
			_ = r.link.Send(f)
		}
	case TypeDisplayMode:
		var v struct {
			ID    uint32 `json:"id"`
			W     int    `json:"w"`
			H     int    `json:"h"`
			Scale int    `json:"scale"`
		}
		if json.Unmarshal(f.Payload, &v) != nil || !r.displayIDs[v.ID] {
			return ""
		}
		// 0 puts back what the screen had before the session.
		keepSize, keepScale := v.W == 0 && v.H == 0, v.Scale == 0
		if !keepSize && (v.W < 320 || v.W > 16384 || v.H < 200 || v.H > 16384) || !keepScale && (v.Scale < 100 || v.Scale > 500) {
			return ""
		}
		if keepSize && keepScale {
			r.mode = nil
		} else {
			r.mode = append([]byte(nil), f.Payload...)
		}
		if r.link != nil {
			_ = r.link.Send(f)
		}
	case TypeClipboard:
		if utf8.Valid(f.Payload) {
			if r.m.d.UserHelper != nil {
				if r.userReady && r.checkUserLink() {
					_ = r.userLink.Send(f)
				}
			} else if r.link != nil {
				_ = r.link.Send(f)
			}
		}
	case TypeClipboardImage:
		if isValidPNG(f.Payload) {
			if r.m.d.UserHelper != nil {
				if r.userReady && r.checkUserLink() {
					_ = r.userLink.Send(f)
				}
			} else if r.link != nil {
				_ = r.link.Send(f)
			}
		}
	case TypeFileOffer, TypeFileData, TypeFileCancel, TypeHostFileRead:
		if r.files {
			if r.m.d.UserHelper != nil {
				if r.userReady && r.checkUserLink() {
					_ = r.userLink.Send(f)
				}
			} else if r.link != nil {
				_ = r.link.Send(f)
			}
		}
	case TypeVideoCapabilities:
		if r.videoProto != video.ProtocolV2 {
			return "controller sent video_capabilities on non-V2 session"
		}
		return r.handleVideoCapabilities(f.Payload)
	case TypeVideoReady:
		if r.videoProto != video.ProtocolV2 {
			return "controller sent video_ready on non-V2 session"
		}
		if ready, err := video.ParseReady(f.Payload); err != nil {
			r.m.d.Logger.Warn("winremote: malformed video_ready", "err", err)
		} else if r.lastForwardedGen > 0 && ready.Generation == r.lastForwardedGen && ready.Codec == r.activeCodec {
			r.m.d.Logger.Info("winremote: video ready",
				"generation", ready.Generation, "codec", ready.Codec,
				"acceleration", ready.Acceleration, "first_frame_ms", ready.FirstFrameMs)
		}
	case TypeVideoFallback:
		if r.videoProto != video.ProtocolV2 {
			return "controller sent video_fallback on non-V2 session"
		}
		return r.handleVideoFallback(f.Payload)
	case TypeVideoFeedback:
		if r.videoProto != video.ProtocolV2 {
			return "controller sent video_feedback on non-V2 session"
		}
		if fb, err := video.ParseFeedback(f.Payload); err == nil && r.lastForwardedGen > 0 && fb.Generation == r.lastForwardedGen {
			r.m.d.Logger.Debug("winremote: video feedback",
				"generation", fb.Generation, "interval_ms", fb.IntervalMs,
				"received", fb.ReceivedFrames, "decoded", fb.DecodedFrames,
				"rendered", fb.RenderedFrames, "decode_p95_us", fb.DecodeP95Us,
				"queue_depth", fb.QueueDepth, "dropped", fb.DroppedFrames)
		}
	default:
		return "controller sent disallowed frame type"
	}
	return ""
}

func (r *run) handleSystemAction(payload []byte) string {
	var act SystemActionPayload
	if json.Unmarshal(payload, &act) != nil || !ValidSystemAction(act.Action) {
		r.m.d.Logger.Warn("winremote: ignored invalid system action")
		return ""
	}
	switch act.Action {
	case "sas":
		r.m.d.Logger.Info("winremote: Ctrl+Alt+Del requested", "desktop", r.userDesktop)
		if r.m.d.SendSAS != nil {
			if err := r.m.d.SendSAS(); err != nil {
				r.m.d.Logger.Warn("winremote: SendSAS failed", "err", err)
				r.sendCtl(JSONFrame(TypeError, map[string]string{
					"code":   "sas_failed",
					"detail": err.Error(),
				}), false)
			}
		} else {
			r.sendCtl(JSONFrame(TypeError, map[string]string{
				"code":   "sas_unavailable",
				"detail": "SendSAS requires privileged service mode",
			}), false)
		}
	case "lock":
		if r.m.d.Locker != nil {
			lockCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err := r.m.d.Locker.LockNow(lockCtx)
			cancel()
			if err != nil && !errors.Is(err, errNoActiveUser) {
				r.m.d.Logger.Warn("winremote: system action lock failed", "err", err)
				r.sendCtl(JSONFrame(TypeError, map[string]string{
					"code":   "lock_failed",
					"detail": err.Error(),
				}), false)
			}
		} else if r.link != nil {
			_ = r.link.Send(Frame{Type: TypeSystemAction, Payload: payload})
		}
	case "win_key", "task_manager":
		if r.link != nil {
			_ = r.link.Send(Frame{Type: TypeSystemAction, Payload: payload})
		}
	}
	return ""
}

func (r *run) allowedHostCodecs() []string {
	policy := r.m.videoPolicy()
	seen := make(map[string]bool, len(r.agentEncoders))
	var out []string
	for _, enc := range r.agentEncoders {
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

func (r *run) capabilityVideoTarget() video.Target {
	w, h := r.displayW, r.displayH
	if w <= 0 || h <= 0 {
		w, h = 1920, 1080
	}
	// When virtual display resizing is available (or when connecting while a VM/console display
	// happens to be tiny, e.g. 638x370 on Winlogon), negotiate against at least 1080p / 4K ceiling
	// so the hardware codec choice never permanently caps later resize to 638x358@30.
	if r.virtualOK {
		if w < 3840 {
			w = 3840
		}
		if h < 2160 {
			h = 2160
		}
	} else {
		if w < 1920 {
			w = 1920
		}
		if h < 1080 {
			h = 1080
		}
	}
	return video.Target{Width: w, Height: h, FPS: 60}
}

// defaultStreamEdge is the longest edge streamed unless the controller asks for more.
const defaultStreamEdge = 2560

// maxStreamFPS is the highest frame rate a Windows session offers, at up to 4K.
// Whether a machine sustains it is for the controller to warn about.
const maxStreamFPS = 120

// defaultStreamFPS applies until the controller asks for a rate.
const defaultStreamFPS = 60

// requestedFPS is the frame rate the controller currently wants.
func (r *run) requestedFPS() int {
	var cfg captureConfig
	if len(r.config) > 0 && json.Unmarshal(r.config, &cfg) == nil && cfg.FPS != nil && *cfg.FPS > 0 {
		return min(*cfg.FPS, maxStreamFPS)
	}
	if r.askedHz > 0 {
		return r.askedHz
	}
	return defaultStreamFPS
}

// selectionTier names what a selection was made for; crossing either line means
// another mode may fit better.
func (r *run) selectionTier() [2]bool {
	return [2]bool{r.requestedEdge() > defaultStreamEdge, r.requestedFPS() > defaultStreamFPS}
}

// requestedEdge is the longest edge the controller currently wants streamed.
func (r *run) requestedEdge() int {
	var cfg captureConfig
	if len(r.config) > 0 && json.Unmarshal(r.config, &cfg) == nil && cfg.MaxEdge != nil && *cfg.MaxEdge > 0 {
		return *cfg.MaxEdge
	}
	return defaultStreamEdge
}

// selectVideo picks the codec and mode for these decoders. The target has a 4K
// ceiling so a later resize is not capped, but a pair that only shares a slow 4K
// mode and a faster 1440p one would then settle on the slow rate for a picture
// that is streamed at 2560 or less. In that case the faster mode wins until the
// controller asks for more.
func (r *run) selectVideo(caps video.Capabilities) (*video.Selector, video.Choice, error) {
	pick := func(target video.Target) (*video.Selector, video.Choice, error) {
		selector := video.NewSelector(r.m.videoPolicy(), r.agentEncoders, caps, target)
		for c := range r.failedCodecs {
			selector.Exclude(c)
		}
		ch, err := selector.Select()
		return selector, ch, err
	}
	target := r.capabilityVideoTarget()
	target.FPS = max(defaultStreamFPS, r.requestedFPS())
	selector, ch, err := pick(target)
	if err != nil || ch.FPS >= target.FPS || r.requestedEdge() > defaultStreamEdge {
		return selector, ch, err
	}
	target.Width = min(target.Width, defaultStreamEdge)
	target.Height = min(target.Height, 1440)
	if faster, fch, ferr := pick(target); ferr == nil && fch.FPS > ch.FPS {
		return faster, fch, nil
	}
	return selector, ch, err
}

func (r *run) maxAllowedFPS() int {
	if r.negotiatedCapFPS > 0 {
		return r.negotiatedCapFPS
	}
	if r.videoSelect != nil && r.videoSelect.FPS > 0 {
		return r.videoSelect.FPS
	}
	return 60
}

func (r *run) maxAllowedEdge() int {
	if r.negotiatedCapMaxEdge > 0 {
		return r.negotiatedCapMaxEdge
	}
	return r.negotiatedMaxEdge
}

// computeNegotiatedMaxEdge computes the maximum long edge that keeps the encoded frame
// within BOTH negotiated choiceW x choiceH (preserving source aspect ratio for landscape,
// portrait, and ultrawide displays) AND the user/default maxEdge limit.
func computeNegotiatedMaxEdge(dispW, dispH, userMaxEdge, choiceW, choiceH int) int {
	edge := userMaxEdge
	if edge <= 0 {
		edge = 2560
	}
	if choiceW > 0 && choiceH > 0 {
		choiceCap := max(choiceW, choiceH)
		if dispW > 0 && dispH > 0 && (dispW > choiceW || dispH > choiceH) {
			// Compute exact aspect-preserving scale so scaledW <= choiceW AND scaledH <= choiceH.
			scaleW := float64(choiceW) / float64(dispW)
			scaleH := float64(choiceH) / float64(dispH)
			s := scaleW
			if scaleH < s {
				s = scaleH
			}
			if s < 1.0 {
				tw := int(float64(dispW) * s)
				th := int(float64(dispH) * s)
				choiceCap = max(tw, th)
			}
		}
		if choiceCap < edge {
			edge = choiceCap
		}
	}
	if edge < video.MinMaxEdge {
		edge = video.MinMaxEdge
	}
	if edge > video.MaxMaxEdge {
		edge = video.MaxMaxEdge
	}
	return edge
}

func clampConfigMaxEdge(raw []byte, ceiling int) []byte {
	if ceiling <= 0 {
		return raw
	}
	m := map[string]any{}
	if len(raw) == 0 || json.Unmarshal(raw, &m) != nil {
		return raw
	}
	v, ok := m["max_edge"]
	if !ok {
		return raw
	}
	if f, ok := v.(float64); ok && int(f) > ceiling {
		m["max_edge"] = ceiling
		if b, err := json.Marshal(m); err == nil {
			return b
		}
	}
	return raw
}

// Include both decoder axes and mutual capability ceilings on the private daemon-agent link.
// An edge alone cannot constrain the height after the captured display rotates, and cap_fps /
// cap_max_edge separate hardware ceilings from initial user FPS/window preferences.
func (r *run) nextGeneration() uint32 {
	return max(r.lastObservedGen, r.lastForwardedGen) + 1
}

func (r *run) selectionFrame(sel video.Select) Frame {
	r.selectionID++
	return JSONFrame(TypeVideoSelect, struct {
		SelectionID uint64 `json:"selection_id"`
		video.Select
		CapFPS     int `json:"cap_fps"`
		CapMaxEdge int `json:"cap_max_edge"`
		MaxWidth   int `json:"max_width"`
		MaxHeight  int `json:"max_height"`
	}{r.selectionID, sel, r.maxAllowedFPS(), r.maxAllowedEdge(), r.negotiatedChoiceW, r.negotiatedChoiceH})
}

// applyCurrentPreferences brings a stored selection up to what the controller wants now.
// Later size, frame rate and bit rate changes reach the running agent as config patches,
// which a restarted agent has never seen: without this it goes back to the sizes of the
// first negotiation, which is made before the controller says how large its window is.
func (r *run) applyCurrentPreferences(sel *video.Select) {
	if r.curBitrate > 0 {
		sel.Bitrate = r.curBitrate
	}
	var cfg captureConfig
	if len(r.config) == 0 || json.Unmarshal(r.config, &cfg) != nil {
		return
	}
	if cfg.FPS != nil && *cfg.FPS > 0 {
		sel.FPS = min(*cfg.FPS, r.maxAllowedFPS())
	}
	if cfg.MaxEdge != nil && *cfg.MaxEdge > 0 {
		sel.MaxEdge = computeNegotiatedMaxEdge(r.displayW, r.displayH, *cfg.MaxEdge, r.negotiatedChoiceW, r.negotiatedChoiceH)
		r.negotiatedMaxEdge = sel.MaxEdge
	}
}

func (r *run) buildVideoSelect(ch video.Choice) video.Select {
	bitrate := r.curBitrate
	if bitrate <= 0 {
		bitrate = r.targetBitrate()
	}
	capFPS := min(ch.FPS, maxStreamFPS)
	if capFPS <= 0 {
		capFPS = 60
	}
	userFPS := capFPS
	if r.askedHz > 0 {
		userFPS = min(r.askedHz, capFPS)
	}
	userMaxEdge := defaultStreamEdge
	kf := 10.0
	var cfg captureConfig
	if len(r.config) > 0 && json.Unmarshal(r.config, &cfg) == nil {
		if cfg.FPS != nil && *cfg.FPS > 0 {
			userFPS = min(*cfg.FPS, capFPS)
		}
		if cfg.MaxEdge != nil && *cfg.MaxEdge > 0 {
			userMaxEdge = *cfg.MaxEdge
		}
		if cfg.KeyFrames != nil && *cfg.KeyFrames >= video.MinKeyframeSeconds {
			kf = *cfg.KeyFrames
		}
	}
	// The hardware rectangle stays fixed until renegotiation. The agent
	// applies both axes to each frame even if a portrait output changes to landscape.
	capEdge := min(video.MaxMaxEdge, max(ch.Width, ch.Height))
	maxEdge := computeNegotiatedMaxEdge(r.displayW, r.displayH, userMaxEdge, ch.Width, ch.Height)
	r.negotiatedChoiceW = ch.Width
	r.negotiatedChoiceH = ch.Height
	r.negotiatedCapFPS = capFPS
	r.negotiatedCapMaxEdge = capEdge
	r.negotiatedMaxEdge = maxEdge
	return video.Select{
		Codec:           ch.Codec,
		Profile:         ch.Profile,
		MinGeneration:   r.nextGeneration(),
		FPS:             userFPS,
		Bitrate:         bitrate,
		MaxEdge:         maxEdge,
		KeyframeSeconds: kf,
		LowLatency:      ch.LowLatency,
	}
}

func (r *run) handleVideoCapabilities(payload []byte) string {
	caps, err := video.ParseCapabilities(payload)
	if err != nil {
		if r.videoSelect != nil {
			r.m.d.Logger.Warn("winremote: ignoring malformed renegotiation video_capabilities", "err", err)
			return ""
		}
		return "controller sent malformed video capabilities"
	}
	r.lastVideoCaps = append([]byte(nil), payload...)
	selector, ch, err := r.selectVideo(caps)
	if err != nil {
		code := video.ReasonCodecUnsupported
		if errors.Is(err, video.ErrDisallowedByPolicy) {
			code = video.CodeCodecPolicy
		}
		r.sendCtl(JSONFrame(TypeError, map[string]string{"code": code, "detail": err.Error()}), false)
		if r.videoSelect != nil {
			// Runtime manual switch could not satisfy preference (e.g. failed codec excluded); keep current stream alive.
			return ""
		}
		return "no mutually supported allowed video codec"
	}
	r.videoSelector = selector
	// Skip redundant encoder restart when runtime renegotiation selects the exact same codec/profile/limits.
	if r.videoSelect != nil && r.videoSelect.Codec == ch.Codec && r.videoSelect.Profile == ch.Profile &&
		r.negotiatedChoiceW == ch.Width && r.negotiatedChoiceH == ch.Height && r.negotiatedCapFPS == min(ch.FPS, maxStreamFPS) {
		return ""
	}
	sel := r.buildVideoSelect(ch)
	r.videoSelect = &sel
	r.m.d.Logger.Info("winremote: video codec selected",
		"preference", caps.Preference, "codec", sel.Codec, "profile", sel.Profile,
		"fps", sel.FPS, "cap_fps", r.negotiatedCapFPS, "bitrate", sel.Bitrate, "min_generation", sel.MinGeneration)
	if r.link != nil {
		_ = r.link.Send(r.selectionFrame(sel))
	}
	return ""
}

func (r *run) noteFailedCodec(codec string) {
	if codec == "" {
		return
	}
	if r.failedCodecs == nil {
		r.failedCodecs = map[string]bool{}
	}
	r.failedCodecs[codec] = true
}

func (r *run) handleVideoFallback(payload []byte) string {
	fb, err := video.ParseFallback(payload)
	if err != nil {
		r.m.d.Logger.Warn("winremote: malformed video_fallback", "err", err)
		return ""
	}
	if r.videoSelector == nil {
		return ""
	}
	if r.videoSelect == nil || r.videoSelect.MinGeneration > r.lastForwardedGen || r.lastForwardedGen == 0 || fb.Generation != r.lastForwardedGen || (r.activeCodec != "" && fb.FailedCodec != r.activeCodec) {
		r.m.d.Logger.Info("winremote: ignoring stale or mismatched video fallback",
			"got_gen", fb.Generation, "active_gen", r.lastForwardedGen,
			"got_codec", fb.FailedCodec, "active_codec", r.activeCodec)
		return ""
	}
	next, err := r.videoSelector.HandleFallback(fb, r.lastForwardedGen)
	if errors.Is(err, video.ErrStaleGeneration) {
		r.m.d.Logger.Info("winremote: ignoring stale video fallback",
			"got_gen", fb.Generation, "active_gen", r.lastForwardedGen, "codec", fb.FailedCodec)
		return ""
	}
	if err != nil {
		code := video.ReasonCodecUnsupported
		if errors.Is(err, video.ErrDisallowedByPolicy) {
			code = video.CodeCodecPolicy
		}
		r.sendCtl(JSONFrame(TypeError, map[string]string{"code": code, "detail": err.Error()}), false)
		return "no fallback video codec available"
	}
	if next.Codec != fb.FailedCodec {
		r.noteFailedCodec(fb.FailedCodec)
	}
	sel := r.buildVideoSelect(next)
	r.videoSelect = &sel
	r.m.d.Logger.Info("winremote: switching video codec after fallback",
		"failed_codec", fb.FailedCodec, "reason", fb.Reason,
		"next_codec", sel.Codec, "min_generation", sel.MinGeneration)
	if r.link != nil {
		_ = r.link.Send(r.selectionFrame(sel))
	}
	return ""
}

func (r *run) handleAgentEncoderFailed(errCode, failedCodec string, failedGen uint32, detail string) string {
	if r.videoProto != video.ProtocolV2 || r.videoSelector == nil {
		r.sendCtl(JSONFrame(TypeError, map[string]string{
			"code":   errCode,
			"detail": detail,
		}), false)
		return "host encoder failed: " + detail
	}
	if r.videoSelect == nil {
		r.m.d.Logger.Info("winremote: ignoring host encoder error with no active selection",
			"code", errCode, "codec", failedCodec, "gen", failedGen)
		return ""
	}
	if failedCodec == "" || failedGen == 0 {
		return ""
	}
	// Correlate codec & generation against current active selection so stale errors never trigger wrong fallback.
	if failedCodec != r.videoSelect.Codec {
		r.m.d.Logger.Info("winremote: ignoring stale host encoder error for non-active codec",
			"code", errCode, "got_codec", failedCodec, "active_select_codec", r.videoSelect.Codec)
		return ""
	}
	if errCode == video.ReasonEncoderInitFailed {
		if failedGen != max(r.nextGeneration(), r.videoSelect.MinGeneration) {
			r.m.d.Logger.Info("winremote: ignoring stale host encoder_init_failed",
				"got_gen", failedGen, "min_gen", r.videoSelect.MinGeneration)
			return ""
		}
	} else {
		// Runtime failure must match the active forwarded generation (if already established).
		if failedGen != r.lastForwardedGen || failedGen < r.videoSelect.MinGeneration {
			r.m.d.Logger.Info("winremote: ignoring stale host encoder_runtime_failed",
				"got_gen", failedGen, "active_gen", r.lastForwardedGen)
			return ""
		}
	}
	if !video.IsKnownCodec(failedCodec) {
		r.sendCtl(JSONFrame(TypeError, map[string]string{"code": errCode, "detail": detail}), false)
		return "host encoder failed: " + detail
	}

	fbReason := video.ReasonEncoderInitFailed
	if errCode != video.ReasonEncoderInitFailed {
		fbReason = video.ReasonHardwareLost
	}
	fbGen := r.lastForwardedGen
	if fbGen == 0 {
		fbGen = 1
	}
	next, err := r.videoSelector.HandleFallback(video.Fallback{
		Generation:  fbGen,
		FailedCodec: failedCodec,
		Reason:      fbReason,
		Retryable:   false,
	}, r.lastForwardedGen)
	if err != nil {
		code := video.ReasonCodecUnsupported
		if errors.Is(err, video.ErrDisallowedByPolicy) {
			code = video.CodeCodecPolicy
		}
		r.sendCtl(JSONFrame(TypeError, map[string]string{
			"code":   code,
			"detail": err.Error(),
		}), false)
		return "host encoder failed: no fallback video codec available"
	}
	if next.Codec != failedCodec {
		r.noteFailedCodec(failedCodec)
	}

	sel := r.buildVideoSelect(next)
	if failedGen >= sel.MinGeneration {
		sel.MinGeneration = failedGen + 1
	}
	r.videoSelect = &sel
	r.m.d.Logger.Warn("winremote: host encoder failed, switching to fallback codec",
		"code", errCode, "failed_codec", failedCodec, "failed_gen", failedGen, "detail", detail,
		"next_codec", sel.Codec, "min_generation", sel.MinGeneration)
	if r.link != nil {
		_ = r.link.Send(r.selectionFrame(sel))
	}
	return ""
}

func (r *run) fromAgent(f Frame) string {
	if r.m != nil && r.m.d.UserHelper != nil {
		switch f.Type {
		case TypeHostClipboard, TypeHostClipboardImage, TypeFileRead, TypeFileState, TypeHostFileOffer, TypeHostFileData:
			return ""
		}
	}
	if f.Type == TypeUserState {
		r.takeDesktop(f)
		return ""
	}
	switch f.Type {
	case TypeVideo:
		if r.videoProto == video.ProtocolV2 || !r.m.videoPolicy().AllowsH264() {
			return ""
		}
		if len(f.Payload) < video.V1HeaderSize {
			return ""
		}
		key := f.Payload[16]&1 == 1
		r.forwardVideoFrame(f, key)
	case TypeVideoConfig:
		if r.videoProto != video.ProtocolV2 {
			return ""
		}
		cfg, err := video.ParseConfig(f.Payload)
		sel := r.videoSelect
		if err != nil || sel == nil || !r.m.videoPolicy().Allows(cfg.Codec) ||
			cfg.Generation != max(r.nextGeneration(), sel.MinGeneration) {
			return ""
		}
		var tag struct {
			SelectionID uint64 `json:"selection_id"`
		}
		if json.Unmarshal(f.Payload, &tag) != nil || tag.SelectionID > r.selectionID {
			return ""
		}
		// Ordered IPC can deliver a resize from the previous encoder after a new
		// selection was sent. Consume its sequence number, never its media.
		superseded := tag.SelectionID != 0 && tag.SelectionID < r.selectionID
		legacyResize := tag.SelectionID == 0 && sel.MinGeneration > r.lastForwardedGen &&
			cfg.Codec == r.activeCodec && cfg.Codec != sel.Codec
		if superseded || legacyResize {
			r.lastObservedGen = cfg.Generation
			return ""
		}
		if cfg.Codec != sel.Codec || cfg.Profile != sel.Profile || cfg.FPS > r.maxAllowedFPS() ||
			cfg.BitDepth != 8 || cfg.Chroma != video.Chroma420 ||
			cfg.Width > r.negotiatedChoiceW || cfg.Height > r.negotiatedChoiceH ||
			max(cfg.Width, cfg.Height) > r.maxAllowedEdge() {
			return ""
		}
		r.lastObservedGen = cfg.Generation
		r.lastForwardedGen = cfg.Generation
		if tag.SelectionID != 0 {
			f = JSONFrame(TypeVideoConfig, cfg)
		}
		r.activeCodecID = cfg.CodecID
		r.activeCodec = cfg.Codec
		r.evictedVideo.Store(false)
		r.needKey = true
		r.lastKeyReq = time.Time{}
		r.m.d.Logger.Info("winremote: video config forwarded",
			"generation", cfg.Generation, "codec", cfg.Codec,
			"width", cfg.Width, "height", cfg.Height, "fps", cfg.FPS, "bitrate", cfg.Bitrate)
		r.sendCtl(f, false)
	case TypeVideoV2:
		if r.videoProto != video.ProtocolV2 {
			return ""
		}
		hdr, err := video.DecodeV2Header(f.Payload)
		if err != nil || r.videoSelect == nil || hdr.Generation < r.videoSelect.MinGeneration || r.lastForwardedGen == 0 || hdr.Generation != r.lastForwardedGen || hdr.CodecID != r.activeCodecID {
			return ""
		}
		if !r.m.videoPolicy().Allows(hdr.Codec()) {
			return ""
		}
		r.forwardVideoFrame(f, hdr.Keyframe())
	case TypeDisplays:
		r.takeDisplays(f.Payload)
		if r.videoProto == video.ProtocolV2 && r.negotiatedChoiceW > 0 && r.negotiatedChoiceH > 0 {
			// If the active display grew beyond the previously negotiated hardware target
			// (e.g. virtual display resize or monitor switch), renegotiate once with cached caps.
			if len(r.lastVideoCaps) > 0 && (r.displayW > r.negotiatedChoiceW || r.displayH > r.negotiatedChoiceH) {
				_ = r.handleVideoCapabilities(r.lastVideoCaps)
			}
			userMaxEdge := 2560
			var cfg captureConfig
			if len(r.config) > 0 && json.Unmarshal(r.config, &cfg) == nil && cfg.MaxEdge != nil && *cfg.MaxEdge > 0 {
				userMaxEdge = *cfg.MaxEdge
			}
			newEdge := computeNegotiatedMaxEdge(r.displayW, r.displayH, userMaxEdge, r.negotiatedChoiceW, r.negotiatedChoiceH)
			if newEdge != r.negotiatedMaxEdge {
				r.negotiatedMaxEdge = newEdge
				if r.link != nil {
					_ = r.link.Send(JSONFrame(TypeConfig, map[string]int{"max_edge": newEdge}))
				}
			}
		}
		r.sendCtl(f, false)
	case TypeUnlockResult:
		r.sasAgain = nil
		var res struct {
			OK     bool   `json:"ok"`
			Reason string `json:"reason"`
		}
		if json.Unmarshal(f.Payload, &res) == nil {
			r.m.d.Logger.Info("winremote: auto-unlock finished", "ok", res.OK, "reason", res.Reason, "desktop", r.userDesktop)
		}
		r.sendCtl(f, false)
	case TypeError:
		var ev struct {
			Code        string `json:"code"`
			Codec       string `json:"codec"`
			Generation  uint32 `json:"generation"`
			SelectionID uint64 `json:"selection_id"`
			Detail      string `json:"detail"`
		}
		if json.Unmarshal(f.Payload, &ev) == nil {
			if ev.SelectionID != 0 && ev.SelectionID != r.selectionID {
				return ""
			}
			switch ev.Code {
			case video.ReasonEncoderInitFailed, "encoder_runtime_failed":
				return r.handleAgentEncoderFailed(ev.Code, ev.Codec, ev.Generation, ev.Detail)
			case "encoder_resource_exhausted":
				matchesSelection := r.videoSelect != nil && ev.Codec == r.videoSelect.Codec &&
					ev.Generation == max(r.nextGeneration(), r.videoSelect.MinGeneration)
				if matchesSelection || r.videoProto == video.ProtocolV1 {
					r.sendCtl(f, false)
					return "host encoder resources exhausted"
				}
				return ""
			case "local_emergency_exit":
				r.localExit = true
				r.sendCtl(f, false)
				return "local user triggered emergency exit"
			}
		}
		r.sendCtl(f, false)
	case TypeStats:
		var st struct {
			Privacy string  `json:"privacy"`
			Desktop *string `json:"desktop"`
			Locked  bool    `json:"locked"`
		}
		stOK := json.Unmarshal(f.Payload, &st) == nil
		if r.privacy {
			if !stOK || (st.Privacy != "overlay" && st.Privacy != "idd_off") {
				return "privacy protection lost"
			}
		}
		if !r.desktopReported && (st.Desktop != nil || st.Locked || !stOK) {
			desktop := ""
			if stOK && st.Desktop != nil {
				desktop = *st.Desktop
			}
			if st.Locked && desktop == "default" {
				desktop = ""
			}
			if desktop != r.userDesktop {
				r.userDesktop = desktop
				r.publishUserState()
			}
		}
		r.sendCtl(f, true)
	case TypeCursor:
		r.sendCtl(f, true)
	case TypeHostClipboard:
		if utf8.Valid(f.Payload) {
			r.sendCtl(f, false)
		}
	case TypeHostClipboardImage:
		if isValidPNG(f.Payload) {
			r.sendCtl(f, false)
		}
	case TypeAudio:
		if r.audio && len(f.Payload) > 8 {
			r.sendCtl(f, true)
		}
	case TypeAudioState:
		r.sendCtl(f, false)
	case TypeFileRead, TypeFileState, TypeHostFileOffer, TypeHostFileData:
		if r.files {
			r.sendCtl(f, false)
		}
	}
	return ""
}

func (r *run) forwardVideoFrame(f Frame, key bool) {
	if r.evictedVideo.Swap(false) {
		r.needKey = true
		r.onCongestion(time.Now())
		if r.link != nil && time.Since(r.lastKeyReq) >= 250*time.Millisecond {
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
	r.needKey = true
	r.onCongestion(time.Now())
	if time.Since(r.lastKeyReq) > time.Second && r.link != nil {
		r.lastKeyReq = time.Now()
		_ = r.link.Send(Frame{Type: TypeKeyframe})
	}
}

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

func withBitrate(raw []byte, bps int) []byte {
	var cfg captureConfig
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &cfg)
	}
	cfg.Bitrate = &bps
	b, _ := json.Marshal(cfg)
	return b
}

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
		// In-place bitrate adjustment: agent must NOT bump generation.
		_ = r.link.Send(Frame{Type: TypeConfig, Payload: withBitrate(nil, next)})
	}
	r.m.d.Logger.Info("winremote: lowered bitrate due to congestion", "bitrate", next)
}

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
		_ = r.link.Send(Frame{Type: TypeConfig, Payload: withBitrate(nil, next)})
	}
	r.m.d.Logger.Info("winremote: raised bitrate after recovery", "bitrate", next)
}

func isValidPNG(b []byte) bool {
	return len(b) >= 24 &&
		b[0] == 0x89 && b[1] == 'P' && b[2] == 'N' && b[3] == 'G' &&
		b[4] == 0x0d && b[5] == 0x0a && b[6] == 0x1a && b[7] == 0x0a
}

func (r *run) closeAgent() {
	if r.link != nil {
		_ = r.link.Send(Frame{Type: TypeBye})
		_ = r.link.Close()
		r.link = nil
	}
}

type userHelperResult struct {
	link AgentLink
	err  error
}

const (
	sasRepeats     = 3
	sasRepeatAfter = 1500 * time.Millisecond
)

// repeatSAS tries Ctrl+Alt+Del again while the lock screen's first page is still up.
func (r *run) repeatSAS() {
	r.sasAgain = nil
	if !r.lockScreen || r.sasLeft == 0 || r.m.d.SendSAS == nil {
		return
	}
	r.sasLeft--
	r.m.d.Logger.Info("winremote: lock screen still up, sending Ctrl+Alt+Del again")
	if err := r.m.d.SendSAS(); err != nil {
		r.m.d.Logger.Warn("winremote: auto-unlock SendSAS failed", "err", err)
	}
	r.sasAgain = time.After(sasRepeatAfter)
}

func (r *run) takeDesktop(f Frame) {
	var st struct {
		Desktop string
		Locked  bool
	}
	err := json.Unmarshal(f.Payload, &st)
	r.lockScreen = err == nil && st.Locked && st.Desktop == "default"
	if err != nil || r.lockScreen {
		st.Desktop = ""
	}
	r.desktopReported = true
	r.userDesktop = st.Desktop
	// During the capture handshake Ready must remain the first controller frame.
	if r.userHelperReady != nil {
		r.publishUserState()
	}
}

func (r *run) publishUserState() {
	if r.m == nil || r.m.d.UserHelper == nil {
		return
	}
	allowed := r.desktopAllowsUserHelper()
	r.sendCtl(JSONFrame(TypeUserState, map[string]any{"desktop": r.userDesktop, "locked": !allowed, "user_ready": allowed && r.userReady}), false)
}

func (r *run) desktopAllowsUserHelper() bool {
	return r.userDesktop == "default"
}

func (r *run) closeUserHelper() {
	if r.userReady {
		r.userReady = false
		r.publishUserState()
	}
	if r.userHelperCancel != nil {
		r.userHelperCancel()
		r.userHelperCancel = nil
		r.userHelperStarting = false
		r.userHelperReady = make(chan userHelperResult)
	}
	if r.userLink != nil {
		_ = r.userLink.Send(Frame{Type: TypeBye})
		_ = r.userLink.Close()
		r.userLink = nil
	}
}

func (r *run) syncUserHelper(ctx context.Context) {
	if r.m.d.UserHelper == nil || r.userHelperReady == nil {
		return
	}
	if !r.desktopAllowsUserHelper() {
		r.closeUserHelper()
		return
	}
	if r.userLink != nil && !r.userReady && !r.userReadyDeadline.IsZero() && time.Now().After(r.userReadyDeadline) {
		r.closeUserHelper()
		r.userHelperRetryAt = time.Now().Add(2 * time.Second)
	}
	if r.userLink != nil || r.userHelperStarting || time.Now().Before(r.userHelperRetryAt) {
		return
	}
	lifetime, cancel := context.WithCancel(ctx)
	r.userHelperCancel = cancel
	r.userHelperStarting = true
	starter := r.m.d.UserHelper
	opts := UserHelperOptions{Files: r.files}
	ch := r.userHelperReady
	go func() {
		hCtx, timeout := context.WithTimeout(lifetime, 4*time.Second)
		defer timeout()
		link, err := starter.StartUserHelper(hCtx, opts)
		if err == nil && link != nil && hCtx.Err() != nil {
			_ = link.Send(Frame{Type: TypeBye})
			_ = link.Close()
			link = nil
			err = hCtx.Err()
		}
		select {
		case ch <- userHelperResult{link: link, err: err}:
		case <-lifetime.Done():
			if link != nil {
				_ = link.Send(Frame{Type: TypeBye})
				_ = link.Close()
			}
		}
	}()
}

func (r *run) onUserHelperReady(res userHelperResult) {
	r.userHelperStarting = false
	if r.userHelperCancel != nil {
		r.userHelperCancel()
		r.userHelperCancel = nil
	}
	if res.err != nil {
		r.userHelperRetryAt = time.Now().Add(2 * time.Second)
		if !errors.Is(res.err, ErrNoInteractiveUser) {
			r.m.d.Logger.Debug("winremote: user helper unavailable", "err", res.err)
		}
		return
	}
	if !r.desktopAllowsUserHelper() || r.userLink != nil {
		_ = res.link.Send(Frame{Type: TypeBye})
		_ = res.link.Close()
		return
	}
	r.userLink = res.link
	r.userReadyDeadline = time.Now().Add(5 * time.Second)
	if r.files {
		_ = r.userLink.Send(JSONFrame(TypeFilesOn, map[string]bool{"on": true}))
	}
}

// Check the bound console at the data boundary too, including fast user switches
// where the old session may still have a desktop named Default.
func (r *run) checkUserLink() bool {
	if !r.desktopAllowsUserHelper() || r.userLink == nil {
		return false
	}
	if bound, ok := r.userLink.(interface{ consoleUnlocked() bool }); ok && !bound.consoleUnlocked() {
		r.closeUserHelper()
		r.userHelperRetryAt = time.Now().Add(time.Second)
		return false
	}
	return true
}

func (r *run) fromUserHelper(f Frame) {
	if !r.checkUserLink() {
		return
	}
	if f.Type == TypeUserState {
		if !r.userReady && len(f.Payload) == 0 {
			r.userReady = true
			r.publishUserState()
		}
		return
	}
	if !r.userReady {
		return
	}
	switch f.Type {
	case TypeHostClipboard:
		if utf8.Valid(f.Payload) {
			r.sendCtl(f, false)
		}
	case TypeHostClipboardImage:
		if isValidPNG(f.Payload) {
			r.sendCtl(f, false)
		}
	case TypeFileRead, TypeFileState, TypeHostFileOffer, TypeHostFileData:
		if r.files {
			r.sendCtl(f, false)
		}
	}
}

// A logged-out console is safe, but is not evidence of a successful lock.
var errNoActiveUser = errors.New("console has no active user")

type lockOutcome uint8

const (
	lockNotRequested lockOutcome = iota
	lockConfirmed
	lockNoUser
	lockFailed
)

func (o lockOutcome) String() string {
	switch o {
	case lockConfirmed:
		return "locked"
	case lockNoUser:
		return "no_user"
	case lockFailed:
		return "unconfirmed"
	}
	return "not_requested"
}

func (r *run) confirmLock(timeout time.Duration) lockOutcome {
	locker := r.privacyLocker
	if locker == nil {
		locker = r.m.d.Locker
	}
	if locker == nil {
		return lockFailed
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	err := locker.LockNow(ctx)
	switch {
	case err == nil:
		return lockConfirmed
	case errors.Is(err, errNoActiveUser):
		return lockNoUser
	default:
		r.m.d.Logger.Warn("winremote: workstation lock unconfirmed", "err", err)
		return lockFailed
	}
}

func (r *run) coverSessions(ctx context.Context) {
	coverer, ok := r.m.d.Agent.(sessionCoverer)
	if !ok || !r.privacy {
		return
	}
	for _, cover := range coverer.CoverDisconnected(ctx, r.covers) {
		if r.covers == nil {
			r.covers = map[uint32]SessionCover{}
		}
		r.covers[cover.Session()] = cover
	}
}

func (r *run) closeCovers() {
	for id, cover := range r.covers {
		cover.Close(r.coverLock)
		delete(r.covers, id)
	}
}

// retireAgent is closeAgent for when the computer is known to be locked.
func (r *run) retireAgent() {
	link, ok := r.link.(interface{ retire() error })
	if !ok {
		r.closeAgent()
		return
	}
	_ = r.link.Send(Frame{Type: TypeBye})
	_ = link.retire()
	r.link = nil
}

func (r *run) announceBeforeClose(outcome lockOutcome) {
	if r.beforeAgentClose != nil {
		r.beforeAgentClose(outcome)
	}
}

func (r *run) teardownAgent() lockOutcome {
	if !r.privacy {
		r.announceBeforeClose(lockNotRequested)
		r.closeAgent()
		return lockNotRequested
	}
	if r.link != nil {
		_ = r.link.Send(JSONFrame(TypePrivacyControl, map[string]bool{"on": true, "lock_now": true}))
	}
	// Keep both attempts within the manager's five second shutdown budget.
	outcome := r.confirmLock(2 * time.Second)
	if outcome == lockFailed {
		outcome = r.confirmLock(time.Second)
	}
	if outcome != lockFailed {
		r.announceBeforeClose(outcome)
		r.retireAgent()
	} else {
		r.m.d.Logger.Error("winremote: privacy lock unconfirmed, remote access ended")
	}
	return outcome
}

// Once the controller is disconnected, normal recovery observes the bound
// console. On shutdown, transfer the shield to an agent advertising local recovery.
func (r *run) recoverPrivacy() {
	if r.link == nil {
		return
	}
	if !r.privacy || r.localExit {
		r.closeAgent()
		return
	}
	observer, _ := r.privacyLocker.(interface{ safeToRelease() bool })
	if observer == nil {
		observer, _ = r.m.d.Locker.(interface{ safeToRelease() bool })
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	shutdown := r.m.shutdown
	nextLock := time.Now().Add(lockRetryEvery)
	// Do not keep a disconnected controller in m.cur for the lifetime of
	// a failed lock. The manager can supervise at most one isolated guard.
	var handoff <-chan time.Time
	if r.stopping != nil {
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		handoff = timer.C
	}
	for {
		select {
		case f, ok := <-r.link.Frames():
			if !ok {
				if !r.detachPrivacy() {
					r.closeAgent()
				}
				return
			}
			var ev struct{ Code string }
			if f.Type == TypeError && json.Unmarshal(f.Payload, &ev) == nil && ev.Code == "local_emergency_exit" {
				r.closeAgent()
				return
			}
		case <-tick.C:
			if observer != nil && observer.safeToRelease() {
				r.closeAgent()
				return
			}
			// Windows ignores a lock while it goes to sleep or wakes up, and local input is
			// blocked: without another try the screen would stay black for good.
			if now := time.Now(); !now.Before(nextLock) {
				if r.confirmLock(time.Second) != lockFailed {
					r.m.d.Logger.Info("winremote: privacy lock confirmed on a later try")
					r.closeAgent()
					return
				}
				nextLock = time.Now().Add(lockRetryEvery)
			}
		case <-shutdown:
			if observer != nil && observer.safeToRelease() {
				r.closeAgent()
				return
			}
			if r.detachPrivacy() {
				return
			}
			shutdown = nil
		case <-handoff:
			r.m.guardPrivacy(r)
			return
		case <-r.stopping:
			if observer != nil && observer.safeToRelease() {
				r.closeAgent()
				return
			}
			select {
			case <-shutdown:
				if r.detachPrivacy() {
					return
				}
			default:
			}
			r.m.guardPrivacy(r)
			return
		}
	}
}

const lockRetryEvery = 2 * time.Second

func (r *run) detachPrivacy() bool {
	link, ok := r.link.(interface{ detachPrivacy() bool })
	if r.localRecovery && ok && link.detachPrivacy() {
		r.link = nil
		return true
	}
	return false
}

func (r *run) finish(reason string) string {
	// Before the teardown, so the reason is on record even if the teardown never returns.
	began := time.Now()
	r.m.d.Logger.Info("winremote: session ending", "reason", reason, "privacy", r.privacy,
		"agent_silent_ms", began.Sub(r.lastAgent).Milliseconds(), "controller_silent_ms", began.Sub(r.lastCtl).Milliseconds())
	r.closeUserHelper()
	crashed := reason == "host agent crashed during privacy session"
	announced := false
	// The controller waits for TypeEnd to learn that the computer is locked. It goes out as soon
	// as that is known: closing the agent waits for its process to exit and the displays to be
	// put back, which can take longer than the controller is willing to wait.
	announce := func(outcome lockOutcome) {
		announced = true
		if outcome == lockConfirmed && crashed {
			reason += " (workstation locked)"
		}
		if outcome == lockFailed {
			r.coverLock = true
			reason += " (privacy lock UNCONFIRMED)"
		}
		if r.out == nil {
			return
		}
		// Pictures still queued are worth nothing now and would hold TypeEnd back.
		r.out.dropMedia()
		if outcome == lockFailed {
			_, _ = r.out.push(JSONFrame(TypeError, map[string]string{
				"code":   "privacy_lock_failed",
				"detail": "workstation lock could not be confirmed before ending privacy session",
			}), false)
		}
		endPayload := map[string]any{"reason": reason}
		if outcome == lockNoUser {
			endPayload["lock_state"] = "no_active_user"
		}
		if outcome == lockFailed {
			endPayload["lock_confirmed"] = false
		}
		_, _ = r.out.push(JSONFrame(TypeEnd, endPayload), false)
		r.flushController()
	}
	r.beforeAgentClose = announce
	outcome := r.teardownAgent()
	r.beforeAgentClose = nil
	if !announced {
		announce(outcome)
	}
	_ = r.conn.Close()
	r.m.d.Logger.Info("winremote: session ended", "lock", outcome, "took_ms", time.Since(began).Milliseconds())
	return reason
}

// flushController waits until the queued frames are on their way, then ends our side of the stream.
func (r *run) flushController() {
	r.out.close()
	if r.writerDone == nil {
		return
	}
	select {
	case <-r.writerDone:
	case <-time.After(endFlushTimeout):
		return
	}
	if c, ok := r.conn.(interface{ CloseWrite() error }); ok {
		_ = c.CloseWrite()
	}
	// Closing with input from the controller still unread can reset the connection and lose
	// what was just written.
	time.Sleep(endLinger)
}

const (
	endFlushTimeout = 3 * time.Second
	endLinger       = 200 * time.Millisecond
)
