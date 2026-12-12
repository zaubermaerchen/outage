//go:build aix || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris

package main

// This file exercises the production main boundary with a closed, full, and
// blocking stderr on exit-2 and exit-1 paths (SPEC §9, §10.2; shared spec C3,
// C6, G3). Children are re-executions of the test binary.

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

// fullBlockingPipe returns a pipe write end whose buffer is full and which is
// back in blocking mode, so the next write blocks until a reader drains it. The
// read end stays open and unread.
func fullBlockingPipe(t *testing.T) *os.File {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = reader.Close()
		_ = writer.Close()
	})
	fd := int(writer.Fd()) // Fd switches the descriptor to blocking mode.
	if err := unix.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 4096)
	for {
		if _, err := unix.Write(fd, chunk); err != nil {
			if err == unix.EAGAIN {
				break
			}
			t.Fatal(err)
		}
	}
	if err := unix.SetNonblock(fd, false); err != nil {
		t.Fatal(err)
	}
	return writer
}

// regularFile returns a regular file under t.TempDir() opened for writing.
func regularFile(t *testing.T) *os.File {
	t.Helper()
	return stderrFile(t)
}

func TestPreStartErrorsExitTwoWithUnavailableStderr(t *testing.T) {
	stderrs := []struct {
		name string
		new  func(*testing.T) *os.File
	}{
		{"closed reader", closedPipeWriter},
		{"full blocking pipe", fullBlockingPipe},
	}
	cases := []struct {
		name  string
		args  string
		extra bool
	}{
		{"argument error", "no-such-condition", false},
		{"describe with extra argument", "--describe extra", false},
		// A regular file as inherited descriptor 3 fails validation without
		// assuming that any descriptor number is unopened.
		{"events-fd validation", "--events-fd 3 duration:1h", true},
		{"events-fd above maximum", "--events-fd 2147483648 duration:1h", false},
	}
	for _, stderr := range stderrs {
		for _, tt := range cases {
			t.Run(stderr.name+"/"+tt.name, func(t *testing.T) {
				stdout := stderrFile(t)
				var extra []*os.File
				if tt.extra {
					extra = append(extra, regularFile(t))
				}
				status := runDownstreamHelper(t, tt.args, "payload\n", stdout, stderr.new(t), extra...)
				assertExit(t, status, 2)
				assertEmptyFile(t, stdout)
			})
		}
	}
}

func TestRuntimeWriteErrorExitsOneWithFullStderr(t *testing.T) {
	full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Skipf("/dev/full unavailable: %v", err)
	}
	t.Cleanup(func() { _ = full.Close() })
	status := runDownstreamHelper(t, "duration:1h", "payload\n", full, fullBlockingPipe(t))
	assertExit(t, status, 1)
}
