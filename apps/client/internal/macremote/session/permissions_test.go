package session

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestParseCheck(t *testing.T) {
	ok := `{"accessibility":true,"input_monitoring":true,"os":"27.2.1","post_event":true,"screen_recording":true}`
	p, err := ParseCheck([]byte(ok))
	if err != nil || len(p.Missing()) != 0 || p.OS != "27.2.1" {
		t.Fatalf("all granted: %+v %v", p, err)
	}
	// noise the system printed before the line is ignored
	p, err = ParseCheck([]byte("2026-12-12 warning: something\n" + ok + "\n"))
	if err != nil || len(p.Missing()) != 0 {
		t.Fatalf("noise before the result: %+v %v", p, err)
	}
	// each permission is reported on its own
	for name, js := range map[string]string{
		PermScreenRecording: `{"accessibility":true,"input_monitoring":true,"os":"15.0","post_event":true,"screen_recording":false}`,
		PermInputMonitoring: `{"accessibility":true,"input_monitoring":false,"os":"15.0","post_event":true,"screen_recording":true}`,
		PermAccessibility:   `{"accessibility":false,"input_monitoring":true,"os":"15.0","post_event":true,"screen_recording":true}`,
	} {
		p, err := ParseCheck([]byte(js))
		if err != nil || len(p.Missing()) != 1 || p.Missing()[0] != name {
			t.Fatalf("only %s should be missing: %+v %v", name, p.Missing(), err)
		}
	}
	// injecting needs the post-event grant as well as accessibility trust
	p, _ = ParseCheck([]byte(`{"accessibility":true,"input_monitoring":true,"os":"15.0","post_event":false,"screen_recording":true}`))
	if m := p.Missing(); len(m) != 1 || m[0] != PermAccessibility {
		t.Fatalf("post-event missing must count as accessibility missing: %v", m)
	}
	// nothing granted
	p, _ = ParseCheck([]byte(`{"accessibility":false,"input_monitoring":false,"os":"15.0","post_event":false,"screen_recording":false}`))
	if len(p.Missing()) != 3 {
		t.Fatalf("expected all three missing: %v", p.Missing())
	}
	// unreadable or incomplete never counts as granted
	for _, bad := range []string{"", "not json", `{}`, `{"screen_recording":true}`} {
		p, err := ParseCheck([]byte(bad))
		if err == nil || len(p.Missing()) != 3 {
			t.Fatalf("%q must not be accepted: %+v %v", bad, p, err)
		}
	}
	if len(UnknownPermissions().Missing()) != 3 {
		t.Fatal("unknown must count as missing")
	}
}

func TestSupportedOS(t *testing.T) {
	for v, want := range map[string]bool{
		"11.7": false, "12.0": false, "12.2.1": false, "12.3": true, "12.3.1": true, "12.7.6": true,
		"13.0": true, "15.1": true, "27.2.1": true, "26": true, "": false, "abc": false, "12.x": false, "0.0": false,
	} {
		if err := SupportedOS(v); (err == nil) != want {
			t.Errorf("SupportedOS(%q) = %v, want ok=%v", v, err, want)
		}
	}
}

type fakeChecker struct {
	p        Permissions
	err      error
	requests int
	calls    int
}

func (f *fakeChecker) Check(ctx context.Context, request bool) (Permissions, error) {
	f.calls++
	if request {
		f.requests++
	}
	return f.p, f.err
}

func granted() Permissions {
	return Permissions{ScreenRecording: PermGranted, InputMonitoring: PermGranted, Accessibility: PermGranted}
}

func TestReadinessOrderAndErrors(t *testing.T) {
	asNotReady := func(err error) *NotReadyError {
		var nr *NotReadyError
		if !errors.As(err, &nr) {
			t.Fatalf("not a NotReadyError: %v", err)
		}
		return nr
	}
	chk := &fakeChecker{p: granted()}
	good := func() Readiness {
		return Readiness{OSVersion: func() (string, error) { return "15.0", nil }, ScreenLock: func() error { return nil }, Permissions: chk}
	}
	if err := good().Check(context.Background()); err != nil {
		t.Fatalf("everything fine, got %v", err)
	}
	// too old: reported first, permissions are not even asked about
	chk.calls = 0
	r := good()
	r.OSVersion = func() (string, error) { return "11.6", nil }
	if nr := asNotReady(r.Check(context.Background())); nr.Code != "unsupported-os" || chk.calls != 0 {
		t.Fatalf("%+v calls=%d", nr, chk.calls)
	}
	// screen lock before permissions
	r = good()
	r.ScreenLock = func() error { return errors.New("not immediate") }
	if nr := asNotReady(r.Check(context.Background())); nr.Code != "screen-lock" || chk.calls != 0 {
		t.Fatalf("%+v", nr)
	}
	// missing permissions are listed
	chk.p = Permissions{ScreenRecording: PermMissing, InputMonitoring: PermGranted, Accessibility: PermMissing}
	nr := asNotReady(good().Check(context.Background()))
	if nr.Code != "permissions" || strings.Join(nr.Missing, ",") != "screen-recording,accessibility" {
		t.Fatalf("%+v", nr)
	}
	// nobody logged in: not a pass
	chk.p, chk.err = UnknownPermissions(), errNoConsoleUser
	if nr := asNotReady(good().Check(context.Background())); nr.Code != "no-console-user" {
		t.Fatalf("%+v", nr)
	}
	// a failing check is not a pass either
	chk.err = errors.New("exec failed")
	if nr := asNotReady(good().Check(context.Background())); nr.Code != "permissions" {
		t.Fatalf("%+v", nr)
	}
	// plain checks never ask the system for anything
	if chk.requests != 0 {
		t.Fatal("a readiness check must not trigger permission prompts")
	}
}

