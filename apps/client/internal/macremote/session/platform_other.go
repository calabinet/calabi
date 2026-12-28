//go:build !darwin

package session

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/macremote"
)

// SettingsPath is macOS only.
func SettingsPath() string { return "" }

// Platform is everything the manager needs from the operating system; only macOS has it.
type Platform struct {
	NewGuard    func(helloWait time.Duration) Guard
	Capture     Capture
	Locker      macremote.Locker
	Readiness   *Readiness
	OpenPane    func(ctx context.Context, pane string) error
	Confirm     func(context.Context) (bool, error)
	Display     DisplayKeeper
	Blackout    func() (release func(), err error)
	LoginLayout func() (json.RawMessage, error)
	ConsoleUID  func() (int, error)
	Verify      func(ctx context.Context, account, password string) (bool, error)
	// The login window option, macOS only.
	ConfirmLogin      func(context.Context) (bool, error)
	DialScreenSharing func() (net.Conn, error)
	LoginWatcher      LoginWatcher
	WarmAgents        func(context.Context)
}

// NewPlatform returns an empty platform: remote control of this OS is not supported.
func NewPlatform(*slog.Logger) Platform { return Platform{} }
