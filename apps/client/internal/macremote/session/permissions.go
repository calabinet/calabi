package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// PermState is one privacy permission as the agent application reports it.
type PermState string

const (
	PermGranted PermState = "granted"
	PermMissing PermState = "missing"
	PermUnknown PermState = "unknown" // nobody is logged in, or the check could not run
)

// Names of the permissions, as used in the API and in reject frames.
const (
	PermScreenRecording = "screen-recording"
	PermInputMonitoring = "input-monitoring"
	PermAccessibility   = "accessibility"
	PermScreenSharing   = "screen-sharing"
)

// Permissions are the three grants remote control needs.
type Permissions struct {
	ScreenRecording PermState `json:"screen_recording"`
	InputMonitoring PermState `json:"input_monitoring"`
	Accessibility   PermState `json:"accessibility"`
	OS              string    `json:"os,omitempty"`
	CheckedAt       int64     `json:"checked_at,omitempty"`
}

// UnknownPermissions is the answer when nothing could be checked.
func UnknownPermissions() Permissions {
	return Permissions{ScreenRecording: PermUnknown, InputMonitoring: PermUnknown, Accessibility: PermUnknown}
}

// Missing lists the permissions that are not granted. Unknown counts as missing: remote
// control must not start on a guess.
func (p Permissions) Missing() []string {
	var out []string
	if p.ScreenRecording != PermGranted {
		out = append(out, PermScreenRecording)
	}
	if p.InputMonitoring != PermGranted {
		out = append(out, PermInputMonitoring)
	}
	if p.Accessibility != PermGranted {
		out = append(out, PermAccessibility)
	}
	return out
}

// ParseCheck reads the one JSON line `calabi-capture --check` prints. Injection needs both the
// accessibility trust and the post-event grant, so it counts as granted only when both are.
func ParseCheck(out []byte) (Permissions, error) {
	line := strings.TrimSpace(string(out))
	if i := strings.LastIndex(line, "\n"); i >= 0 {
		line = strings.TrimSpace(line[i+1:]) // anything the system printed before it is noise
	}
	var v struct {
		ScreenRecording *bool  `json:"screen_recording"`
		InputMonitoring *bool  `json:"input_monitoring"`
		Accessibility   *bool  `json:"accessibility"`
		PostEvent       *bool  `json:"post_event"`
		OS              string `json:"os"`
	}
	if err := json.Unmarshal([]byte(line), &v); err != nil {
		return UnknownPermissions(), fmt.Errorf("unreadable permission check: %w", err)
	}
	if v.ScreenRecording == nil || v.InputMonitoring == nil || v.Accessibility == nil || v.PostEvent == nil {
		return UnknownPermissions(), errors.New("incomplete permission check")
	}
	state := func(ok bool) PermState {
		if ok {
			return PermGranted
		}
		return PermMissing
	}
	return Permissions{
		ScreenRecording: state(*v.ScreenRecording),
		InputMonitoring: state(*v.InputMonitoring),
		Accessibility:   state(*v.Accessibility && *v.PostEvent),
		OS:              v.OS,
		CheckedAt:       time.Now().Unix(),
	}, nil
}

// PermissionChecker asks the agent application, in the console user's session, what it may do.
type PermissionChecker interface {
	// Check reports the permissions. With request it also asks the system for the missing
	// ones, which registers the app in System Settings and shows the prompts.
	Check(ctx context.Context, request bool) (Permissions, error)
}

// startingChecker is a PermissionChecker that can wait for its agent in a user session that is
// still coming up after a login.
type startingChecker interface {
	CheckStarting(ctx context.Context) (Permissions, error)
}

// Panes of System Settings the person can be sent to.
var settingsPanes = map[string]string{
	PermScreenRecording: "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture",
	PermInputMonitoring: "x-apple.systempreferences:com.apple.preference.security?Privacy_ListenEvent",
	PermAccessibility:   "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility",
	PermScreenSharing:   "x-apple.systempreferences:com.apple.preferences.sharing?Services_ScreenSharing",
}

// SettingsURL returns the deep link of a pane, "" for an unknown name.
func SettingsURL(pane string) string { return settingsPanes[pane] }

// MinMacOS is the oldest macOS that has the screen capture framework remote control uses.
const minMajor, minMinor = 12, 3

