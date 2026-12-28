package session

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
)

type lockedLocker struct{ err error }

func (l lockedLocker) LockNow(context.Context) error { return l.err }

// A hung agent must not outlive a confirmed lock, and must be left alone without one.
func TestPrivacyAgentIsEndedOnlyOnceLocked(t *testing.T) {
	for name, c := range map[string]struct {
		err     error
		retired bool
	}{
		"locked":      {nil, true},
		"no user":     {errNoActiveUser, true},
		"unconfirmed": {context.DeadlineExceeded, false},
	} {
		ours, theirs := net.Pipe()
		go func() { _, _ = io.Copy(io.Discard, theirs) }()
		link := NewStreamAgentLink(ours, func() {})
		retired := false
		link.onRetire = func() { retired = true }
		m := &Manager{d: Deps{Locker: lockedLocker{c.err}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}}
		r := &run{m: m, privacy: true, link: link}
		r.teardownAgent()
		if retired != c.retired {
			t.Errorf("%s: retired = %v, want %v", name, retired, c.retired)
		}
		_ = theirs.Close()
	}
}
