package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// Login window option. Nobody is logged in, so there is no
// user session to run the guard or the capture in; the controller talks to the system's Screen
// Sharing through this daemon (a plain byte pipe to 127.0.0.1:5900), types the account password
// there, and reconnects for a normal session once the login went through.

// LoginEvent is something the login watcher saw.
type LoginEvent struct {
	// Kind is "commit" (the password was submitted at the login window), "failed" (the login
	// window rejected it) or "user" (a user is now at the console).
	Kind string
	UID  int
}

// LoginWatcher reports the hand-over from the login window to a user's desktop. Its channel
// closes when ctx ends.
type LoginWatcher interface {
	Watch(ctx context.Context) <-chan LoginEvent
}

// Rejection codes for the login window mode.
const (
	CodeLoginWindowOff = "login_window_off"
	CodeScreenSharing  = "screen_sharing_off"
	CodeHandover       = "login_in_progress"
)

// ScreenSharingAddr is where the system's Screen Sharing listens.
const ScreenSharingAddr = "127.0.0.1:5900"

// DialScreenSharing connects to the system's Screen Sharing on this Mac.
func DialScreenSharing() (net.Conn, error) {
	return net.DialTimeout("tcp", ScreenSharingAddr, 2*time.Second)
}

// serveLogin runs a connection that arrived while nobody is logged in.
func (r *run) serveLogin(ctx context.Context) string {
	m, d := r.m, r.m.d
	if d.Store == nil {
		return r.rejectWith("nobody is logged in at the Mac and remote login at the login window is not switched on", CodeLoginWindowOff, nil)
	}
	set := d.Store.Load()
	if !set.Enabled || set.LoginWindowDisabled {
		return r.rejectWith("nobody is logged in at the Mac and remote login at the login window is not switched on", CodeLoginWindowOff, nil)
	}
	// A login just went in: the desktop is on its way and the display is being held down. A
	// connection now would land in the login window again; the controller retries instead.
	m.mu.Lock()
	handover := m.suppressDone != nil
	m.mu.Unlock()
	if handover {
		return r.rejectWith("the Mac is logging in; try again in a few seconds", CodeHandover, nil)
	}
	if d.DialScreenSharing == nil {
		return r.reject("remote login at the login window is not available here")
	}
	ss, err := d.DialScreenSharing()
	if err != nil {
		return r.rejectWith("Screen Sharing is not switched on at the Mac (System Settings > General > Sharing)", CodeScreenSharing, nil)
	}
	defer ss.Close()

	// The login window draws above any window, so the physical displays are blacked out instead
	// (gamma; Screen Sharing still sends the real picture), before the display is woken. The black
	// is handed to the hand-over when a login goes in and let go otherwise.
	m.holdBlackout()
	handedOver := false
	defer func() {
		if !handedOver {
			m.dropBlackout()
		}
	}()

	// The display of an unattended Mac is usually asleep, and a sleeping display shows nothing.
	var stopWake func()
	if d.Display != nil {
		if stop, err := d.Display.BeginLoginWake(); err == nil {
			stopWake = stop
			defer func() {
				if stopWake != nil {
					stopWake()
				}
			}()
		} else {
			d.Logger.Warn("mac remote control: waking the display failed", "err", err)
		}
		if release, err := d.Display.Hold(); err == nil {
			defer release()
		}
	}

	ready := map[string]any{"version": ProtocolVersion, "mode": "login"}
	if d.LoginLayout != nil {
		if screens, err := d.LoginLayout(); err != nil {
			d.Logger.Warn("mac remote control: could not read the display layout", "err", err)
		} else if len(screens) > 0 {
			ready["screens"] = screens
		}
	}
	if _, err := r.conn.Write(JSONFrame(TypeReady, ready).Encode()); err != nil {
		return "controller connection failed: " + err.Error()
	}
	m.markActive(r)
	if d.WarmAgents != nil {
		// Normally done long ago; this is for a daemon that has just started.
		go d.WarmAgents(ctx)
	}

	var events <-chan LoginEvent
	if d.LoginWatcher != nil {
		wctx, wcancel := context.WithCancel(ctx)
		defer wcancel()
		events = d.LoginWatcher.Watch(wctx)
	}

	// From here on the connection carries the remote framebuffer protocol, byte for byte. The
	// daemon does not look inside it: the account password never passes through anything here
	// that could log it.
	pipeDone := make(chan string, 2)
	go func() {
		_, err := io.Copy(ss, r.conn)
		pipeDone <- closeReason("controller disconnected", err)
	}()
	go func() {
		_, err := io.Copy(r.conn, ss)
		pipeDone <- closeReason("Screen Sharing closed the connection", err)
	}()

	for {
		select {
		case reason := <-r.stopCh:
			r.conn.Close()
			return reason
		case reason := <-pipeDone:
			r.conn.Close()
			return reason
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			switch ev.Kind {
			case "commit", "user":
				// The password went in, or the desktop is already coming: hold the display down
				// until the guard of a normal session covers the screen, and let the controller
				// reconnect for it.
				if stopWake != nil {
					stopWake()
					stopWake = nil
				}
				suppressed := m.startSuppress()
				r.conn.Close()
				if ev.Kind == "user" && ev.UID != d.Store.Load().EnabledUID {
					// Somebody else is at the Mac itself: lock it, but never hold their screen black.
					return "another user logged in"
				}
				handedOver = suppressed
				return "logged in at the login window"
			}
		}
	}
}