// SupportedOS reports whether a macOS version string such as "27.2.1" can do remote control.
func SupportedOS(version string) error {
	parts := strings.Split(strings.TrimSpace(version), ".")
	major, err := strconv.Atoi(parts[0])
	if err != nil || major <= 0 {
		return fmt.Errorf("unreadable macOS version %q", version)
	}
	minor := 0
	if len(parts) > 1 {
		if minor, err = strconv.Atoi(parts[1]); err != nil {
			return fmt.Errorf("unreadable macOS version %q", version)
		}
	}
	if major < minMajor || (major == minMajor && minor < minMinor) {
		return fmt.Errorf("remote control needs macOS %d.%d or newer, this Mac has %s", minMajor, minMinor, version)
	}
	return nil
}

// NotReadyError says why this Mac cannot do remote control right now; the controller gets
// Code and Missing in the reject frame so it can show something specific.
type NotReadyError struct {
	Code    string // unsupported-os, screen-lock, permissions, no-console-user
	Missing []string
	Msg     string
	// Unanswered is set when a check timed out, so nothing is known yet.
	Unanswered bool
}

func (e *NotReadyError) Error() string { return e.Msg }

// Readiness checks, in order, what a session needs from the Mac itself. In a hand-over the
// permissions are asked for while the screen lock setting is still being read; the answers are
// judged in the same order, and both must be right.
type Readiness struct {
	OSVersion   func() (string, error)
	ScreenLock  func() error
	Permissions PermissionChecker
	// Seen receives every permission result, so the status can show the last one.
	Seen func(Permissions)
}

// Check runs the checks and returns a *NotReadyError for the first thing that is wrong.
func (r Readiness) Check(ctx context.Context) error {
	return r.check(ctx, nil)
}

func (r Readiness) check(ctx context.Context, trace *handoverTrace) error {
	if r.OSVersion != nil {
		started := time.Now()
		v, err := r.OSVersion()
		trace.add("os", started)
		if err != nil {
			return &NotReadyError{Code: "unsupported-os", Msg: err.Error()}
		}
		if err := SupportedOS(v); err != nil {
			return &NotReadyError{Code: "unsupported-os", Msg: err.Error()}
		}
	}
	var asked chan permissionAnswer // the permissions, asked for ahead
	if sc, ok := r.Permissions.(startingChecker); ok && trace != nil {
		// Right after a login each of the two takes seconds (real Mac, 2026-12-26: 6.3 and 2.3 s).
		pctx, cancel := context.WithCancel(ctx)
		defer cancel() // refused for another reason: nobody waits for the answer
		asked = make(chan permissionAnswer, 1)
		go func() { asked <- askStarting(pctx, sc) }()
	}
	// Asked again only after no answer: a setting that was right seconds ago, in the same
	// hand-over, is not read once more.
	if r.ScreenLock != nil && (trace == nil || !trace.lockOK) {
		started := time.Now()
		err := r.ScreenLock()
		trace.add("screen_lock", started)
		if err != nil {
			return &NotReadyError{Code: "screen-lock", Msg: err.Error(), Unanswered: errors.Is(err, context.DeadlineExceeded)}
		}
		if trace != nil {
			trace.lockOK = true
		}
	}
	if r.Permissions != nil {
		started := time.Now()
		var p Permissions
		var err error
		if asked != nil {
			a := <-asked
			p, err = a.p, a.err
			trace.addAll(a.startup)
			trace.addMillis("permissions", a.took.Milliseconds())
		} else {
			p, err = r.Permissions.Check(ctx, false)
			trace.add("permissions", started)
		}
		if err != nil {
			if errors.Is(err, errNoConsoleUser) {
				return &NotReadyError{Code: "no-console-user", Msg: "nobody is logged in at this Mac"}
			}
			return &NotReadyError{Code: "permissions", Msg: "could not check the permissions: " + err.Error()}
		}
		if r.Seen != nil {
			r.Seen(p)
		}
		if missing := p.Missing(); len(missing) > 0 {
			return &NotReadyError{Code: "permissions", Missing: missing, Msg: "missing permission: " + strings.Join(missing, ", ")}
		}
	}
	return nil
}

type permissionAnswer struct {
	p       Permissions
	err     error
	took    time.Duration
	startup map[string]int64
}

func askStarting(ctx context.Context, sc startingChecker) (a permissionAnswer) {
	began := time.Now()
	a.p, a.err = sc.CheckStarting(ctx)
	a.took = time.Since(began)
	if timed, ok := sc.(interface{ StartupMillis() map[string]int64 }); ok {
		a.startup = timed.StartupMillis()
	}
	return a
}

var errNoConsoleUser = errors.New("no user is logged in at the console")
