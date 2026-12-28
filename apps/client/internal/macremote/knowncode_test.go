package macremote

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	hashA = "00112233445566778899aabbccddeeff00112233"
	hashB = "ffeeddccbbaa99887766554433221100ffeeddcc"
	good  = csValid | csRuntime
)

type codesignStub struct {
	calls []string
	fail  bool
	hash  string // printed for a file
}

func (c *codesignStub) run(_ context.Context, _ string, args ...string) ([]byte, error) {
	c.calls = append(c.calls, strings.Join(args, " "))
	if args[0] == "-d" {
		return []byte("Identifier=net.calabi.remote-agent\nCDHash=" + c.hash + "\nTeamIdentifier=X\n"), nil
	}
	if c.fail {
		return []byte("not satisfied"), errors.New("exit status 3")
	}
	return nil, nil
}

func newKnown() (*KnownCode, *codesignStub, *time.Time) {
	c, now := &codesignStub{hash: hashA}, time.Unix(1_700_000_000, 0)
	return &KnownCode{Full: SignatureVerifier{Requirement: "req", Run: c.run}, Now: func() time.Time { return now },
		Logger: slog.New(slog.DiscardHandler)}, c, &now
}

func reads(codes ...PeerCode) func() (PeerCode, error) {
	i := 0
	return func() (PeerCode, error) {
		c := codes[min(i, len(codes)-1)]
		i++
		if c.CDHash == "gone" {
			return PeerCode{}, errors.New("no such process")
		}
		return c, nil
	}
}

// A new process of the same program (after a logout every process is new) is known by its hash.
func TestTheSameProgramIsKnownInItsNextProcess(t *testing.T) {
	k, c, _ := newKnown()
	if known, err := k.VerifyPeer(10, reads(PeerCode{hashA, good})); known || err != nil || len(c.calls) != 1 {
		t.Fatalf("first: known %v, %v, codesign %v", known, err, c.calls)
	}
	if known, err := k.VerifyPeer(99, reads(PeerCode{hashA, good})); !known || err != nil || len(c.calls) != 1 {
		t.Fatalf("second: known %v, %v, codesign %v", known, err, c.calls)
	}
}

// Whatever is not exactly the known program in good standing gets the full check, and its answer.
func TestAnythingElseGetsTheFullCheck(t *testing.T) {
	for name, code := range map[string]PeerCode{
		"another program":     {hashB, good},
		"no longer valid":     {hashA, csRuntime},
		"no hardened runtime": {hashA, csValid},
		"was debugged":        {hashA, good | csDebugged},
		"lets a debugger in":  {hashA, good | csGetTaskAllow},
		"no hash":             {"", good},
		"cannot be read":      {"gone", 0},
	} {
		for _, fail := range []bool{false, true} {
			k, c, _ := newKnown()
			k.remember(hashA)
			c.fail = fail
			known, err := k.VerifyPeer(10, reads(code))
			if known || len(c.calls) != 1 || (err != nil) != fail {
				t.Errorf("%s, codesign fails %v: known %v, %v, codesign %v", name, fail, known, err, c.calls)
			}
		}
	}
}

func TestOnlyWhatPassedInFullIsRemembered(t *testing.T) {
	for name, tc := range map[string]struct {
		fail    bool
		reads   []PeerCode
		refused bool
	}{
		"refused by codesign":      {true, []PeerCode{{hashB, good}}, true},
		"went away meanwhile":      {false, []PeerCode{{hashB, good}, {"gone", 0}}, true},
		"other code meanwhile":     {false, []PeerCode{{hashA, good}, {hashB, good}}, true},
		"was debugged meanwhile":   {false, []PeerCode{{hashB, good}, {hashB, good | csDebugged}}, false},
		"not in good standing yet": {false, []PeerCode{{hashB, csValid}, {hashB, good}}, false},
	} {
		k, c, _ := newKnown()
		c.fail = tc.fail
		if _, err := k.VerifyPeer(10, reads(tc.reads...)); (err != nil) != tc.refused {
			t.Errorf("%s: %v", name, err)
		}
		if len(k.verified) != 0 {
			t.Errorf("%s: remembered %v", name, k.verified)
		}
	}
	k, _, _ := newKnown()
	k.Full.Requirement = ""
	k.remember(hashA)
	if known, err := k.VerifyPeer(1, reads(PeerCode{hashA, good})); known || err == nil {
		t.Error("let in with nothing to check against")
	}
}

func TestAKnownHashRunsOut(t *testing.T) {
	for d, want := range map[time.Duration]bool{knownFor - time.Second: true, knownFor: false, -time.Second: false} {
		k, _, now := newKnown()
		k.remember(hashA)
		*now = now.Add(d)
		if known, _ := k.VerifyPeer(1, reads(PeerCode{hashA, good})); known != want {
			t.Errorf("after %v: known %v", d, known)
		}
	}
	// Recognizing a process by its hash does not make the hash last longer.
	k, _, now := newKnown()
	k.remember(hashA)
	*now = now.Add(knownFor / 2)
	_, _ = k.VerifyPeer(1, reads(PeerCode{hashA, good}))
	*now = now.Add(knownFor / 2)
	if known, _ := k.VerifyPeer(1, reads(PeerCode{hashA, good})); known {
		t.Error("a known hash was renewed without a full check")
	}
}

func TestCheckFileKnowsTheFirstProcess(t *testing.T) {
	k, c, now := newKnown()
	file := filepath.Join(t.TempDir(), "calabi-guard")
	if err := os.WriteFile(file, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		if checked, err := k.CheckFile(context.Background(), file); err != nil || checked != want {
			t.Fatalf("checked %v, want %v, %v", checked, want, err)
		}
	}
	check(true)
	if want := `--verify -R=(req) and cdhash H"` + hashA + `" ` + file; c.calls[1] != want {
		t.Fatalf("ran %q, want %q", c.calls[1], want)
	}
	if known, err := k.VerifyPeer(1, reads(PeerCode{hashA, good})); !known || err != nil {
		t.Fatalf("known %v, %v", known, err)
	}
	check(false)
	*now = now.Add(refreshAfter)
	check(true)
	if err := os.WriteFile(file, []byte("another"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.hash = hashB
	check(true)
	if known, _ := k.VerifyPeer(1, reads(PeerCode{hashB, good})); !known {
		t.Fatal("the updated program is not known")
	}
}

func TestAFileThatFailsIsNotKnown(t *testing.T) {
	file := filepath.Join(t.TempDir(), "calabi-guard")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, set := range map[string]func(*codesignStub){
		"refused":     func(c *codesignStub) { c.fail = true },
		"no hash":     func(c *codesignStub) { c.hash = "" },
		"not a hash":  func(c *codesignStub) { c.hash = `x" or true or cdhash H"` },
		"wrong width": func(c *codesignStub) { c.hash = hashA + "00" },
	} {
		k, c, _ := newKnown()
		set(c)
		if _, err := k.CheckFile(context.Background(), file); err == nil || len(k.verified) != 0 {
			t.Errorf("%s: %v, remembered %v", name, err, k.verified)
		}
	}
}
