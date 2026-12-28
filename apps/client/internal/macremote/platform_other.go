//go:build !darwin

package macremote

import (
	"context"
	"net"
)

// GuardLabel is the on-demand LaunchAgent that runs the guard (macOS only).
const GuardLabel = "net.calabi.remote-guard"

// ConsoleUID is macOS only.
func ConsoleUID() (int, error) { return 0, ErrUnsupported }

type unsupported struct{}

func (unsupported) Start(context.Context) error { return ErrUnsupported }
func (unsupported) LockNow() error              { return ErrUnsupported }
func (unsupported) Preflight() error            { return ErrUnsupported }
func (unsupported) Check(net.Conn) error        { return ErrUnsupported }

// NewLauncher is macOS only.
func NewLauncher(string) Launcher { return unsupported{} }

// NewLocker is macOS only.
func NewLocker() Locker { return unsupported{} }

// NewPeerChecker is macOS only.
func NewPeerChecker(string, func() (int, error)) PeerChecker { return unsupported{} }

// NewListen is macOS only.
func NewListen(string, func() (int, error)) func() (net.Listener, error) {
	return func() (net.Listener, error) { return nil, ErrUnsupported }
}

// NewPeerCheckerWith is macOS only.
func NewPeerCheckerWith(string, func() (int, error), PIDVerifier) PeerChecker { return unsupported{} }

// VerifierForDaemon is macOS only.
func VerifierForDaemon() (PIDVerifier, VerifierMode) { return nil, ModePathOnly }
