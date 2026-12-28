package meshproto

// MacRemoteService and MacRemotePort name the Calabi-owned remote control agent
// on macOS. WinRemoteService and WinRemotePort name the Calabi-owned native
// remote control agent on Windows.
const (
	MacRemoteService        = "mac-remote"
	MacRemotePort    uint16 = 17403
	WinRemoteService        = "win-remote"
	WinRemotePort    uint16 = 17404
)

// RemoteLoginService defines the platform's built-in remote login service.
// Alternate ports are recognized through confirmed declarations of this service,
// except on macOS where the agent listens on the fixed MacRemotePort only.
func RemoteLoginService(os string) (name string, port uint16) {
	switch os {
	case "linux":
		return "ssh", 22
	case "windows":
		return "rdp", 3389
	case "darwin":
		return MacRemoteService, MacRemotePort
	default:
		return "", 0
	}
}
