package macremote

import (
	"errors"
	"strings"
	"time"
)

// Commands the daemon sends to the guard.
const (
	CmdArm    = "arm"
	CmdDisarm = "disarm"
	CmdPing   = "ping"
	// CmdEnding tells the guard the session is ending and the real screens are about to come
	// back from the mirror: it drops the icon and text and leaves the plain black cover, so a
	// frame that shows while the displays change is black (two icons showed, real Mac, 2026-12-16).
	CmdEnding = "ending"
)

// Messages the guard sends back.
const (
	MsgHello       = "hello"
	MsgArmed       = "armed"
	MsgDisarmed    = "disarmed"
	MsgPong        = "pong"
	MsgDisplays    = "displays"
	MsgTapReenable = "tap-reenabled"
	MsgLocalExit   = "local-exit"
	MsgFail        = "fail"
	// MsgBlackout reports state=on|off: the guard blacked out the physical displays (gamma)
	// because the lock screen or the screen saver is up, or gave them back.
	MsgBlackout = "blackout"
)

// Timing shared with the guard. The guard fails closed after HeartbeatTimeout without a
// ping; keep the two numbers in step with tools/mac-remote-agent/Guard/main.swift.
const (
	HelloTimeout      = 5 * time.Second
	ArmTimeout        = 5 * time.Second
	HeartbeatInterval = 2 * time.Second
	HeartbeatTimeout  = 6 * time.Second
	DisarmTimeout     = 2 * time.Second
)

// GuardMessage is one parsed line from the guard.
type GuardMessage struct {
	Kind string
	Args map[string]string
}

var errEmptyLine = errors.New("empty line")

// ParseGuardLine parses "kind key=value key=value". Unknown kinds are returned as they
// are so a newer guard talking to an older daemon is logged rather than fatal.
func ParseGuardLine(line string) (GuardMessage, error) {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return GuardMessage{}, errEmptyLine
	}
	m := GuardMessage{Kind: fields[0], Args: map[string]string{}}
	for _, f := range fields[1:] {
		if k, v, ok := strings.Cut(f, "="); ok && k != "" {
			m.Args[k] = v
		}
	}
	return m, nil
}
