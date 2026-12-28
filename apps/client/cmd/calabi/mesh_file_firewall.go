package main

import (
	"context"
	"fmt"
	"os"

	"github.com/calabinet/calabi/apps/client/internal/filecontrol"
	winsession "github.com/calabinet/calabi/apps/client/internal/winremote/session"
)

// Used by the elevated Windows installer/uninstaller, without starting a file
// agent or reading an account configuration. No program-path override exists.
func runMeshFileFirewall(args []string) int {
	if len(args) != 1 || (args[0] != "install" && args[0] != "remove") {
		fmt.Fprintln(os.Stderr, "usage: calabi mesh files firewall install|remove (Windows administrator only)")
		return 2
	}
	install := args[0] == "install"
	fileErr := filecontrol.InstallationFirewall(context.Background(), install)
	if install && fileErr != nil {
		fmt.Fprintln(os.Stderr, "calabi file firewall:", fileErr)
		return 1
	}
	winErr := winsession.InstallationFirewall(context.Background(), install)
	if fileErr != nil {
		fmt.Fprintln(os.Stderr, "calabi file firewall:", fileErr)
		return 1
	}
	if winErr != nil {
		fmt.Fprintln(os.Stderr, "calabi winremote firewall:", winErr)
		return 1
	}
	return 0
}
