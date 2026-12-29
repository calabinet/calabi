package session

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
)

type noLock struct{}

func (noLock) LockNow(context.Context) error { return nil }

func TestStatusSaysWhyPrivacyIsIncomplete(t *testing.T) {
	var pending atomic.Bool
	pending.Store(true)
	exposed := "restart"
	opts := make(chan AgentStartOptions, 1)
	m, addr := startTestManager(t, Deps{
		Locker:              noLock{},
		GammaRestartPending: pending.Load,
		Agent: &fakeStarter{onStart: func(_ context.Context, o AgentStartOptions) (AgentLink, error) {
			agent := newFakeAgentLink()
			agent.in <- JSONFrame(TypeCaptureHello, map[string]any{"privacy": "overlay", "privacy_exposed": exposed, "video_protocol": []int{1}})
			agent.in <- JSONFrame(TypeDisplays, map[string]any{"displays": []map[string]any{{"id": 1, "w": 1920, "h": 1080, "scale": 1.0, "main": true}}})
			opts <- o
			return agent, nil
		}},
	})
	if got := m.Status().PrivacyLimit; got != "restart" {
		t.Fatalf("before any session: %q", got)
	}
	run := func() AgentStartOptions {
		t.Helper()
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{"version": ProtocolVersion, "name": "t", "privacy": true, "video_protocol": []int{1}}).Encode())
		if f := readFrameTimeout(t, conn, controllerReadLimit); f.Type != TypeReady {
			t.Fatalf("expected TypeReady, got %d (%s)", f.Type, f.Payload)
		}
		return <-opts
	}
	if !run().GammaRestartPending {
		t.Fatal("the agent was not told that a restart is pending")
	}
	// Restarting is what "restart" asks for: once done, the old report no longer counts.
	pending.Store(false)
	if got := m.Status().PrivacyLimit; got != "" {
		t.Fatalf("after the restart: %q", got)
	}
}

func TestPrivacyLimitFollowsTheLastPrivacySession(t *testing.T) {
	m := NewManager(Deps{})
	r := &run{m: m, privacy: true}
	hello := func(why string) {
		r.takeCaptureHello(JSONFrame(TypeCaptureHello, map[string]any{"privacy_exposed": why}).Payload)
	}
	for _, c := range []struct{ report, want string }{{"hdr", "hdr"}, {"made up", "hdr"}, {"unsupported", "unsupported"}, {"", ""}} {
		hello(c.report)
		if got := m.Status().PrivacyLimit; got != c.want {
			t.Errorf("report %q: status %q, want %q", c.report, got, c.want)
		}
	}
	// A session without privacy says nothing about it.
	hello("hdr")
	r.privacy = false
	hello("")
	if got := m.Status().PrivacyLimit; got != "hdr" {
		t.Errorf("after a session without privacy: %q", got)
	}
}
