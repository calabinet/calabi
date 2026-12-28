// Package macremote controls the macOS remote-control guard: the small user-session
// process that blacks out the physical screen and blocks local input while a remote
// session is active. The daemon (root) launches it, talks to it over a local socket
// and locks the screen the moment it disappears.
//
// Design and rules:. Nothing in this package
// touches the network or session authorisation; that arrives with-5.
package macremote
