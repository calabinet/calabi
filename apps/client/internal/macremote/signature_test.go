package macremote

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

func TestRequirementFor(t *testing.T) {
	req, err := RequirementFor("AB12CD34EF")
	if err != nil || !strings.Contains(req, `identifier "net.calabi.remote-agent"`) || !strings.Contains(req, `"AB12CD34EF"`) {
		t.Fatalf("%q %v", req, err)
	}
	for _, bad := range []string{"", "ab12cd34ef", "AB12CD34E", "AB12CD34EFG", `AB12CD34E" or true or "`, "AB12 CD34E", "AB12CD34E\n"} {
		if _, err := RequirementFor(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestTeamIDFromCodesign(t *testing.T) {
	signed := "Executable=/Library/Application Support/Calabi/bin/calabi\nIdentifier=com.calabi.daemon\nTeamIdentifier=AB12CD34EF\n"
	if id, ok := TeamIDFromCodesign(signed); !ok || id != "AB12CD34EF" {
		t.Fatalf("%q %v", id, ok)
	}
	for _, none := range []string{"", "TeamIdentifier=not set\n", "Identifier=x\n", "TeamIdentifier=short\n", "TeamIdentifier=\n"} {
		if id, ok := TeamIDFromCodesign(none); ok {
			t.Errorf("%q gave %q", none, id)
		}
	}
}

func TestChooseVerifier(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	signed := "TeamIdentifier=AB12CD34EF\n"
	unsigned := "TeamIdentifier=not set\n"

	// a daemon with a Team ID always checks against it, whatever the environment says
	v, mode, err := ChooseVerifier(signed, env(map[string]string{DevRequirementEnv: "anything"}), nil)
	if err != nil || mode != ModeTeam || !strings.Contains(v.(SignatureVerifier).Requirement, "AB12CD34EF") {
		t.Fatalf("%v %v %v", v, mode, err)
	}
	// development build with a requirement
	v, mode, _ = ChooseVerifier(unsigned, env(map[string]string{DevRequirementEnv: `identifier "x"`}), nil)
	if mode != ModeDev || v.(SignatureVerifier).Requirement != `identifier "x"` {
		t.Fatalf("%v %v", v, mode)
	}
	// nothing to check against
	if v, mode, _ = ChooseVerifier(unsigned, env(nil), nil); v != nil || mode != ModePathOnly {
		t.Fatalf("%v %v", v, mode)
	}
	if v, mode, _ = ChooseVerifier("", env(nil), nil); v != nil || mode != ModePathOnly {
		t.Fatalf("unreadable codesign output must not invent a requirement: %v %v", v, mode)
	}
}

func TestSignatureVerifierFailuresRefuse(t *testing.T) {
	var got []string
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		got = append([]string{name}, args...)
		return nil, nil
	}
	v := SignatureVerifier{Requirement: `identifier "a"`, Run: run}
	if err := v.Verify(42); err != nil {
		t.Fatal(err)
	}
	if got[0] != "/usr/bin/codesign" || got[1] != "--verify" || got[2] != `-R=identifier "a"` || got[3] != "42" {
		t.Fatalf("command %q", got)
	}
	fail := SignatureVerifier{Requirement: "r", Run: func(context.Context, string, ...string) ([]byte, error) {
		return []byte("failed to satisfy"), errors.New("exit status 3")
	}}
	if err := fail.Verify(42); err == nil || !strings.Contains(err.Error(), "failed to satisfy") {
		t.Fatalf("a requirement that is not met must refuse: %v", err)
	}
	if (SignatureVerifier{Run: run}).Verify(42) == nil {
		t.Fatal("no requirement must refuse, not pass")
	}
	if v.Verify(0) == nil || v.Verify(-1) == nil {
		t.Fatal("no process must refuse")
	}
}

type refusingPeer struct{}

func (refusingPeer) Check(net.Conn) error { return errors.New("no") }

// Timing a check must not lose its answer.
func TestCheckPeerKeepsTheAnswer(t *testing.T) {
	if _, err := CheckPeer(refusingPeer{}, nil); err == nil {
		t.Fatal("a refused peer was accepted")
	}
	if _, err := CheckPeer(nil, nil); err != nil {
		t.Fatal(err)
	}
	ms := map[string]int64{}
	PeerTimes{Total: time.Second}.Record(ms, "guard")
	if _, ok := ms["guard_known"]; ok {
		t.Fatalf("a hash that was not looked at: %v", ms)
	}
	PeerTimes{Known: KnownHit}.Record(ms, "capture")
	PeerTimes{Known: KnownMiss}.Record(ms, "check")
	if v, ok := ms["check_known"]; !ok || v != 0 || ms["capture_known"] != 1 {
		t.Fatalf("hit and miss: %v", ms)
	}
	if _, ok := ms["guard_signature"]; ok || ms["guard_verify"] != 1000 {
		t.Fatalf("a check without a signature: %v", ms)
	}
}