func TestSettingsURLs(t *testing.T) {
	for _, pane := range []string{PermScreenRecording, PermInputMonitoring, PermAccessibility} {
		if !strings.HasPrefix(SettingsURL(pane), "x-apple.systempreferences:") {
			t.Errorf("no deep link for %s", pane)
		}
	}
	if SettingsURL("camera") != "" || SettingsURL("") != "" {
		t.Fatal("unknown panes must not resolve")
	}
}

func TestSessionRejectedWithMissingPermissions(t *testing.T) {
	e := newEnv(t)
	chk := &fakeChecker{p: granted()}
	e.m.d.Readiness = nil
	e.pre = nil
	e.run()
	e.enable()
	chk.p = Permissions{ScreenRecording: PermMissing, InputMonitoring: PermGranted, Accessibility: PermGranted}
	r := Readiness{Permissions: chk}
	e.pre = func() error { return r.Check(context.Background()) }
	c := e.dial()
	c.hello()
	var got struct {
		Reason  string   `json:"reason"`
		Code    string   `json:"code"`
		Missing []string `json:"missing"`
	}
	timeout := 0
	for {
		f, ok := <-c.in
		if !ok {
			break
		}
		if f.Type == TypeReject {
			_ = json.Unmarshal(f.Payload, &got)
		}
		timeout++
		if timeout > 100 {
			t.Fatal("no end")
		}
	}
	if got.Code != "permissions" || len(got.Missing) != 1 || got.Missing[0] != PermScreenRecording {
		t.Fatalf("reject frame %+v", got)
	}
	if e.rec.count("guard-start") != 0 {
		t.Fatal("the guard started although a permission is missing")
	}
}

func TestStatusShowsPermissionsAndSupport(t *testing.T) {
	e := newEnv(t)
	chk := &fakeChecker{p: granted()}
	e.m.d.Permissions = chk
	e.m.d.OSVersion = func() (string, error) { return "11.0", nil }
	if st := e.m.Status(); st.Supported || !strings.Contains(st.UnsupportedReason, "12.3") {
		t.Fatalf("an old macOS must show as unsupported: %+v", st)
	}
	e.m.d.OSVersion = func() (string, error) { return "27.2.1", nil }
	if st := e.m.Status(); !st.Supported || st.Permissions != nil {
		t.Fatalf("before any check there is no permission info: %+v", st)
	}
	p, err := e.m.CheckPermissions(context.Background(), true)
	if err != nil || len(p.Missing()) != 0 || chk.requests != 1 {
		t.Fatalf("%+v %v requests=%d", p, err, chk.requests)
	}
	if st := e.m.Status(); st.Permissions == nil || st.Permissions.ScreenRecording != PermGranted {
		t.Fatalf("the last check is not in the status: %+v", st)
	}
	e.m.d.Permissions = nil
	if _, err := e.m.CheckPermissions(context.Background(), false); err == nil {
		t.Fatal("no checker must be an error, not a pass")
	}
}

func TestEnableRefusedWhenPermissionsMissing(t *testing.T) {
	e := newEnv(t)
	e.run()
	r := Readiness{Permissions: &fakeChecker{p: Permissions{ScreenRecording: PermMissing, InputMonitoring: PermGranted, Accessibility: PermGranted}}}
	e.pre = func() error { return r.Check(context.Background()) }
	err := e.m.Enable(context.Background())
	if err == nil || !strings.Contains(err.Error(), "screen-recording") {
		t.Fatalf("enable must name the missing permission: %v", err)
	}
	if e.store.Load().Enabled {
		t.Fatal("remote control was switched on without permissions")
	}
}

func TestOpenSettings(t *testing.T) {
	e := newEnv(t)
	var opened string
	e.m.d.OpenPane = func(ctx context.Context, pane string) error { opened = pane; return nil }
	if err := e.m.OpenSettings(context.Background(), PermScreenRecording); err != nil || opened != PermScreenRecording {
		t.Fatalf("%v %q", err, opened)
	}
	if err := e.m.OpenSettings(context.Background(), "camera"); err == nil {
		t.Fatal("an unknown pane was opened")
	}
	e.m.d.OpenPane = nil
	if err := e.m.OpenSettings(context.Background(), PermAccessibility); err == nil {
		t.Fatal("no opener must be an error")
	}
}
