package session

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJournalKeepsLinesAndRotates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.log")
	log := Journal(slog.New(slog.NewTextHandler(io.Discard, nil)), path)
	log.Info("winremote: session ended", "reason", "controller closed session", "lock", lockFailed)
	got, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(got), "lock=unconfirmed") {
		t.Fatalf("journal = %q, %v", got, err)
	}
	if err := os.WriteFile(path, make([]byte, journalLimit), 0o600); err != nil {
		t.Fatal(err)
	}
	log.Info("next")
	if info, err := os.Stat(path); err != nil || info.Size() >= journalLimit {
		t.Fatalf("not started again: %v %v", info, err)
	}
	if _, err := os.Stat(path + ".old"); err != nil {
		t.Fatal(err)
	}
}
