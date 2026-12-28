package macremote

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
)

// Status bits the kernel keeps for a running process (XNU bsd/sys/codesign.h).
const (
	csValid        = 0x00000001 // cleared when a page no longer matches the signature
	csGetTaskAllow = 0x00000004 // lets a debugger in
	csRuntime      = 0x00010000 // hardened runtime
	csDebugged     = 0x10000000 // is or was debugged, so its memory may have been changed
)

// PeerCode is what the kernel says about the code of one running process.
type PeerCode struct {
	CDHash string // hex; a hash over the signed content of the program, the same at every launch
	Flags  uint32
}

func (c PeerCode) problem() string {
	switch {
	case len(c.CDHash) != 40:
		return "no code hash"
	case c.Flags&csValid == 0:
		return "signature no longer valid"
	case c.Flags&csRuntime == 0:
		return "no hardened runtime"
	case c.Flags&(csDebugged|csGetTaskAllow) != 0:
		return "open to a debugger"
	}
	return ""
}

const (
	knownFor     = 24 * time.Hour // after this the full check decides again
	refreshAfter = 12 * time.Hour // when CheckFile looks at an unchanged file again
)

// KnownCode checks a running process in full with codesign, and remembers the code hash of what
// passed. The next process with the same hash is recognized by asking the kernel only: right
// after a login codesign has taken 7 to 9 s (real Mac, 2026-12-26).
//
// Only a full check adds a hash. The hashes are kept in this process's memory alone. Anything
// that cannot be read, or is not exactly as expected, goes to the full check.
type KnownCode struct {
	Full   SignatureVerifier
	Logger *slog.Logger     // default: slog.Default()
	Now    func() time.Time // tests

	mu       sync.Mutex
	verified map[string]time.Time // code hash -> when the full check passed
	files    map[string]checkedFile
}

type checkedFile struct {
	hash    string
	size    int64
	changed time.Time
}

func (k *KnownCode) now() time.Time {
	if k.Now != nil {
		return k.Now()
	}
	return time.Now()
}

func (k *KnownCode) log() *slog.Logger {
	if k.Logger != nil {
		return k.Logger
	}
	return slog.Default()
}

// age is how long ago a hash passed the full check. The wall clock counts, because the other one
// stands still while a Mac sleeps; a clock set back makes the hash unknown.
func (k *KnownCode) age(hash string) (time.Duration, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	at, ok := k.verified[hash]
	if !ok {
		return 0, false
	}
	d := k.now().Round(0).Sub(at)
	if d < 0 || d >= knownFor {
		delete(k.verified, hash)
		return 0, false
	}
	return d, true
}

func (k *KnownCode) remember(hash string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.verified == nil {
		k.verified = make(map[string]time.Time)
	}
	now := k.now().Round(0)
	for h, at := range k.verified {
		if d := now.Sub(at); d < 0 || d >= knownFor {
			delete(k.verified, h)
		}
	}
	k.verified[hash] = now
}

// Verify implements PIDVerifier with the full check.
func (k *KnownCode) Verify(pid int) error { return k.Full.Verify(pid) }

// VerifyPeer checks the process pid. read asks the kernel about exactly the process that is
// connected, not about whatever has its number now. known says that the hash was enough.
func (k *KnownCode) VerifyPeer(pid int, read func() (PeerCode, error)) (known bool, err error) {
	if k.Full.Requirement == "" {
		return false, errors.New("no code requirement to verify against")
	}
	before, readErr := read()
	why := ""
	if readErr != nil {
		why = "cannot read it: " + readErr.Error()
	} else if why = before.problem(); why == "" {
		if _, ok := k.age(before.CDHash); ok {
			return true, nil
		}
		why = "not checked in full yet"
	}
	k.log().Info("mac remote control: agent code checked in full", "why", why)
	if err := k.Full.Verify(pid); err != nil {
		return false, err
	}
	if readErr != nil || before.problem() != "" {
		return false, nil
	}
	// codesign was told a number. Still the same process, running the same code: then it is this
	// code that passed.
	after, err := read()
	if err != nil {
		return false, fmt.Errorf("process %d went away during its check: %w", pid, err)
	}
	if after.CDHash != before.CDHash {
		return false, fmt.Errorf("process %d changed its code during its check", pid)
	}
	if after.problem() == "" {
		k.remember(after.CDHash)
	}
	return false, nil
}

// CheckFile gives an agent's file the full check ahead of time and remembers its hash, so that
// even the first process after a start of this daemon is known. It returns at once when the file
// was looked at recently and is the same.
func (k *KnownCode) CheckFile(ctx context.Context, path string) (checked bool, err error) {
	if k.Full.Requirement == "" {
		return false, errors.New("no code requirement to verify against")
	}
	st, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	k.mu.Lock()
	last, seen := k.files[path]
	k.mu.Unlock()
	if seen && last.size == st.Size() && last.changed.Equal(st.ModTime()) {
		if d, ok := k.age(last.hash); ok && d < refreshAfter {
			return false, nil
		}
	}
	run := k.Full.Run
	if run == nil {
		run = execRunner
	}
	out, err := run(ctx, "/usr/bin/codesign", "-d", "--verbose=4", path)
	if err != nil {
		return true, fmt.Errorf("reading the code hash: %w: %s", err, strings.TrimSpace(string(out)))
	}
	hash, ok := cdHashFromCodesign(string(out))
	if !ok {
		return true, errors.New("codesign gave no code hash")
	}
	// The hash is part of what is required: a file swapped between the two commands fails.
	req := "(" + k.Full.Requirement + `) and cdhash H"` + hash + `"`
	if out, err := run(ctx, "/usr/bin/codesign", "--verify", "-R="+req, path); err != nil {
		return true, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	k.remember(hash)
	k.mu.Lock()
	if k.files == nil {
		k.files = make(map[string]checkedFile)
	}
	k.files[path] = checkedFile{hash: hash, size: st.Size(), changed: st.ModTime()}
	k.mu.Unlock()
	return true, nil
}

// cdHashFromCodesign finds the code hash in `codesign -d --verbose=4` output.
func cdHashFromCodesign(output string) (string, bool) {
	for _, line := range strings.Split(output, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "CDHash="); ok {
			b, err := hex.DecodeString(v)
			return strings.ToLower(v), err == nil && len(b) == 20
		}
	}
	return "", false
}
