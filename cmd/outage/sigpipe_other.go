//go:build !(aix || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris)

package main

// This file is the non-Unix counterpart of sigpipe_unix.go: these platforms
// have no SIGPIPE and keep exiting 1 with a diagnostic when stdout fails
// (SPEC §4, D-4).

// subscribeSIGPIPE does nothing: these platforms have no SIGPIPE to subscribe.
func subscribeSIGPIPE() {}

// isDownstreamDisconnect always reports false on non-Unix platforms.
func isDownstreamDisconnect(error) bool { return false }
