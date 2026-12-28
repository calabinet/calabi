//go:build windows

package session

import (
	"context"
	_ "embed"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

//go:embed winremote_firewall_windows.ps1
var winRemoteFirewallScript string

// RemoteFirewall manages the installer-enrolled 17404/TCP inbound firewall rule
// for this exact executable on the calabi-mesh adapter.
func RemoteFirewall() func(context.Context, bool) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return nil
	}
	var mu sync.Mutex
	var known, active bool
	return func(ctx context.Context, open bool) error {
		mu.Lock()
		defer mu.Unlock()
		if known && active == open {
			return nil
		}
		if err := applyInstalledRemoteFirewall(ctx, open); err != nil {
			return err
		}
		known, active = true, open
		return nil
	}
}

func applyInstalledRemoteFirewall(ctx context.Context, open bool) error {
	program, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	return executeRemoteFirewall(ctx, remoteFirewallCommand(program, open))
}

// InstallationFirewall is the explicit elevated enrollment/removal entry point
// called by the Windows installer/uninstaller alongside the 17401 file-transfer rule.
func InstallationFirewall(ctx context.Context, install bool) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return fmt.Errorf("Windows remote firewall installation requires administrator privileges")
	}
	program, err := os.Executable()
	if err != nil {
		return err
	}
	action := "Remove"
	if install {
		action = "Install"
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return executeRemoteFirewall(ctx, remoteFirewallActionCommand(program, action, "off"))
}

func executeRemoteFirewall(ctx context.Context, encoded string) error {
	powershell := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(ctx, powershell, "-NoProfile", "-NonInteractive", "-EncodedCommand", encoded)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("winremote firewall: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func remoteFirewallCommand(program string, open bool) string {
	state := "off"
	if open {
		state = "on"
	}
	return remoteFirewallActionCommand(program, "Apply", state)
}

func remoteFirewallActionCommand(program, action, state string) string {
	command := "& {\n" + winRemoteFirewallScript + "\n} -Action " + action + " -State " + state + " -Program '" + strings.ReplaceAll(program, "'", "''") + "'"
	units := utf16.Encode([]rune(command))
	bytes := make([]byte, 2*len(units))
	for i, unit := range units {
		bytes[2*i], bytes[2*i+1] = byte(unit), byte(unit>>8)
	}
	return base64.StdEncoding.EncodeToString(bytes)
}
