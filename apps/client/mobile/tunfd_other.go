//go:build !android && !ios

package mobile

import (
	"errors"

	"golang.zx2c4.com/wireguard/tun"
)

// tunFromFD has no implementation on desktop OSes: desktop never runs the
// mobile TUN path except in unit tests that override openTUN.
func tunFromFD(int) (tun.Device, error) {
	return nil, errors.New("mobile: opening a tun descriptor is not implemented on this platform")
}
