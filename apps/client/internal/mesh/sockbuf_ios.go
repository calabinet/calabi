//go:build ios

package mesh

// iOS PacketTunnel extensions run under an ~50 MiB memory limit; cap UDP
// socket buffers at 1 MiB per direction instead of the desktop 7 MiB ladder.
var sockBufLadder = []int{1 << 20, 512 << 10, 256 << 10}
