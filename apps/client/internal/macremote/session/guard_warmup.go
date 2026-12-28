package session

import (
	"context"
	"sync"
	"time"
)

// preparingGuard is a guard that can be started before it is needed (macremote.Controller).
type preparingGuard interface {
	Guard
	// Prepare starts it and returns once it is connected; nothing is covered yet.
	Prepare(ctx context.Context) error
	// Prepared reports whether it is still there, waiting for Start.
	Prepared() bool
	// Release lets it go without arming it.
	Release()
}

// guardWarmup starts the guard of a hand-over while the checks are still running.
type guardWarmup struct {
	cancel context.CancelFunc
	last   chan struct{} // closed: no further attempts, the session wants the guard now
	once   sync.Once
	done   chan struct{}
	// Written before done is closed.
	guard preparingGuard
	at    time.Time
}

func (r *run) warmGuard(ctx context.Context, by time.Time) *guardWarmup {
	d := r.m.d
	ctx, cancel := context.WithDeadline(ctx, by)
	w := &guardWarmup{cancel: cancel, last: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(w.done)
		for {
			// A new one for each attempt: a guard that left has left its end in its events.
			g, ok := d.NewGuard(time.Until(by)).(preparingGuard)
			if !ok {
				return
			}
			err := g.Prepare(ctx)
			if err == nil {
				w.guard, w.at = g, time.Now()
				return
			}
			d.Logger.Info("mac remote control: the guard is not up yet after the login; trying again", "err", err)
			select {
			case <-ctx.Done():
				return
			case <-w.last:
				return
			case <-time.After(time.Second):
			}
		}
	}()
	return w
}

// take returns the waiting guard and how long it has been waiting, letting an attempt that is
// under way finish. nil means the session starts one itself.
func (w *guardWarmup) take(ctx context.Context) (Guard, time.Duration) {
	if w == nil {
		return nil, 0
	}
	called := time.Now()
	w.once.Do(func() { close(w.last) })
	select {
	case <-w.done:
	case <-ctx.Done():
		w.drop()
		return nil, 0
	}
	g := w.guard
	if g == nil || !g.Prepared() {
		return nil, 0
	}
	w.guard = nil
	return g, max(0, called.Sub(w.at))
}

// drop ends the warm-up and lets go of a guard nobody took.
func (w *guardWarmup) drop() {
	w.cancel()
	<-w.done
	if w.guard != nil {
		w.guard.Release()
		w.guard = nil
	}
}
