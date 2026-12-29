package session

import (
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

// restoresPending reports whether a session left the physical screens black, or at another
// resolution or scale, without being able to put them back.
func restoresPending(dir string) bool {
	for _, name := range []string{"remote-gamma-restore.bin", "remote-mode-restore.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

// FinishRestores starts the process that puts the screens back once they are there. An update or
// a restart ends the one the session started.
func FinishRestores(exe string, logger *slog.Logger) {
	base := os.Getenv("ProgramData")
	if base == "" {
		base = `C:\ProgramData`
	}
	if !restoresPending(filepath.Join(base, "Calabi")) {
		return
	}
	// At boot the console can still be on its way.
	var err error
	for i := 0; i < 6; i++ {
		var process windows.Handle
		if process, err = spawnInActiveConsoleSession(exe, []string{"--finish-restore"}); err == nil {
			_ = windows.CloseHandle(process)
			logger.Info("winremote: putting back the screens an earlier session changed")
			return
		}
		time.Sleep(5 * time.Second)
	}
	logger.Warn("winremote: cannot put the screens back now", "err", err)
}
