package main

// This file verifies the --describe additions for --pidfile: the capabilities
// field per platform, the --pidfile option listing, and that the value of an
// option is never mistaken for --describe (SPEC §3.4, §8).

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// wantCapabilitiesJSON is the SPEC §8 value for the platform this test binary
// was built for.
func wantCapabilitiesJSON() string {
	switch {
	case pidfileSupported:
		return `{"pidfile":true,"events_fd":{"profile":"best-effort"}}`
	case platformSupported:
		return `{"events_fd":{"profile":"best-effort"}}`
	default:
		return `{}`
	}
}

func TestDescribeCapabilitiesMatchThePlatform(t *testing.T) {
	var output, diagnostics bytes.Buffer
	if got := run([]string{"--describe"}, outageDescriptionPanicReader{}, &output, &diagnostics); got != exitOK {
		t.Fatalf("run() = %d; diagnostics = %q", got, diagnostics.String())
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(output.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	if got := string(document["capabilities"]); got != wantCapabilitiesJSON() {
		t.Fatalf("capabilities = %s, want %s", got, wantCapabilitiesJSON())
	}
	// Appended after the v0.5.x fields so their order does not change.
	text := output.String()
	if strings.Index(text, `"side_effects"`) > strings.Index(text, `"capabilities"`) {
		t.Fatalf("capabilities is not the last field: %s", text)
	}
}

func TestDescribeCapabilitiesAreExactPerPlatformClass(t *testing.T) {
	// Pins the three SPEC §8 values without going through the constants.
	for name, tc := range map[string]struct {
		pidfile, events bool
		want            string
	}{
		"unix":    {true, true, `{"pidfile":true,"events_fd":{"profile":"best-effort"}}`},
		"windows": {false, true, `{"events_fd":{"profile":"best-effort"}}`},
		"other":   {false, false, `{}`},
	} {
		raw, err := json.Marshal(newCapabilities(tc.pidfile, tc.events))
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != tc.want {
			t.Errorf("%s: capabilities = %s, want %s", name, raw, tc.want)
		}
	}
}

func TestDescribeListsPidfileRegardlessOfPlatform(t *testing.T) {
	raw, err := json.Marshal(newDescription())
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		CLISchema struct {
			Options []struct {
				Name      string   `json:"name"`
				Type      string   `json:"type"`
				Conflicts []string `json:"conflicts"`
			} `json:"options"`
		} `json:"cli_schema"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, option := range document.CLISchema.Options {
		if option.Name == "--pidfile" {
			found = true
			if option.Type != "path" || !equalOutageDescriptionStrings(option.Conflicts, []string{"--describe", "--version"}) {
				t.Errorf("--pidfile = %#v", option)
			}
		}
	}
	if !found {
		t.Fatal("--pidfile is not listed in cli_schema")
	}
}

func TestDescriptionStatesEOFAndErrorAreNotEventFDEvents(t *testing.T) {
	state := newDescription().StateMachine
	for _, name := range []string{"eof", "error"} {
		if containsOutageDescriptionString(state.EventFDEvents, name) {
			t.Errorf("event_fd_events contains %q (SPEC §11.2 Q-7)", name)
		}
		if !containsOutageDescriptionString(state.Events, name) {
			t.Errorf("events does not contain %q", name)
		}
	}
	if !strings.Contains(newDescription().StreamSemantics.EventFD.Description, "EOF and errors emit no event-FD records") {
		t.Error("event_fd description does not say EOF and errors emit no event-FD records")
	}
}

func TestDescribeRequestedSkipsValuesConsumedByOptions(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want bool
	}{
		"plain":                    {[]string{"--describe"}, true},
		"after condition":          {[]string{"duration:1s", "--describe"}, true},
		"pidfile value":            {[]string{"--pidfile", "--describe"}, false},
		"pidfile equals":           {[]string{"--pidfile=--describe"}, false},
		"events-fd then option":    {[]string{"--events-fd", "--describe"}, true},
		"events-fd value":          {[]string{"--events-fd", "3", "--describe"}, true},
		"events-fd consumed value": {[]string{"--events-fd", "3"}, false},
		"pidfile then real":        {[]string{"--pidfile", "--pidfile", "--describe"}, true},
		"consumed value then real": {[]string{"--pidfile", "x", "--describe"}, true},
		"or does not consume":      {[]string{"--or", "--describe"}, true},
		"trailing pidfile":         {[]string{"--pidfile"}, false},
	} {
		if got := describeRequested(tc.args); got != tc.want {
			t.Errorf("%s: describeRequested(%q) = %v, want %v", name, tc.args, got, tc.want)
		}
	}
}
