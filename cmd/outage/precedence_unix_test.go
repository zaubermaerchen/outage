//go:build aix || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris

package main

// This file pins the SPEC §10.2 precedence between a ready copy result and a
// condition event when the copy result is an EPIPE. A write EPIPE is a
// downstream disconnect (exit 0, no diagnostic, no events); a read EPIPE is an
// input failure (exit 1 with a diagnostic, no events).

import (
	"bytes"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/zaubermaerchen/outage/internal/condition"
)

func writeEPIPEError() error {
	return &os.PathError{Op: "write", Path: "/dev/stdout", Err: syscall.EPIPE}
}

func readEPIPEError() error {
	return &inputError{err: &os.PathError{Op: "read", Path: "/dev/stdin", Err: syscall.EPIPE}}
}

func TestEPIPEPrecedenceReadyCopyCompletion(t *testing.T) {
	for _, tc := range []struct {
		name       string
		copyErr    func() error
		wantStatus int
		wantDiag   bool
	}{
		{name: "write EPIPE", copyErr: writeEPIPEError, wantStatus: exitOK},
		{name: "read EPIPE", copyErr: readEPIPEError, wantStatus: exitCopyError, wantDiag: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eventsFile := newEventsFile(t)
			var diagnostics bytes.Buffer
			emitter := newEventEmitter(eventCaptureFD(t, eventsFile), &diagnostics)
			if emitter == nil {
				t.Fatal("newEventEmitter returned nil")
			}
			t.Cleanup(emitter.close)

			events := make(chan condition.Event, 1)
			events <- condition.Event{ConditionID: "duration"}
			copyDone := make(chan error, 1)
			copyDone <- tc.copyErr()

			if got := settleExit(waitForCopyOrCondition(events, copyDone, emitter, nil, nil), &diagnostics); got != tc.wantStatus {
				t.Fatalf("waitForCopyOrCondition status = %d, want %d; diagnostics = %q", got, tc.wantStatus, diagnostics.String())
			}
			emitter.close()
			if records := readLifecycleEvents(t, eventsFile); len(records) != 0 {
				t.Fatalf("events = %#v, want no events when copy completion was already ready", records)
			}
			if tc.wantDiag != (diagnostics.Len() != 0) {
				t.Fatalf("diagnostics = %q, want diagnostic present = %t", diagnostics.String(), tc.wantDiag)
			}
			if tc.wantDiag && !strings.Contains(diagnostics.String(), "read") {
				t.Fatalf("diagnostics = %q, want the read failure", diagnostics.String())
			}
		})
	}
}

func TestEPIPEPrecedenceRechecksCopyBeforeCutoff(t *testing.T) {
	for _, tc := range []struct {
		name        string
		eventClosed bool
		copyErr     func() error
		wantStatus  int
		wantDiag    bool
	}{
		{name: "write EPIPE event", copyErr: writeEPIPEError, wantStatus: exitOK},
		{name: "write EPIPE closed event", eventClosed: true, copyErr: writeEPIPEError, wantStatus: exitOK},
		{name: "read EPIPE event", copyErr: readEPIPEError, wantStatus: exitCopyError, wantDiag: true},
		{name: "read EPIPE closed event", eventClosed: true, copyErr: readEPIPEError, wantStatus: exitCopyError, wantDiag: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eventsFile := newEventsFile(t)
			var diagnostics bytes.Buffer
			emitter := newEventEmitter(eventCaptureFD(t, eventsFile), &diagnostics)
			if emitter == nil {
				t.Fatal("newEventEmitter returned nil")
			}
			t.Cleanup(emitter.close)

			copyDone := make(chan error, 1)
			copyDone <- tc.copyErr()

			if got := settleExit(handleConditionEvent(!tc.eventClosed, copyDone, emitter, nil, nil), &diagnostics); got != tc.wantStatus {
				t.Fatalf("handleConditionEvent status = %d, want %d; diagnostics = %q", got, tc.wantStatus, diagnostics.String())
			}
			emitter.close()
			if records := readLifecycleEvents(t, eventsFile); len(records) != 0 {
				t.Fatalf("events = %#v, want no events after copy completion became ready", records)
			}
			if tc.wantDiag != (diagnostics.Len() != 0) {
				t.Fatalf("diagnostics = %q, want diagnostic present = %t", diagnostics.String(), tc.wantDiag)
			}
		})
	}
}
