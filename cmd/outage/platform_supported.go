//go:build aix || android || darwin || dragonfly || freebsd || illumos || ios || linux || netbsd || openbsd || solaris || windows

package main

// This file marks Unix-like systems and Windows as supported platforms.

// platformSupported reports whether outage runs on this platform (SPEC §2).
const platformSupported = true
