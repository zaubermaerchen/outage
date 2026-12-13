package main

// This file pins the stream copy loop: once forwarding is stopped, bytes that
// an already pending Read returns are dropped instead of written (SPEC §4-5).

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

type scriptedReader struct {
	steps []func(p []byte) (int, error)
}

func (r *scriptedReader) Read(p []byte) (int, error) {
	if len(r.steps) == 0 {
		return 0, io.EOF
	}
	step := r.steps[0]
	r.steps = r.steps[1:]
	return step(p)
}

func TestForwardStreamDropsBytesOfPendingReadOnceStopped(t *testing.T) {
	stopped := false
	var out bytes.Buffer
	in := &scriptedReader{steps: []func([]byte) (int, error){
		func(p []byte) (int, error) { return copy(p, "before\n"), nil },
		func(p []byte) (int, error) {
			// The stop arrives while this Read is pending.
			stopped = true
			return copy(p, "after-cutoff\n"), nil
		},
		func(p []byte) (int, error) { t.Error("read after stop"); return 0, io.EOF },
	}}
	if err := forwardStream(&out, in, func() bool { return stopped }); err != nil {
		t.Fatalf("forwardStream = %v, want nil", err)
	}
	if got := out.String(); got != "before\n" {
		t.Fatalf("output = %q, want only the pre-stop data", got)
	}
}

func TestForwardStreamTagsReadErrorsAndNotWriteErrors(t *testing.T) {
	var inputErr *inputError
	err := forwardStream(io.Discard, &scriptedReader{steps: []func([]byte) (int, error){
		func(p []byte) (int, error) { return 0, errBrokenPipe },
	}}, func() bool { return false })
	if !errors.As(err, &inputErr) || !errors.Is(err, errBrokenPipe) {
		t.Fatalf("read error = %v, want tagged input error wrapping EPIPE", err)
	}
	err = forwardStream(errWriter{errBrokenPipe}, &scriptedReader{steps: []func([]byte) (int, error){
		func(p []byte) (int, error) { return copy(p, "x"), nil },
	}}, func() bool { return false })
	if errors.As(err, &inputErr) || !errors.Is(err, errBrokenPipe) {
		t.Fatalf("write error = %v, want untagged EPIPE", err)
	}
}

func TestForwardStreamWritesBytesReadWithTheError(t *testing.T) {
	var out bytes.Buffer
	err := forwardStream(&out, &scriptedReader{steps: []func([]byte) (int, error){
		func(p []byte) (int, error) { return copy(p, "tail"), io.EOF },
	}}, func() bool { return false })
	if err != nil || out.String() != "tail" {
		t.Fatalf("got %q, %v; want tail, nil", out.String(), err)
	}
}

func TestForwardStreamCompletesShortWrites(t *testing.T) {
	var out bytes.Buffer
	w := shortWriter{w: &out}
	err := forwardStream(w, &scriptedReader{steps: []func([]byte) (int, error){
		func(p []byte) (int, error) { return copy(p, "abcdef"), nil },
	}}, func() bool { return false })
	if err != nil || out.String() != "abcdef" {
		t.Fatalf("got %q, %v; want abcdef, nil", out.String(), err)
	}
}

// A Write that has already started may complete; the bytes after it are not
// written once the stop is observed.
func TestForwardStreamDropsRemainingBytesWhenWriteFlipsStop(t *testing.T) {
	stopped := false
	var out bytes.Buffer
	w := &flipOnWriteWriter{w: &out, flip: func() { stopped = true }, at: 2}
	err := forwardStream(w, &scriptedReader{steps: []func([]byte) (int, error){
		func(p []byte) (int, error) { return copy(p, "abcdef"), nil },
	}}, func() bool { return stopped })
	if err != nil {
		t.Fatalf("forwardStream = %v, want nil", err)
	}
	if got := out.String(); got != "abcd" {
		t.Fatalf("output = %q, want %q (second write completes, rest dropped)", got, "abcd")
	}
}

// Bytes returned together with io.EOF are dropped when stop was set during the Read.
func TestForwardStreamDropsBytesReturnedWithEOFWhenStoppedDuringRead(t *testing.T) {
	stopped := false
	var out bytes.Buffer
	err := forwardStream(&out, &scriptedReader{steps: []func([]byte) (int, error){
		func(p []byte) (int, error) {
			stopped = true
			return copy(p, "tail"), io.EOF
		},
	}}, func() bool { return stopped })
	if err != nil {
		t.Fatalf("forwardStream = %v, want nil (stopped)", err)
	}
	if out.Len() != 0 {
		t.Fatalf("output = %q, want nothing after stop", out.String())
	}
}

// Bytes returned together with a non-EOF read error are dropped when stop was
// set during the Read; the stop wins, so the error is not reported.
func TestForwardStreamDropsBytesReturnedWithReadErrorWhenStoppedDuringRead(t *testing.T) {
	stopped := false
	var out bytes.Buffer
	err := forwardStream(&out, &scriptedReader{steps: []func([]byte) (int, error){
		func(p []byte) (int, error) {
			stopped = true
			return copy(p, "tail"), errBrokenPipe
		},
	}}, func() bool { return stopped })
	if err != nil {
		t.Fatalf("forwardStream = %v, want nil (stopped)", err)
	}
	if out.Len() != 0 {
		t.Fatalf("output = %q, want nothing after stop", out.String())
	}
}

type flipOnWriteWriter struct {
	w    io.Writer
	flip func()
	at   int
	n    int
}

func (f *flipOnWriteWriter) Write(p []byte) (int, error) {
	f.n++
	if f.n == f.at {
		f.flip()
	}
	if len(p) > 2 {
		p = p[:2]
	}
	return f.w.Write(p)
}

type errWriter struct{ err error }

func (w errWriter) Write(p []byte) (int, error) { return 0, w.err }

type shortWriter struct{ w io.Writer }

func (s shortWriter) Write(p []byte) (int, error) {
	if len(p) > 2 {
		p = p[:2]
	}
	return s.w.Write(p)
}

var errBrokenPipe = errors.New("broken pipe")
