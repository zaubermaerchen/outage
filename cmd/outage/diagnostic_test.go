package main

// This file verifies that diagnostics on exit paths are written with a bound
// when stderr is an arbitrary writer that can block (SPEC §9, §10.2; shared
// spec C3, C6, G3).

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// failureDeadline only decides failure. A blocked diagnostic is abandoned
// after diagFlushTimeout (200ms), so a deadline of a few times that catches a
// regression to a much longer wait while leaving room for CI scheduling.
const failureDeadline = 1 * time.Second

// runWithin runs fn and fails the test if it does not return in time.
func runWithin(t *testing.T, fn func() int) int {
	t.Helper()
	result := make(chan int, 1)
	go func() { result <- fn() }()
	select {
	case code := <-result:
		return code
	case <-time.After(failureDeadline):
		t.Fatal("run did not return: the diagnostic write blocked the exit")
		return -1
	}
}

// blockedWriter returns a writer that is not an *os.File and whose writes block
// until the test ends, like a full stderr pipe wrapped by another writer.
func blockedWriter(t *testing.T) io.Writer {
	t.Helper()
	reader, writer := io.Pipe()
	t.Cleanup(func() {
		_ = reader.Close()
		_ = writer.Close()
	})
	return writer
}

func TestPreStartDiagnosticsDoNotBlockOnStderr(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"argument error", []string{"no-such-condition"}},
		{"describe with extra argument", []string{"--describe", "extra"}},
		{"events-fd below minimum", []string{"--events-fd", "2", "duration:1h"}},
		{"events-fd above maximum", []string{"--events-fd", "2147483648", "duration:1h"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stderr := blockedWriter(t)
			var stdout strings.Builder
			code := runWithin(t, func() int {
				return run(tt.args, strings.NewReader("input"), &stdout, stderr)
			})
			if code != exitArgError {
				t.Fatalf("exit code = %d, want %d", code, exitArgError)
			}
			if stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty", stdout.String())
			}
		})
	}
}

func TestRuntimeDiagnosticsDoNotBlockOnStderr(t *testing.T) {
	if !platformSupported {
		t.Skip("outage exits 2 before running on this platform")
	}
	code := runWithin(t, func() int {
		return run([]string{"duration:1h"}, strings.NewReader("input"), failingWriter{err: errors.New("write failed")}, blockedWriter(t))
	})
	if code != exitCopyError {
		t.Fatalf("exit code = %d, want %d", code, exitCopyError)
	}
}

func TestMetadataWriteErrorDiagnosticsDoNotBlockOnStderr(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"--version"}, {"--describe"}} {
		t.Run(args[0], func(t *testing.T) {
			code := runWithin(t, func() int {
				return run(args, strings.NewReader(""), failingWriter{err: errors.New("write failed")}, blockedWriter(t))
			})
			if code != exitCopyError {
				t.Fatalf("exit code = %d, want %d", code, exitCopyError)
			}
		})
	}
}

func TestDiagnosticsAreWrittenSynchronouslyToInMemoryWriters(t *testing.T) {
	var buffer strings.Builder
	if code := run([]string{"no-such-condition"}, strings.NewReader(""), io.Discard, &buffer); code != exitArgError {
		t.Fatalf("exit code = %d, want %d", code, exitArgError)
	}
	if !strings.HasPrefix(buffer.String(), "outage: ") || !strings.HasSuffix(buffer.String(), "\n") {
		t.Fatalf("diagnostic = %q, want one outage: line", buffer.String())
	}
}
