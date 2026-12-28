package mobile

import (
	"runtime"
	"runtime/debug"
)

const (
	// iosExtensionMemoryLimitMiB is the default Go soft memory limit inside an
	// iOS PacketTunnel extension, leaving headroom under iOS's ~50 MiB jetsam
	// cap for Swift/Foundation, WireGuard buffers, and transient netmap bursts.
	iosExtensionMemoryLimitMiB = 30
	// iosExtensionGCPercent keeps heap growth tighter than Go's default 100
	// inside the memory-constrained iOS extension.
	iosExtensionGCPercent = 25

	defaultLogRingSize   = 2000
	extensionLogRingSize = 500
)

// memoryBudget returns the Go runtime soft memory limit (bytes) and GOGC value
// to apply for a mobile core configuration. Zero means "leave runtime default".
func memoryBudget(goos string, cfg config) (limitBytes int64, gcPercent int) {
	if cfg.MemoryLimitMiB > 0 {
		limitBytes = int64(cfg.MemoryLimitMiB) << 20
	} else if goos == "ios" && cfg.ExtensionOnly {
		limitBytes = iosExtensionMemoryLimitMiB << 20
	}
	if goos == "ios" && cfg.ExtensionOnly {
		gcPercent = iosExtensionGCPercent
	}
	return limitBytes, gcPercent
}

func applyMemoryBudget(cfg config) {
	limitBytes, gcPercent := memoryBudget(runtime.GOOS, cfg)
	if gcPercent > 0 {
		debug.SetGCPercent(gcPercent)
	}
	if limitBytes > 0 {
		debug.SetMemoryLimit(limitBytes)
	}
}