func closeReason(base string, err error) string {
	if err == nil || errors.Is(err, io.EOF) {
		return base
	}
	return fmt.Sprintf("%s: %v", base, err)
}

// markActive records that the session reached the stage a controller can see.
func (m *Manager) markActive(r *run) {
	m.mu.Lock()
	r.active = true
	r.since = time.Now().Unix()
	m.mu.Unlock()
}

// startSuppress keeps the display asleep (which locks the Mac) while the login hands over to
// the desktop. The login pushes the display awake again within about a second, so the sleep is
// repeated until a normal session has its guard up (stopSuppress) or the time is up. When the
// time is up and the user at the console is not the one who switched remote control on, the Mac
// is locked once more. The daemon's blackout (holdBlackout) stays on for as long and is let go
// with the suppression. It returns false when there is nothing to suppress with: the caller
// then still owns the blackout.
func (m *Manager) startSuppress() bool {
	if m.d.Locker == nil {
		return false
	}
	m.mu.Lock()
	if m.suppressDone != nil {
		m.mu.Unlock()
		return true
	}
	stop := make(chan struct{})
	m.suppressStop = stop
	every, limit := m.d.SuppressEvery, m.d.SuppressFor
	done := make(chan struct{})
	m.suppressSince = time.Now()
	deadline := m.suppressSince.Add(limit)
	m.suppressDone, m.suppressBy = done, deadline
	m.mu.Unlock()
	// A wrong password ends the hand-over: the login window shows its error and the controller
	// must be able to reconnect to try again, so the display is let go as soon as the login
	// window says so.
	if m.d.LoginWatcher != nil {
		wctx, wcancel := context.WithCancel(context.Background())
		events := m.d.LoginWatcher.Watch(wctx)
		go func() {
			defer wcancel()
			for {
				select {
				case <-stop:
					return
				case ev, ok := <-events:
					if !ok {
						return
					}
					if ev.Kind == "failed" {
						m.stopSuppressIf(stop)
						return
					}
					// Somebody else is logging in at the Mac itself: nobody is controlling it
					// remotely, so their screen is not held down any longer.
					if ev.Kind == "user" && ev.UID != m.d.Store.Load().EnabledUID {
						m.stopSuppressIf(stop)
						return
					}
				}
			}
		}()
	}
	go func() {
		// The worker owns blackout release. Do not wake the display until
		// the last LockNow call and the release have both returned.
		defer func() {
			m.dropBlackout()
			m.mu.Lock()
			if m.suppressStop == stop {
				m.suppressStop = nil
				close(stop)
			}
			m.suppressDone = nil
			close(done)
			m.mu.Unlock()
		}()
		timeout := time.NewTimer(time.Until(deadline))
		defer timeout.Stop()
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			_ = m.d.Locker.LockNow()
			select {
			case <-stop:
				return
			case <-timeout.C:
				if m.d.ConsoleUID != nil && m.d.Store != nil {
					if uid, err := m.d.ConsoleUID(); err == nil && uid != m.d.Store.Load().EnabledUID {
						_ = m.d.Locker.LockNow()
					}
				}
				return
			case <-tick.C:
			}
		}
	}()
	return true
}

// stopSuppressIf ends the repeated display sleep that was started with this stop channel.
func (m *Manager) stopSuppressIf(stop chan struct{}) bool {
	m.mu.Lock()
	same := stop != nil && m.suppressStop == stop
	done := m.suppressDone
	if same {
		m.suppressStop = nil
		close(stop)
	}
	m.mu.Unlock()
	if done != nil {
		<-done
	}
	return same
}

func (m *Manager) stopSuppress() {
	m.mu.Lock()
	stop := m.suppressStop
	m.mu.Unlock()
	if !m.stopSuppressIf(stop) {
		m.dropBlackout()
	}
}

// holdBlackout blacks out the physical displays until dropBlackout, once however often it is
// called. A failure is logged and the session goes on: the screen is what it was before.
func (m *Manager) holdBlackout() {
	if m.d.Blackout == nil {
		return
	}
	m.mu.Lock()
	held := m.blackoutRelease != nil
	m.mu.Unlock()
	if held {
		return
	}
	release, err := m.d.Blackout()
	if err != nil {
		m.d.Logger.Warn("mac remote control: blacking out the displays failed", "err", err)
		return
	}
	m.mu.Lock()
	if m.blackoutRelease != nil { // somebody else got there first
		m.mu.Unlock()
		release()
		return
	}
	m.blackoutRelease = release
	m.mu.Unlock()
	m.d.Logger.Info("mac remote control: displays blacked out")
}

// dropBlackout gives the physical displays back, if the daemon holds them black.
func (m *Manager) dropBlackout() {
	m.mu.Lock()
	release := m.blackoutRelease
	m.blackoutRelease = nil
	m.mu.Unlock()
	if release != nil {
		release()
		m.d.Logger.Info("mac remote control: displays given back")
	}
}
