package cli

// This file locks --pidfile parsing: both spellings, duplicate and empty
// values, and the absolute-path resolution done at validation (SPEC §3.4, §7).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParsePidfileForms(t *testing.T) {
	dir := t.TempDir()
	want := filepath.Join(dir, "outage.pid")
	for _, args := range [][]string{
		{"--pidfile", want, "duration:0s"},
		{"--pidfile=" + want, "duration:0s"},
		{"duration:0s", "--pidfile", want},
		{"duration:0s", "--or", "duration:1s", "--pidfile=" + want, "--events-fd", "3"},
	} {
		plan, err := Parse(args, time.UTC)
		if err != nil {
			t.Fatalf("Parse(%q) returned error: %v", args, err)
		}
		if plan.Pidfile != want {
			t.Fatalf("Parse(%q) Pidfile = %q, want %q", args, plan.Pidfile, want)
		}
	}
}

func TestParsePidfileValueThatLooksLikeAnOptionIsThePath(t *testing.T) {
	// The separate value is never an option, so it can be a meta option's
	// spelling; "--pidfile=PATH" is the documented form for such paths.
	for _, args := range [][]string{
		{"duration:0s", "--pidfile", "--or"},
		{"duration:0s", "--pidfile=--or"},
	} {
		plan, err := Parse(args, time.UTC)
		if err != nil {
			t.Fatalf("Parse(%q) returned error: %v", args, err)
		}
		if want := filepath.Join(mustGetwd(t), "--or"); plan.Pidfile != want {
			t.Fatalf("Parse(%q) Pidfile = %q, want %q", args, plan.Pidfile, want)
		}
	}
}

func TestParseWithoutPidfileLeavesItUnset(t *testing.T) {
	plan, err := Parse([]string{"duration:0s"}, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Pidfile != "" {
		t.Fatalf("Pidfile = %q, want empty", plan.Pidfile)
	}
}

func TestParsePidfileResolvesRelativePathToAbsolute(t *testing.T) {
	// A relative path must be fixed at validation so a later chdir cannot move
	// the file (SPEC §7).
	for _, args := range [][]string{
		{"--pidfile", "run/outage.pid", "duration:0s"},
		{"--pidfile=run/outage.pid", "duration:0s"},
	} {
		plan, err := Parse(args, time.UTC)
		if err != nil {
			t.Fatalf("Parse(%q) returned error: %v", args, err)
		}
		want, err := filepath.Abs("run/outage.pid")
		if err != nil {
			t.Fatal(err)
		}
		if plan.Pidfile != want || !filepath.IsAbs(plan.Pidfile) {
			t.Fatalf("Parse(%q) Pidfile = %q, want %q", args, plan.Pidfile, want)
		}
	}
}

func TestParsePidfileRejectsInvalidUse(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"duplicate":                {[]string{"--pidfile", "a.pid", "--pidfile", "b.pid", "duration:0s"}, "--pidfile may only be specified once"},
		"duplicate equals":         {[]string{"--pidfile=a.pid", "--pidfile=b.pid", "duration:0s"}, "--pidfile may only be specified once"},
		"duplicate mixed":          {[]string{"--pidfile", "a.pid", "--pidfile=a.pid", "duration:0s"}, "--pidfile may only be specified once"},
		"duplicate with bad value": {[]string{"--pidfile", "a.pid", "--pidfile=", "duration:0s"}, "--pidfile may only be specified once"},
		"empty equals":             {[]string{"--pidfile=", "duration:0s"}, "--pidfile requires a non-empty path"},
		"empty separate":           {[]string{"--pidfile", "", "duration:0s"}, "--pidfile requires a non-empty path"},
		"missing value":            {[]string{"duration:0s", "--pidfile"}, "missing value for --pidfile"},
	} {
		t.Run(name, func(t *testing.T) {
			plan, err := Parse(tc.args, time.UTC)
			if err == nil {
				t.Fatalf("Parse(%q) unexpectedly succeeded: %#v", tc.args, plan)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want it to contain %q", err, tc.want)
			}
		})
	}
}

func mustGetwd(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
