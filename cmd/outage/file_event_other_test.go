//go:build !(aix || android || darwin || dragonfly || freebsd || illumos || ios || linux || netbsd || openbsd || solaris || windows)

package main

// This file provides the FIFO test stub for platforms that are neither
// Unix-like nor Windows, so that the shared tests compile there.

import "testing"

func setupFIFO(t *testing.T, _ string) {
	t.Helper()
	t.Skip("FIFO setup is unsupported on this platform")
}
