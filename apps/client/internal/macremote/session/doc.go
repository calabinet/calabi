// Package session runs one unattended remote-control session of a Mac: it admits a controller
// that is one of the owner's own devices, starts the guard and then the capture process, relays
// a whitelist of frames between them, and ends everything the same way no matter why it ended
// (lock first, then uncover). Design:.
package session
