//go:build darwin

package session

import (
	"log/slog"
	"testing"
)

// The real platform must carry everything the login window option needs; a nil here made
// "enable-login" report "not available" on a real Mac while every fake-based test passed.
func TestNewPlatformHasTheLoginWindowPieces(t *testing.T) {
	p := NewPlatform(slog.Default())
	if p.ConfirmLogin == nil || p.DialScreenSharing == nil || p.LoginWatcher == nil {
		t.Fatalf("login window pieces missing: confirm=%v dial=%v watcher=%v", p.ConfirmLogin != nil, p.DialScreenSharing != nil, p.LoginWatcher != nil)
	}
}
