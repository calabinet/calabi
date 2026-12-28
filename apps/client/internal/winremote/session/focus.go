package session

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"
)

// A phone opens its keyboard when the person taps a text field, and only the computer knows
// whether a tap landed in one. A helper running as the signed-in person asks UI Automation after
// each tap; it is started only for a controller that asked (hello "focus").

// focusWatch relays taps to the focus helper and its answers back.
type focusWatch struct {
	taps    chan uint32
	answers chan Frame
	seq     uint32
}

// FocusProbe is what the daemon asks the helper, and FocusState what it answers. Both travel as
// TypeFocus.
type FocusProbe struct {
	Seq uint32 `json:"seq"`
}

// FocusState tells the controller whether the tap with TapSeq landed in a text field.
type FocusState struct {
	Editing bool   `json:"editing"`
	TapSeq  uint32 `json:"tap_seq"`
}

func startFocusWatch(ctx context.Context, starter UserHelperStarter, log *slog.Logger) *focusWatch {
	w := &focusWatch{taps: make(chan uint32, 1), answers: make(chan Frame, 4)}
	go w.run(ctx, starter, log)
	return w
}

// tap records one click; only the newest one still waiting is asked about.
func (w *focusWatch) tap() {
	w.seq++
	select {
	case <-w.taps:
	default:
	}
	select {
	case w.taps <- w.seq:
	default:
	}
}

func (w *focusWatch) run(ctx context.Context, starter UserHelperStarter, log *slog.Logger) {
	var link AgentLink
	drop := func() {
		if link != nil {
			_ = link.Close()
			link = nil
		}
	}
	defer drop()
	for {
		var frames <-chan Frame
		if link != nil {
			frames = link.Frames()
		}
		select {
		case <-ctx.Done():
			return
		case seq := <-w.taps:
			// A helper left over from another console session must not answer for this one.
			if bound, ok := link.(interface{ consoleUnlocked() bool }); ok && !bound.consoleUnlocked() {
				drop()
			}
			if link == nil {
				startCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
				started, err := starter.StartUserHelper(startCtx, UserHelperOptions{})
				cancel()
				if err != nil {
					log.Debug("winremote: focus helper unavailable", "err", err)
					continue
				}
				link = started
			}
			if err := link.Send(JSONFrame(TypeFocus, FocusProbe{Seq: seq})); err != nil {
				drop()
			}
		case f, ok := <-frames:
			if !ok {
				drop()
				continue
			}
			var state FocusState
			if f.Type != TypeFocus || json.Unmarshal(f.Payload, &state) != nil {
				continue
			}
			select {
			case w.answers <- JSONFrame(TypeFocus, state):
			default:
			}
		}
	}
}

// isTap reports the release of the main button, which is where a tap ends.
func isTap(input []byte) bool {
	return len(input) == 12 && input[0] == InputButton && input[9] == 0 && input[10] == 0
}
