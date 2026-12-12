//go:build !(aix || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris)

package main

// This file pins the exit status of a closed stdout where downstream
// disconnects are not recognized (SPEC §4, D-4).

// closedStdoutExitCode is the exit status of a run whose stdout reader is gone.
const closedStdoutExitCode = 1
