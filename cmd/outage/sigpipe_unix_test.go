//go:build aix || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris

package main

// This file exercises the production main boundary when the readers of stdout
// or stderr are already closed (SPEC §4, §10.2, shared spec C5/G3). It
// re-executes the test binary so SIGPIPE behavior is observed from the parent.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// closedStdoutExitCode is the exit status of a run whose stdout reader is gone.
const closedStdoutExitCode = 0

func TestDownstreamHelperProcess(t *testing.T) {
	args := os.Getenv("OUTAGE_DOWNSTREAM_HELPER_ARGS")
	if args == "" {
		return
	}
	// exec.Cmd clears O_NONBLOCK on inherited files (os.File.Fd), so restore it
	// on the events descriptor the way a real caller would pass it.
	if os.Getenv("OUTAGE_DOWNSTREAM_HELPER_NONBLOCK_FD3") != "" {
		if err := unix.SetNonblock(3, true); err != nil {
			t.Fatal(err)
		}
	}
	os.Args = append([]string{"outage"}, strings.Fields(args)...)
	main()
}

// closedPipeWriter returns a pipe write end whose read end is already closed,
// so any write to it fails with EPIPE.
func closedPipeWriter(t *testing.T) *os.File {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	return writer
}

func nullFile(t *testing.T) *os.File {
	t.Helper()
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// stderrFile returns a file under t.TempDir() to capture the child's stderr.
func stderrFile(t *testing.T) *os.File {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func assertEmptyFile(t *testing.T, f *os.File) {
	t.Helper()
	data, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 0 {
		t.Fatalf("stderr = %q, want empty", data)
	}
}

// runDownstreamHelper runs main() in a child process with the given standard
// files; extra are inherited descriptors starting at 3.
func runDownstreamHelper(t *testing.T, args, stdin string, stdout, stderr *os.File, extra ...*os.File) syscall.WaitStatus {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDownstreamHelperProcess$")
	// GORACE avoids the ~1s sleep a race-enabled binary adds at exit.
	cmd.Env = append(os.Environ(), "OUTAGE_DOWNSTREAM_HELPER_ARGS="+args, "GORACE=atexit_sleep_ms=0")
	if len(extra) > 0 {
		cmd.Env = append(cmd.Env, "OUTAGE_DOWNSTREAM_HELPER_NONBLOCK_FD3=1")
	}
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.ExtraFiles = extra
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatal("helper did not exit")
	}
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		t.Fatal(err)
	}
	return cmd.ProcessState.Sys().(syscall.WaitStatus)
}

func assertExit(t *testing.T, status syscall.WaitStatus, want int) {
	t.Helper()
	if status.Signaled() {
		t.Fatalf("killed by signal %v, want exit %d", status.Signal(), want)
	}
	if !status.Exited() || status.ExitStatus() != want {
		t.Fatalf("status = %v, want exit %d", status, want)
	}
}

func TestDownstreamDisconnectExitsZero(t *testing.T) {
	tests := []struct {
		name  string
		args  string
		stdin string
	}{
		{"forwarding", "duration:1h", "payload\n"},
		{"signal-condition", "signal:USR1", "payload\n"},
		{"help", "--help", ""},
		{"version", "--version", ""},
		{"describe", "--describe", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stderr := stderrFile(t)
			status := runDownstreamHelper(t, tt.args, tt.stdin, closedPipeWriter(t), stderr)
			assertExit(t, status, closedStdoutExitCode)
			assertEmptyFile(t, stderr)
		})
	}
}

// This checks that a downstream disconnect with --events-fd exits 0 and writes
// no events. The condition (duration:1h) never fires, so this does not exercise
// the SPEC §10.2 precedence path; see precedence_unix_test.go for that.
func TestDownstreamDisconnectWithEventsFDWritesNoEvents(t *testing.T) {
	readEvents, writeEvents := newObservationPipe(t)
	stderr := stderrFile(t)
	status := runDownstreamHelper(t, "duration:1h --events-fd 3", "payload\n", closedPipeWriter(t), stderr, writeEvents)
	assertExit(t, status, closedStdoutExitCode)
	assertEmptyFile(t, stderr)
	if err := writeEvents.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(readEvents)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 0 {
		t.Fatalf("events = %q, want none", data)
	}
}

func TestClosedStderrDoesNotKillOnArgumentError(t *testing.T) {
	status := runDownstreamHelper(t, "no-such-condition", "", nullFile(t), closedPipeWriter(t))
	assertExit(t, status, 2)
}

// An EPIPE from reading stdin is not a downstream disconnect (SPEC §4).
func TestRunReportsInputEPIPE(t *testing.T) {
	for _, args := range [][]string{
		{"duration:1h"},
		{"duration:1h", "--events-fd", "3"},
	} {
		t.Run(fmt.Sprint(args), func(t *testing.T) {
			var diagnostics strings.Builder
			if len(args) > 1 {
				_, write := newObservationPipe(t)
				args = []string{"duration:1h", "--events-fd", fmt.Sprint(rawEventFD(t, write))}
			}
			code := run(args, errReader{err: fmt.Errorf("read: %w", syscall.EPIPE)}, io.Discard, &diagnostics)
			if code != 1 {
				t.Fatalf("exit code = %d, want 1", code)
			}
			if !strings.Contains(diagnostics.String(), "broken pipe") {
				t.Fatalf("diagnostics = %q, want broken-pipe diagnostic", diagnostics.String())
			}
		})
	}
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }
