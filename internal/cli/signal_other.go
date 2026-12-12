//go:build !(aix || android || darwin || dragonfly || freebsd || illumos || ios || linux || netbsd || openbsd || solaris || windows)

package cli

// This file keeps Unix-only signal values unavailable on platforms that are
// neither Unix-like nor Windows (plan9, js, wasip1, ...) while allowing the
// portable CLI parser to build there (SPEC §2, §11.2 Q-6).

import "os"

func signalSupported() bool {
	return false
}

func resolveSignal(string) (os.Signal, bool) {
	return nil, false
}
