package main

// This file verifies, on every platform, that --pidfile misuse is a pre-start
// error (exit 2, nothing on stdout, no file) and that the meta-information
// options never create a PID file (SPEC §3.4, §7, §9).

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPidfileMisuseIsPreStartError(t *testing.T) {
	if !platformSupported {
		t.Skip("outage does not run on this platform")
	}
	path := filepath.Join(t.TempDir(), "outage.pid")
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"duplicate":             {[]string{"--pidfile", path, "--pidfile=" + path, "duration:0s"}, "--pidfile may only be specified once"},
		"empty":                 {[]string{"--pidfile=", "duration:0s"}, "--pidfile requires a non-empty path"},
		"empty separate":        {[]string{"--pidfile", "", "duration:0s"}, "--pidfile requires a non-empty path"},
		"missing value":         {[]string{"duration:0s", "--pidfile"}, "missing value for --pidfile"},
		"with bad option":       {[]string{"--pidfile", path, "--no-such-option", "duration:0s"}, "unexpected argument"},
		"with bad condition":    {[]string{"--pidfile", path, "nonsense"}, "unsupported event"},
		"without condition":     {[]string{"--pidfile", path}, "missing condition argument"},
		"describe with pidfile": {[]string{"--describe", "--pidfile", path}, "--describe"},
		"version with pidfile":  {[]string{"--version", "--pidfile", path}, "--version"},
	} {
		t.Run(name, func(t *testing.T) {
			input := &eventsTrackingReader{}
			var output, diagnostics bytes.Buffer
			if status := run(tc.args, input, &output, &diagnostics); status != exitArgError {
				t.Fatalf("status = %d, want %d; diagnostics = %q", status, exitArgError, diagnostics.String())
			}
			if output.Len() != 0 {
				t.Fatalf("stdout = %q, want empty", output.String())
			}
			if input.readCalled {
				t.Fatal("stdin was read")
			}
			if !strings.Contains(diagnostics.String(), tc.want) {
				t.Fatalf("diagnostics = %q, want %q", diagnostics.String(), tc.want)
			}
			if _, err := os.Lstat(path); err == nil {
				t.Fatal("a pre-start error created the PID file")
			}
		})
	}
}

func TestPidfileIsNotCreatedByMetaInformationOptions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "outage.pid")
	for _, args := range [][]string{
		{"--help", "--pidfile", path},
		{"--pidfile", path, "-h"},
		{"--help", "--pidfile", path, "--pidfile", path},
		{"--pidfile=", "--help"},
	} {
		input := &eventsTrackingReader{}
		var output, diagnostics bytes.Buffer
		if status := run(args, input, &output, &diagnostics); status != exitOK {
			t.Fatalf("run(%q) status = %d, diagnostics = %q", args, status, diagnostics.String())
		}
		if output.String() != helpText {
			t.Fatalf("run(%q) did not print help: %q", args, output.String())
		}
		if _, err := os.Lstat(path); err == nil {
			t.Fatalf("run(%q) created the PID file", args)
		}
	}
}

func TestHelpDocumentsPidfile(t *testing.T) {
	help := strings.Join(strings.Fields(helpText), " ")
	for _, want := range []string{
		"--pidfile PATH",
		"--pidfile=PATH",
		"writable only by the current user",
		"SIGTERM, SIGINT, and SIGHUP",
		"Unix-like systems only",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("--help is missing %q", want)
		}
	}
}

// readmeText returns README.md.
func readmeText(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func normalizeDoc(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "`", "")), " ")
}

func TestDocumentationDescribesPidfileAndCapabilities(t *testing.T) {
	readme := normalizeDoc(readmeText(t))
	for _, want := range []string{
		"## --pidfile",
		"--pidfile PATH",
		"--pidfile=PATH",
		"writable only by the user",
		"RuntimeDirectory=",
		"$XDG_RUNTIME_DIR",
		"SIGKILL",
		"reused",
		"signal:USR1",
		"capabilities",
		`{"pidfile":true,"events_fd":{"profile":"best-effort"}}`,
		`{"events_fd":{"profile":"best-effort"}}`,
		"SIGTERM, SIGINT, and SIGHUP",
		"not --events-fd events",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md is missing --pidfile documentation %q", want)
		}
	}

	const heading = "## Migrating to v0.6.0"
	migrationStart := strings.Index(readme, heading)
	if migrationStart < 0 {
		t.Fatal("README.md is missing the v0.6.0 migration section")
	}
	migration := readme[migrationStart:]
	if next := strings.Index(migration[len(heading):], " ## "); next >= 0 {
		migration = migration[:len(heading)+next]
	}
	for _, want := range []string{"--pidfile", "capabilities", "cli_schema"} {
		if !strings.Contains(migration, want) {
			t.Errorf("v0.6.0 migration notes do not mention %q", want)
		}
	}
}
