package session

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"
)

type pipeHelper struct{ far chan net.Conn }

func (p pipeHelper) StartUserHelper(context.Context, UserHelperOptions) (AgentLink, error) {
	near, far := net.Pipe()
	p.far <- far
	return NewStreamAgentLink(near, nil), nil
}

func TestFocusWatchRelaysAnswer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	helper := pipeHelper{far: make(chan net.Conn, 1)}
	w := startFocusWatch(ctx, helper, slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.tap()

	var conn net.Conn
	select {
	case conn = <-helper.far:
	case <-time.After(5 * time.Second):
		t.Fatal("helper was not started")
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	f, err := ReadFrame(conn, func(byte) int { return 256 })
	if err != nil {
		t.Fatal(err)
	}
	var probe FocusProbe
	if f.Type != TypeFocus || json.Unmarshal(f.Payload, &probe) != nil || probe.Seq != 1 {
		t.Fatalf("probe = %d %s", f.Type, f.Payload)
	}
	if _, err := conn.Write(JSONFrame(TypeFocus, FocusState{Editing: true, TapSeq: probe.Seq}).Encode()); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-w.answers:
		var state FocusState
		if json.Unmarshal(got.Payload, &state) != nil || !state.Editing || state.TapSeq != 1 {
			t.Fatalf("answer = %s", got.Payload)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer relayed")
	}
}

func TestIsTap(t *testing.T) {
	release := make([]byte, 12)
	release[0] = InputButton
	if !isTap(release) {
		t.Fatal("left release is a tap")
	}
	press, right := append([]byte(nil), release...), append([]byte(nil), release...)
	press[10], right[9] = 1, 1
	if isTap(press) || isTap(right) || isTap(release[:9]) {
		t.Fatal("only a left release is a tap")
	}
}
