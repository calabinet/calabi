package macremote

import (
	"fmt"
	"strings"
)

// ParseScreenLockStatus reads the output of `sysadminctl -screenLock status` and returns nil
// only when the screen locks immediately after display sleep. Ending the session by putting
// the display to sleep is a lock only in that case.
func ParseScreenLockStatus(output string) error {
	text := strings.ToLower(output)
	switch {
	case strings.Contains(text, "delay is immediate"):
		return nil
	case strings.Contains(text, "screenlock is off"), strings.Contains(text, "is off"):
		return fmt.Errorf("the screen does not lock after sleep; set \"Require password after screen saver begins or display is turned off\" to immediately")
	case strings.Contains(text, "delay is"):
		return fmt.Errorf("the screen locks only after a delay; set the password requirement to immediately")
	default:
		return fmt.Errorf("could not read the screen lock setting: %q", strings.TrimSpace(output))
	}
}
