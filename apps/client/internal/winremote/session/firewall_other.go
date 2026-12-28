//go:build !windows

package session

import (
	"context"
	"errors"
)

// RemoteFirewall returns nil on non-Windows platforms.
func RemoteFirewall() func(context.Context, bool) error { return nil }

// InstallationFirewall is only supported on Windows.
func InstallationFirewall(context.Context, bool) error {
	return errors.New("Windows remote firewall installation is only supported on Windows")
}
