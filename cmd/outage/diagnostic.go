package main

// This file writes diagnostics on exit paths so that a closed or stalled
// stderr cannot keep the process from exiting with its status (SPEC §9, §10.2;
// shared spec C3, C6, G3).

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"time"
)

// diagFlushTimeout bounds how long a diagnostic may delay the exit.
const diagFlushTimeout = 200 * time.Millisecond

// writeDiagnostic writes err as one line with a single write and waits for it
// for at most diagFlushTimeout. outage exits right after reporting an error, so
// a write still blocked at the bound (a full stderr pipe) is abandoned instead
// of holding the process. A closed reader surfaces as an ignored EPIPE error;
// SIGPIPE is already subscribed by main (SPEC §10.1 step 1).
//
// Only writers known never to block are written synchronously. Any other
// writer, including ones that merely wrap a pipe, can block, so it gets the
// bounded path.
func writeDiagnostic(w io.Writer, err error) {
	message := fmt.Sprintf("outage: %v\n", err)
	if neverBlocks(w) {
		_, _ = io.WriteString(w, message)
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.WriteString(w, message)
	}()
	timer := time.NewTimer(diagFlushTimeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

// neverBlocks reports whether a write to w is known to return without waiting
// for another party. It is an allowlist: an unknown writer is assumed to block.
func neverBlocks(w io.Writer) bool {
	switch w.(type) {
	case *bytes.Buffer, *strings.Builder:
		return true
	}
	return w == io.Discard
}
