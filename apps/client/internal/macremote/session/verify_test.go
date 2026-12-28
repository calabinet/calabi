package session

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
)

func (c *controller) helloVerify(account, password string) {
	c.send(JSONFrame(TypeHello, map[string]any{"version": ProtocolVersion, "name": "test-laptop", "verify": true}))
	c.send(JSONFrame(TypeVerify, map[string]string{"account": account, "password": password}))
}

func rejectCode(t *testing.T, f Frame) string {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(f.Payload, &v); err != nil {
		t.Fatal(err)
	}
	code, _ := v["code"].(string)
	return code
}

func TestVerifyRightPasswordStartsTheSession(t *testing.T) {
	old := badPasswordWait
	badPasswordWait = 0
	t.Cleanup(func() { badPasswordWait = old })
	e := newEnv(t)
	var asked atomic.Value
	e.m.d.Verify = func(_ context.Context, account, password string) (bool, error) {
		asked.Store(account + "|" + password)
		return account == "me" && password == "right", nil
	}
	e.run()
	e.enable()
	c := e.dial()
	c.helloVerify("me", "right")
	c.next(TypeReady)
	if asked.Load() != "me|right" {
		t.Fatalf("verifier saw %v", asked.Load())
	}
}

func TestVerifyWrongPasswordIsRefusedBeforeAnythingIsCovered(t *testing.T) {
	old := badPasswordWait
	badPasswordWait = 0
	t.Cleanup(func() { badPasswordWait = old })
	e := newEnv(t)
	e.m.d.Verify = func(context.Context, string, string) (bool, error) { return false, nil }
	e.run()
	e.enable()
	c := e.dial()
	c.helloVerify("me", "wrong")
	if code := rejectCode(t, c.next(TypeReject)); code != "login_failed" {
		t.Fatalf("code = %q, want login_failed", code)
	}
	if e.rec.index("guard-start") >= 0 || e.rec.index("capture-start") >= 0 {
		t.Fatalf("a wrong password must not cover or capture the screen: %v", e.rec.all())
	}
}

func TestVerifyDirectoryTroubleIsNotAWrongPassword(t *testing.T) {
	e := newEnv(t)
	e.m.d.Verify = func(context.Context, string, string) (bool, error) { return false, errors.New("no directory") }
	e.run()
	e.enable()
	c := e.dial()
	c.helloVerify("me", "x")
	if code := rejectCode(t, c.next(TypeReject)); code != "verify_unavailable" {
		t.Fatalf("code = %q, want verify_unavailable", code)
	}
}

func TestVerifyWithoutAVerifierIsRefused(t *testing.T) {
	e := newEnv(t)
	e.run()
	e.enable()
	c := e.dial()
	c.helloVerify("me", "x")
	if code := rejectCode(t, c.next(TypeReject)); code != "verify_unavailable" {
		t.Fatalf("code = %q", code)
	}
}

func TestVerifyStopsAfterTooManyWrongPasswords(t *testing.T) {
	old := badPasswordWait
	badPasswordWait = 0
	t.Cleanup(func() { badPasswordWait = old })
	e := newEnv(t)
	var calls atomic.Int32
	e.m.d.Verify = func(context.Context, string, string) (bool, error) { calls.Add(1); return false, nil }
	e.run()
	e.enable()
	for i := 0; i < maxBadPasswords; i++ {
		c := e.dial()
		c.helloVerify("me", "wrong")
		if code := rejectCode(t, c.next(TypeReject)); code != "login_failed" {
			t.Fatalf("try %d: code %q", i, code)
		}
		// The answer goes out just before the connection's place is free again; until then a new
		// one is told the Mac is busy.
		waitFor(t, "the refused connection to be over", func() bool { return e.m.Status().State == "listening" })
	}
	c := e.dial()
	c.helloVerify("me", "right-this-time")
	if code := rejectCode(t, c.next(TypeReject)); code != "too_many_attempts" {
		t.Fatalf("code = %q, want too_many_attempts", code)
	}
	if int(calls.Load()) != maxBadPasswords {
		t.Fatalf("the verifier was asked %d times, want %d", calls.Load(), maxBadPasswords)
	}
}

func TestHelloWithoutVerifyIsUnchanged(t *testing.T) {
	e := newEnv(t)
	e.m.d.Verify = func(context.Context, string, string) (bool, error) {
		t.Error("verifier must not run")
		return false, nil
	}
	e.startSession()
}
