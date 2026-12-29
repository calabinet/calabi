package main

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/rdpconfig"
	"golang.org/x/sys/windows/registry"
)

const (
	rdpServerKey = rdpconfig.ServerKey
	rdpPolicyKey = rdpconfig.PolicyKey
	rdpBackupKey = `SOFTWARE\Calabi\RDPGraphics`
	rdpDeny      = rdpconfig.Deny
	rdpView      = registry.WOW64_64KEY
)

var rdpGraphicsValues = [...]string{"AVCHardwareEncodePreferred", "AVC444ModePreferred", "bEnumerateHWBeforeSW"}

// Only the SCM service runs this. Check immediately on upgrade, then on
// disabled -> enabled transitions. Never restart TermService or change access.
func watchRDPGraphicsPolicies(stop <-chan struct{}) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	var applied bool
	var lastError string
	for {
		var err error
		applied, err = checkRDPGraphics(registry.LOCAL_MACHINE, applied)
		if err == nil {
			lastError = ""
		} else if err.Error() != lastError {
			lastError = err.Error()
			slog.Warn("RDP graphics policy check failed", "error", err)
		}
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
	}
}

func checkRDPGraphics(root registry.Key, applied bool) (bool, error) {
	enabled, err := rdpconfig.Enabled(root)
	if err != nil || enabled == nil || !*enabled {
		return false, err
	}
	if applied {
		return true, nil
	}
	err = applyRDPGraphics(root)
	return err == nil, err
}

func applyRDPGraphics(root registry.Key) error {
	const access = registry.QUERY_VALUE | registry.SET_VALUE | rdpView
	policy, _, err := registry.CreateKey(root, rdpPolicyKey, access)
	if err != nil {
		return err
	}
	defer policy.Close()
	backup, _, err := registry.CreateKey(root, rdpBackupKey, access)
	if err != nil {
		return err
	}
	defer backup.Close()
	var failures []error
	for _, name := range rdpGraphicsValues {
		if err := enableMissingRDPValue(policy, backup, name); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", name, err))
		}
	}
	return errors.Join(failures...)
}

// Only absent values are eligible. Journal absence before writing, then mark
// completion so a later administrative deletion survives service restarts.
func enableMissingRDPValue(policy, backup registry.Key, name string) error {
	state, _, err := backup.GetStringValue(name)
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	if state != "" && state != "absent:pending" {
		return nil
	}
	_, _, err = policy.GetValue(name, nil)
	if err == nil {
		if state == "absent:pending" {
			return backup.SetStringValue(name, "absent:interrupted")
		}
		return nil
	}
	if !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	if err := backup.SetStringValue(name, "absent:pending"); err != nil {
		return err
	}
	// Recheck after journaling in case policy refresh populated the value.
	if _, _, err := policy.GetValue(name, nil); err == nil {
		return backup.SetStringValue(name, "absent:interrupted")
	} else if !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	if err := policy.SetDWordValue(name, 1); err != nil {
		return err
	}
	return backup.SetStringValue(name, "absent:enabled")
}
