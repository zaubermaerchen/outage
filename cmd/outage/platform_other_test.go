//go:build !(aix || android || darwin || dragonfly || freebsd || illumos || ios || linux || netbsd || openbsd || solaris || windows)

package main

// This file pins the behavior on platforms that are neither Unix-like nor
// Windows: meta-information options work, everything else is a pre-start error
// (SPEC §2, §9, §11.2 Q-6). It is only compile-checked by cross builds here.

import (
	"strings"
	"testing"
)

func TestUnsupportedPlatformRejectsEveryOtherInvocation(t *testing.T) {
	for _, args := range [][]string{nil, {"duration:1h"}, {"no-such-condition"}, {"--events-fd", "3", "duration:1h"}} {
		input := &eventsTrackingReader{}
		var stdout, stderr strings.Builder
		if code := run(args, input, &stdout, &stderr); code != exitArgError {
			t.Errorf("run(%q) = %d, want %d", args, code, exitArgError)
		}
		if input.readCalled || stdout.Len() != 0 {
			t.Errorf("run(%q) read stdin or wrote stdout", args)
		}
		if !strings.Contains(stderr.String(), "not supported on this platform") {
			t.Errorf("run(%q) diagnostic = %q", args, stderr.String())
		}
	}
}

func TestUnsupportedPlatformKeepsMetaInformationOptions(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"-h"}, {"--version"}, {"--describe"}} {
		var stdout, stderr strings.Builder
		if code := run(args, strings.NewReader(""), &stdout, &stderr); code != exitOK {
			t.Errorf("run(%q) = %d, want %d; stderr = %q", args, code, exitOK, stderr.String())
		}
		if stdout.Len() == 0 {
			t.Errorf("run(%q) wrote no output", args)
		}
	}
}
