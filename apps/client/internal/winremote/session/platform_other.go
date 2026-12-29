//go:build !windows

package session

import (
	"context"
	"errors"
	"log/slog"
)

var errWindowsOnly = errors.New("windows remote host is only supported on Windows")

func SendSAS() error { return errWindowsOnly }

func VerifyLocalAccount(context.Context, string, string) (bool, error) {
	return false, errWindowsOnly
}

func IsRunningInSession0() bool { return false }

func GammaRestartPending() bool { return false }

func FinishRestores(string, *slog.Logger) {}

type NamedPipeAgentStarter struct {
	ExePath            string
	UseConsoleSession  bool
	ExtraArgs          []string
	SecurityDescriptor string
}

func (s *NamedPipeAgentStarter) Start(context.Context, AgentStartOptions) (AgentLink, error) {
	return nil, errWindowsOnly
}

type NamedPipeUserHelperStarter struct {
	ExePath            string
	UseConsoleSession  bool
	ExtraArgs          []string
	SecurityDescriptor string
	Command            []string
	Elevated           bool
}

func (s *NamedPipeUserHelperStarter) StartUserHelper(context.Context, UserHelperOptions) (AgentLink, error) {
	return nil, errWindowsOnly
}

type ConsoleSessionLocker struct {
	FromSession0 bool
}

func (l ConsoleSessionLocker) LockNow(context.Context) error { return errWindowsOnly }
