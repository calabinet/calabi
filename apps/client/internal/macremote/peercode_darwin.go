package macremote

import (
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Operations of csops (XNU bsd/sys/codesign.h). Not in the public SDK: when a macOS drops or
// changes them the reads fail, and KnownCode falls back to codesign.
const (
	csOpsStatus = 0
	csOpsCDHash = 5
)

// auditToken names one process for good: it holds the process number and a version that changes
// when the number is used again or the process runs another program.
type auditToken [8]uint32

func (t *auditToken) pid() int { return int(t[5]) }

// peerToken reads the token of the process at the other end of a local socket.
func peerToken(fd int) (auditToken, error) {
	var t auditToken
	n := uint32(unsafe.Sizeof(t))
	_, _, e := unix.Syscall6(unix.SYS_GETSOCKOPT, uintptr(fd), unix.SOL_LOCAL, unix.LOCAL_PEERTOKEN,
		uintptr(unsafe.Pointer(&t)), uintptr(unsafe.Pointer(&n)), 0)
	if e != 0 {
		return auditToken{}, e
	}
	if n != uint32(unsafe.Sizeof(t)) {
		return auditToken{}, errors.New("short audit token")
	}
	return t, nil
}

// codeOf asks the kernel about the process the token names; it fails once that is gone.
func codeOf(t auditToken) (PeerCode, error) {
	var hash [20]byte
	var flags uint32
	ask := func(op uintptr, p unsafe.Pointer, size uintptr) error {
		_, _, e := unix.Syscall6(unix.SYS_CSOPS_AUDITTOKEN, uintptr(t.pid()), op, uintptr(p), size, uintptr(unsafe.Pointer(&t)), 0)
		runtime.KeepAlive(&t)
		if e != 0 {
			return fmt.Errorf("csops %d: %w", op, e)
		}
		return nil
	}
	if err := ask(csOpsCDHash, unsafe.Pointer(&hash), unsafe.Sizeof(hash)); err != nil {
		return PeerCode{}, err
	}
	// Last, so that the status covers everything read before it.
	if err := ask(csOpsStatus, unsafe.Pointer(&flags), unsafe.Sizeof(flags)); err != nil {
		return PeerCode{}, err
	}
	return PeerCode{CDHash: hex.EncodeToString(hash[:]), Flags: flags}, nil
}
