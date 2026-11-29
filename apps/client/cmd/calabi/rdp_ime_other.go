//go:build !windows

package main

import "context"

func currentRDPIMEDiagnostics() any { return nil }

func runRDPIMEAgent(_ []string) int { return 1 }

func startWindowsRDPIMESupervisor(_ context.Context) <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}
