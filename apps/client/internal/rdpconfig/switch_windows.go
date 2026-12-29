// Package rdpconfig reads Windows Remote Desktop settings without changing them.
package rdpconfig

import (
	"errors"

	"golang.org/x/sys/windows/registry"
)

const (
	ServerKey = `SYSTEM\CurrentControlSet\Control\Terminal Server`
	PolicyKey = `SOFTWARE\Policies\Microsoft\Windows NT\Terminal Services`
	Deny      = "fDenyTSConnections"
)

// Current reports only a known Windows setting, never a default for an unreadable value.
func Current() *bool {
	enabled, _ := Enabled(registry.LOCAL_MACHINE)
	return enabled
}

// Enabled returns nil for missing, malformed or inaccessible settings.
// This is the configured switch, not a claim about listener reachability.
func Enabled(root registry.Key) (*bool, error) {
	// A configured machine policy takes precedence over the local switch.
	for _, path := range []string{PolicyKey, ServerKey} {
		k, err := registry.OpenKey(root, path, registry.QUERY_VALUE|registry.WOW64_64KEY)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		value, typ, err := k.GetIntegerValue(Deny)
		k.Close()
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil || typ != registry.DWORD || value > 1 {
			return nil, err
		}

		enabled := value == 0
		return &enabled, nil
	}
	return nil, nil
}
