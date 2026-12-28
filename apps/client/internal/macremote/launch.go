package macremote

import (
	"context"
	"sync"
	"time"
)

// Nudger starts the process again only if it is not running, unlike Launcher.Start, which
// replaces a running one.
type Nudger interface {
	Nudge(ctx context.Context) error
}

// Variables so tests can shorten them.
var (
	launchCommandLimit = 10 * time.Second
	nudgeEvery         = 3 * time.Second
	// Longer than the slowest start seen after a login (25 s), so that what is replaced is stuck
	// and not merely late.
	relaunchAfter = 35 * time.Second
)

// Launched is the end of a launch command.
type Launched struct {
	Err  error // nothing was launched
	Took time.Duration
}

// Launch runs the launch command without making the caller wait for it: right after a login the
// command has returned more than nine seconds after the process it started had connected (real
// Mac, 2026-12-26). Its end arrives on the channel, once.
//
// A patient launch is for a process that may take long to come up, because macOS holds new
// processes of the user's session back after a login. Launching again with Start would kill the
// one that is still starting, so it is only nudged until stop, which covers one that died early.
// One that is running but stuck is not helped by that: it is replaced, once, after relaunchAfter.
// A command that hangs counts as launched. stop is for when the process is there: it does not
// interrupt a command that is still running. Ending ctx does.
func Launch(ctx context.Context, l Launcher, patient bool) (ended <-chan Launched, stop func()) {
	res := make(chan Launched, 1)
	quit := make(chan struct{})
	var once sync.Once
	limit, every, replaceAfter := launchCommandLimit, nudgeEvery, relaunchAfter
	stop = func() { once.Do(func() { close(quit) }) }
	go func() {
		began := time.Now()
		var relaunch <-chan time.Time
		cmdCtx, cancel := ctx, context.CancelFunc(func() {})
		if patient {
			cmdCtx, cancel = context.WithTimeout(ctx, limit)
			stuck := time.NewTimer(replaceAfter)
			defer stuck.Stop()
			relaunch = stuck.C
		}
		err := l.Start(cmdCtx)
		if patient && cmdCtx.Err() != nil && ctx.Err() == nil {
			err = nil // no answer from the command; what it asked for may still be on its way
		}
		cancel()
		res <- Launched{Err: err, Took: time.Since(began)}
		n, ok := l.(Nudger)
		if err != nil || !patient || !ok {
			return
		}
		t := time.NewTicker(every)
		defer t.Stop()
		// Limited too: a command that hangs must not keep the replacement from happening.
		limited := func(run func(context.Context) error) {
			c, cancel := context.WithTimeout(ctx, limit)
			defer cancel()
			_ = run(c) // for a nudge "already running" is the normal answer
		}
		for {
			run := n.Nudge
			select {
			case <-ctx.Done():
				return
			case <-quit:
				return
			case <-t.C:
			case <-relaunch:
				run = l.Start
			}
			select {
			case <-quit: // it came up just now: leave it alone
				return
			default:
				limited(run)
			}
		}
	}()
	return res, stop
}
