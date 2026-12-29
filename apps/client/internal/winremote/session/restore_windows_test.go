package session

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRestoresPending(t *testing.T) {
	for _, name := range []string{"remote-gamma-restore.bin", "remote-mode-restore.json"} {
		dir := t.TempDir()
		if restoresPending(dir) {
			t.Fatal("nothing was left behind")
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if !restoresPending(dir) {
			t.Fatalf("%s not seen", name)
		}
	}
}
