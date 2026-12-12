//go:build !(aix || android || darwin || dragonfly || freebsd || illumos || ios || linux || netbsd || openbsd || solaris || windows)

package main

// This file marks platforms that are neither Unix-like nor Windows (plan9, js,
// wasip1, ...) as unsupported. They build, but every invocation other than the
// meta-information options exits 2 (SPEC §2, §9, §11.2 Q-6).

// platformSupported reports whether outage runs on this platform (SPEC §2).
const platformSupported = false
