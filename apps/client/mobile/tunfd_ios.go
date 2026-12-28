//go:build ios

package mobile

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/tun"
)

// tunFromFD wraps the utun descriptor owned by iOS's NEPacketTunnelProvider.
//
// We dup the descriptor first so closing the tun.Device on disconnect closes
// only our copy and never tears down NEPacketTunnelFlow's own file handle.
// MTU is passed as 0 because the PacketTunnel sandbox rejects SIOCSIFMTU with
// EPERM; NEPacketTunnelNetworkSettings.mtu configures the interface MTU.
func tunFromFD(fd int) (tun.Device, error) {
	if fd < 0 {
		return nil, fmt.Errorf("mobile: invalid iOS tun descriptor %d", fd)
	}
	dupFD, err := unix.Dup(fd)
	if err != nil {
		return nil, fmt.Errorf("mobile: dup iOS tun descriptor %d: %w", fd, err)
	}
	if err := unix.SetNonblock(dupFD, true); err != nil {
		_ = unix.Close(dupFD)
		return nil, fmt.Errorf("mobile: set nonblock on iOS tun descriptor %d: %w", dupFD, err)
	}
	// CreateTUNFromFile closes file on error, so dupFD is never leaked.
	return tun.CreateTUNFromFile(os.NewFile(uintptr(dupFD), "/dev/tun"), 0)
}
