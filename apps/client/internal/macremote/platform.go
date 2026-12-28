package macremote

import (
	"context"
	"errors"
	"net"
	"time"
)

// ErrUnsupported is returned on platforms other than macOS.
var ErrUnsupported = errors.New("macOS remote control is not supported on this platform")

// ErrNoConsoleUser means nobody is logged in at the console, so there is no user session
// to run the guard in.
var ErrNoConsoleUser = errors.New("no user is logged in at the console")

// Launcher starts the guard in the console user's graphical session.
type Launcher interface {
	Start(ctx context.Context) error
}

// Locker locks the screen right now. It must be safe to call from any goroutine and more
// than once.
type Locker interface {
	LockNow() error
	// Preflight reports whether LockNow really locks (the "require password immediately after
	// sleep" setting). Remote control must not start when it does not.
	Preflight() error
}

// PeerChecker decides whether a connection to the guard socket really is the guard.
type PeerChecker interface {
	Check(conn net.Conn) error
}

// PeerTimes says how long recognizing a peer took. Signature is the part spent on the code
// signature, zero when this build has nothing to check it against.
type PeerTimes struct {
	Total, Signature time.Duration
	Known            KnownResult
}

// KnownResult says whether the code hash alone recognized the peer (see KnownCode).
type KnownResult int8

const (
	KnownNotAsked KnownResult = iota
	KnownMiss
	KnownHit
)

// Record adds the times to a session's timings under a stage name such as "guard".
func (t PeerTimes) Record(ms map[string]int64, stage string) {
	ms[stage+"_verify"] = t.Total.Milliseconds()
	if t.Signature > 0 {
		ms[stage+"_signature"] = t.Signature.Milliseconds()
	}
	if t.Known != KnownNotAsked {
		ms[stage+"_known"] = int64(t.Known - KnownMiss) // 0 no, 1 yes
	}
}

// CheckPeer is p.Check with the time it took; a nil p accepts everyone.
func CheckPeer(p PeerChecker, conn net.Conn) (t PeerTimes, err error) {
	began := time.Now()
	switch c := p.(type) {
	case nil:
	case interface {
		CheckTimed(net.Conn) (PeerTimes, error)
	}:
		t, err = c.CheckTimed(conn)
	default:
		err = c.Check(conn)
	}
	t.Total = time.Since(began)
	return t, err
}
