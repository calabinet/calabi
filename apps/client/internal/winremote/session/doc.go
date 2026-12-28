// Package session implements the Calabi native Windows remote-control host session manager.
// It runs inside the privileged Calabi Client Service (Session 0 / LocalSystem), listens on
// Mesh port 17404/TCP, negotiates unified video protocol V2 (apps/client/internal/remote/video),
// dispatches the SYSTEM capture/input host process into the active Console Session over a
// LocalSystem-only Named Pipe, and enforces watchdog locking on unexpected crashes.
package session
