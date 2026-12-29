package session

import (
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const icmKey = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\ICM`

// GammaRestartPending reports whether the installer allowed black gamma ramps after Windows
// last started. Windows reads that setting only at boot. The installer leaves the key alone when
// the value is already there, so the key's time is when it was allowed.
func GammaRestartPending() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, icmKey, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return false
	}
	defer k.Close()
	value, _, err := k.GetIntegerValue("GdiIcmGammaRange")
	if err != nil {
		return false
	}
	info, err := k.Stat()
	return err == nil && gammaRestartPending(value, info.ModTime(), time.Now().Add(-windows.DurationSinceBoot()))
}

func gammaRestartPending(value uint64, set, boot time.Time) bool {
	return value == 256 && set.After(boot)
}
