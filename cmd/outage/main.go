package main

// This file validates command-line arguments and coordinates self-description,
// version output, event monitoring, PID file lifecycle wiring, and stream
// copying.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"time"

	"github.com/zaubermaerchen/outage/internal/cli"
	"github.com/zaubermaerchen/outage/internal/condition"
)

const (
	exitOK        = 0
	exitCopyError = 1
	exitArgError  = 2
)

const helpText = `Usage: outage CONDITION [--or CONDITION]...
Usage: outage --describe
Usage: outage signal:USR1
       outage signal:SIGUSR1
       outage signal:USR2
       outage signal:SIGUSR2
       outage file:<path>
       outage duration:<value>
       outage datetime:YYYY-MM-DDTHH:MM
       outage datetime:YYYY-MM-DDTHH:MM:SS
       outage datetime:YYYY-MM-DDTHH:MM:SSZ
       outage datetime:YYYY-MM-DDTHH:MM:SS+HH:MM
       outage datetime:YYYY-MM-DDTHH:MM:SS-HH:MM
       outage 'signal:USR1 && file:/tmp/stop'
       outage 'signal:USR1 && file:/tmp/stop' --or duration:30s

Copy stdin to stdout until the event is received. Receiving the event exits outage;
it does not send a signal directly to the producer.
Signal events are unsupported on Windows.
File events exit when the specified path resolves to a regular file.
Duration events use Go duration syntax and exit after the specified time has elapsed.
Datetime events use the process-local wall clock captured at startup and begin
monitoring immediately. A datetime already reached exits without reading stdin;
DST gaps and malformed values are invalid. RFC3339 timezone-qualified values
require seconds and use numeric offsets or Z; IANA timezone names and fractional
values are invalid.
For an ambiguous DST overlap, the earlier absolute occurrence is selected.
Conditions may be combined with the exact literal " && " separator inside one
AND group. Every member of an AND group must be satisfied; satisfied conditions
remain latched, and need not occur simultaneously. Use --or between alternative
groups; outage exits when any group is satisfied. Operands are not trimmed.
Quote a combined expression for the shell. Leading, trailing, or consecutive
separators are invalid.

Arguments:
  signal:USR1                Exit on USR1 (signal:SIGUSR1 is an alias).
  signal:USR2                Exit on USR2 (signal:SIGUSR2 is an alias).
  file:<path>                Exit when the specified path resolves to a regular file.
  duration:<value>           Exit after the duration has elapsed.
  datetime:YYYY-MM-DDTHH:MM[:SS]
                             Exit when the local wall clock reaches the datetime
                             (seconds may be omitted).
  datetime:YYYY-MM-DDTHH:MM:SS[Z|+HH:MM|-HH:MM]
                             RFC3339 form; explicit timezones require seconds.
Options:
  --describe                Print the machine-readable CLI and lifecycle description.
  --or CONDITION            Use CONDITION as an alternative group. May be
                            written as --or=CONDITION.
  --events-fd N             Write condition lifecycle events as JSONL to FD N.
                             May be written as --events-fd=N; N must be 3 to 2147483647.
                             Unix requires a writable nonblocking pipe, FIFO, or
                             socket; Windows requires a
                             writable PIPE_NOWAIT pipe handle. The descriptor
                             and its write access are validated before stdin is
                             read.
                             Condition shutdown emits condition-triggered then
                             stream-cutoff. Write failures disable events and
                             attempt one warning; a short write may leave a
                             partial line.
  --pidfile PATH            Write the process ID to PATH once outage accepts the
                            control signals, and remove it on exit. PATH must not
                            exist yet; an existing file or a creation failure exits
                            with status 2. The parent directory is not created and
                            must be writable only by the current user (and root),
                            such as a systemd RuntimeDirectory, /run, or
                            $XDG_RUNTIME_DIR. With --pidfile, SIGTERM, SIGINT, and
                            SIGHUP remove the file and then end outage by that same
                            signal. Unix-like systems only. May be written as
                            --pidfile=PATH, which is also needed for a PATH that
                            looks like an option.
  --version                 Print the version (standalone).
  -h, --help                Show this help.
Help options take priority over every other argument.
`

var version = "dev"

var errPidfileUnsupported = errors.New("--pidfile is not supported on this platform")

func main() {
	// G3: before anything can be written to stdout or stderr.
	subscribeSIGPIPE()
	// The release function is not called: until the process exits, a
	// termination signal must still reach the PID file watcher (SPEC §10.2).
	status, _ := execute(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, defaultRuntimeClock(), nil)
	os.Exit(status)
}

func run(args []string, in io.Reader, out io.Writer, errOut io.Writer) int {
	return runWithClock(args, in, out, errOut, defaultRuntimeClock())
}

func runWithClock(args []string, in io.Reader, out io.Writer, errOut io.Writer, clock runtimeClock) int {
	status, release := execute(args, in, out, errOut, clock, nil)
	if release != nil {
		release()
	}
	return status
}

// execute runs outage and returns the exit status together with a release
// function that undoes the process-wide subscriptions made for --pidfile. Only
// in-process callers (tests) call it; the process path never does, because
// after an exit cause was claimed a termination signal must still be handled
// by the watcher instead of by the default action (SPEC §10.2). ready, if not
// nil, runs right before stdin is first read.
func execute(args []string, in io.Reader, out io.Writer, errOut io.Writer, clock runtimeClock, ready func()) (int, func()) {
	if cli.HelpRequested(args) {
		if _, err := fmt.Fprint(out, helpText); err != nil {
			return reportFailure(errOut, err), nil
		}
		return exitOK, nil
	}

	if describeRequested(args) {
		if len(args) != 1 {
			writeDiagnostic(errOut, fmt.Errorf("--describe cannot be combined with other arguments"))
			return exitArgError, nil
		}
		if err := printDescription(out); err != nil {
			return reportFailure(errOut, err), nil
		}
		return exitOK, nil
	}

	if cli.VersionRequested(args) {
		if _, err := fmt.Fprintf(out, "outage %s\n", version); err != nil {
			return reportFailure(errOut, err), nil
		}
		return exitOK, nil
	}

	// Meta-information options are handled above; everything else needs a
	// supported platform (SPEC §2, §11.2 Q-6). Nothing has been read or written.
	if !platformSupported {
		writeDiagnostic(errOut, errors.New("outage is not supported on this platform"))
		return exitArgError, nil
	}

	clock = clock.normalized()
	startedAt := clock.now()

	plan, err := cli.Parse(args, clock.location)
	if err != nil {
		writeDiagnostic(errOut, err)
		return exitArgError, nil
	}
	if plan.Pidfile != "" && !pidfileSupported {
		writeDiagnostic(errOut, errPidfileUnsupported)
		return exitArgError, nil
	}
	var emitter *eventEmitter
	if plan.EventsFDSet {
		if err := validateEventDescriptor(plan.EventsFD); err != nil {
			writeDiagnostic(errOut, fmt.Errorf("invalid --events-fd %d: %w", plan.EventsFD, err))
			return exitArgError, nil
		}
		emitter = newEventEmitterWithClock(plan.EventsFD, errOut, clock.now)
		if emitter == nil {
			return exitArgError, nil
		}
		defer emitter.close()
	}

	// Termination signals are caught only with --pidfile, and before the
	// condition monitoring starts, so a termination during startup still
	// cleans up (SPEC §10.1 step 3, D-1). The process path never unsubscribes
	// them: after an exit cause was claimed, a later signal must still reach
	// the watcher instead of killing the process with the default action while
	// a diagnostic is being written (SPEC §10.2). Only the release function
	// handed to in-process callers unsubscribes.
	pidfile := newPidfileRuntime(plan.Pidfile, errOut)
	release := pidfile.stopWatching

	initialSatisfied := initialConditionStates(plan, startedAt, clock, true)
	satisfied := conditionPlanSatisfied(plan, initialSatisfied)
	root, err := buildConditionTree(plan, startedAt, clock, initialSatisfied)
	if err != nil {
		// Claim the exit like every other status-returning path: a termination
		// that claimed it first decides the outcome.
		pidfile.finishNormal(errOut)
		writeDiagnostic(errOut, err)
		return exitArgError, release
	}
	monitorContext, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := root.Run(monitorContext, condition.Once)

	// The PID file is created after the control signals are subscribed and the
	// initial file probe is done, and before anything is emitted or read (SPEC
	// §10.1 step 5), so a creation failure leaves no side effect: no event, no
	// stdout, no stdin read. A condition that already holds does not skip it
	// (SPEC §11.2 Q-3).
	if created, err := pidfile.publish(); err != nil {
		if !pidfile.claimCreateFailure() {
			// A termination signal claimed the exit first and ends the process
			// by that signal; the diagnostic is reported but may be lost.
			writeDiagnostic(errOut, err)
			pidfile.wait()
		}
		cancel()
		pidfile.failureCleanedUp()
		writeDiagnostic(errOut, err)
		return exitArgError, release
	} else if !created {
		pidfile.wait()
	}

	// cutoff ends the stream for a condition that holds before stdin is read.
	// Once termination has begun, write no further events. A termination that
	// begins after this check can still overlap with the events (SPEC §10.2).
	cutoff := func() (int, func()) {
		if pidfile.ending() {
			pidfile.wait()
		}
		emitCutoffEvents(emitter)
		pidfile.finishNormal(errOut)
		return exitOK, release
	}
	if satisfied {
		// Start every monitor before returning so alternative timers and signal
		// subscriptions are cleaned up by the deferred context cancellation.
		return cutoff()
	}
	// Parsing and monitor setup can consume enough time for a deadline or
	// duration to become satisfied before stdin forwarding starts. Recheck the
	// typed conditions while no copy goroutine exists so an immediate event
	// cannot race an input error.
	select {
	case _, ok := <-events:
		if ok {
			return cutoff()
		}
		pidfile.finishNormal(errOut)
		return exitOK, release
	default:
	}
	satisfied = initialConditionSatisfaction(plan, startedAt, clock, false)
	if satisfied {
		return cutoff()
	}
	// A termination that began meanwhile owns the exit: do not start reading.
	if pidfile.ending() {
		pidfile.wait()
	}
	if ready != nil {
		ready()
	}

	streamOutput := out
	if hookBeforeOutputWrite != nil {
		streamOutput = hookedWriter{w: out, before: hookBeforeOutputWrite}
	}
	// Forwarding stops at the cutoff, before the exit path cleans up, since the
	// bounded stderr diagnostics written there (up to 200 ms each) must not be
	// followed by forwarded input (SPEC §4-5). A termination does not stop
	// forwarding here: it owns the exit and never waits on this goroutine or on
	// stdin/stdout. Including it let the copy report a nil result before the
	// in-stream condition path ran.
	stream := &streamState{}
	copyDone := make(chan error, 1)
	go func() {
		copyDone <- forwardStream(streamOutput, in, stream.stopped)
	}()

	result := waitForCopyOrCondition(events, copyDone, emitter, pidfile, stream)
	// Claim the exit and remove the PID file before the diagnostic, which may
	// stall on a full stderr (shared spec C6).
	// Every other cause (end of input, errors) also ends forwarding before the
	// cleanup, so nothing is forwarded once the cleanup started.
	stream.stop()
	pidfile.finishNormal(errOut)
	if result.diagnostic != nil {
		writeDiagnostic(errOut, result.diagnostic)
	}
	return result.status, release
}

// hookBeforeOutputWrite is a test-only injection point (nil in production). It
// runs right before every write that forwards stream data to stdout, so a test
// can learn that outage reached the write without relying on pipe capacity.
var hookBeforeOutputWrite func()

// hookConditionEnding is a test-only injection point (nil in production). It
// runs when a condition that holds while the stream is being forwarded finds
// that a termination has already begun, right before it stops writing events.
var hookConditionEnding func()

// hookedWriter runs before every write. It is used only when the test hook is
// set; production passes out to forwardStream unwrapped.
type hookedWriter struct {
	w      io.Writer
	before func()
}

func (h hookedWriter) Write(p []byte) (int, error) {
	h.before()
	return h.w.Write(p)
}

// exitResult is how the stream ended: the exit status and, for a failure, the
// diagnostic still to be written. The caller removes the PID file between
// deciding the result and writing the diagnostic.
type exitResult struct {
	status     int
	diagnostic error
}

// waitForCopyOrCondition retains the original channel arbitration when event
// output is disabled. With event output enabled, it checks terminal input
// completion before selecting a condition event so copy/EOF outcomes are not
// suppressed when both channels become ready at the same time.
func waitForCopyOrCondition(events <-chan condition.Event, copyDone <-chan error, emitter *eventEmitter, pidfile *pidfileRuntime, stream *streamState) exitResult {
	if emitter == nil {
		for {
			select {
			case _, ok := <-events:
				if !ok {
					return exitResult{status: exitOK}
				}
				return exitResult{status: exitOK}
			case err := <-copyDone:
				return copyResult(err)
			}
		}
	}

	select {
	case err := <-copyDone:
		return copyResult(err)
	default:
	}

	select {
	case _, ok := <-events:
		return handleConditionEvent(ok, copyDone, emitter, pidfile, stream)
	case err := <-copyDone:
		return copyResult(err)
	}
}

func handleConditionEvent(open bool, copyDone <-chan error, emitter *eventEmitter, pidfile *pidfileRuntime, stream *streamState) exitResult {
	// A copy result may become ready while the condition event is being
	// selected. Check it before treating the event as a cutoff, including when
	// the condition stream has closed without an event.
	select {
	case err := <-copyDone:
		return copyResult(err)
	default:
	}
	if !open {
		return exitResult{status: exitOK}
	}
	// Once a termination has begun, write no events. A termination that begins
	// after this check can still be followed by the events: the exit is claimed
	// when cleanup starts (SPEC §10.2), so the two may overlap.
	if pidfile.ending() {
		if hookConditionEnding != nil {
			hookConditionEnding()
		}
		pidfile.wait()
	}
	// Stop forwarding first, so stdin input that arrives after the cutoff is not
	// forwarded. Event writes do not block (warnings are asynchronous); the
	// cleanup after them can wait on bounded stderr diagnostics (up to 200 ms each).
	stream.stop()
	emitCutoffEvents(emitter)
	if hookCutoffEventsWritten != nil {
		hookCutoffEventsWritten()
	}
	return exitResult{status: exitOK}
}

func initialConditionSatisfaction(plan cli.Plan, startedAt time.Time, clock runtimeClock, checkFiles bool) bool {
	satisfied := initialConditionStates(plan, startedAt, clock, checkFiles)
	return conditionPlanSatisfied(plan, satisfied)
}

func initialConditionStates(plan cli.Plan, startedAt time.Time, clock runtimeClock, checkFiles bool) []bool {
	satisfied := make([]bool, len(plan.Conditions))
	for index, spec := range plan.Conditions {
		if spec.Kind == cli.FileKind && !checkFiles {
			satisfied[index] = false
			continue
		}
		satisfied[index] = conditionAlreadySatisfied(spec, startedAt, clock)
	}
	return satisfied
}

func conditionPlanSatisfied(plan cli.Plan, satisfied []bool) bool {
	for _, group := range plan.Groups {
		complete := true
		for _, index := range group {
			if !satisfied[index] {
				complete = false
				break
			}
		}
		if complete {
			return true
		}
	}
	return false
}

func conditionAlreadySatisfied(spec cli.ConditionSpec, startedAt time.Time, clock runtimeClock) bool {
	switch spec.Kind {
	case cli.DurationKind:
		return spec.Duration <= 0 || clock.now().Sub(startedAt) >= spec.Duration
	case cli.DateTimeKind:
		return !spec.Deadline.After(clock.now())
	case cli.FileKind:
		// Match polling: stat errors leave this condition unsatisfied so
		// another --or group can still trigger.
		regular, _ := isRegularFile(spec.Path)
		return regular
	}
	return false
}

func buildConditionTree(plan cli.Plan, startedAt time.Time, clock runtimeClock, initialSatisfied []bool) (condition.Condition, error) {
	runtime := condition.Runtime{
		Now:          clock.now,
		NewTimer:     clock.newTimer,
		PollInterval: filePollInterval,
	}
	options := []condition.Option{
		condition.WithRuntime(runtime),
		condition.WithStartTime(startedAt),
	}
	leaves := make([]condition.Condition, len(plan.Conditions))
	for index, spec := range plan.Conditions {
		switch spec.Kind {
		case cli.DurationKind, cli.DateTimeKind, cli.FileKind, cli.SignalKind:
		default:
			return nil, fmt.Errorf("unsupported condition kind %q", spec.Kind)
		}
		id := spec.ID
		if initialSatisfied[index] {
			// Initial observations are latched before monitors start; represent
			// them as a typed one-shot leaf so a source changing during setup
			// cannot erase an already satisfied AND member.
			leaves[index] = condition.NewDuration(id, 0, condition.WithRuntime(runtime))
			continue
		}
		switch spec.Kind {
		case cli.DurationKind:
			leaves[index] = condition.NewDuration(id, spec.Duration, options...)
		case cli.DateTimeKind:
			leaves[index] = condition.NewDateTime(id, spec.Deadline, options...)
		case cli.FileKind:
			leaves[index] = condition.NewFile(id, spec.Path, options...)
		case cli.SignalKind:
			leaves[index] = condition.NewSignal(id, spec.Signal, options...)
		}
	}

	groups := make([]condition.Condition, 0, len(plan.Groups))
	for index, members := range plan.Groups {
		children := make([]condition.Condition, 0, len(members))
		for _, member := range members {
			children = append(children, leaves[member])
		}
		if len(children) == 1 {
			groups = append(groups, children[0])
		} else {
			groups = append(groups, condition.And(fmt.Sprintf("and:%d", index), children...))
		}
	}
	if len(groups) == 1 {
		return groups[0], nil
	}
	return condition.Or("or:root", groups...), nil
}

// copyResult maps the result of the stream copy to an exit status. A nil error
// is EOF; a downstream disconnect exits 0 without a diagnostic (SPEC §4, §10.2).
func copyResult(err error) exitResult {
	if err == nil {
		return exitResult{status: exitOK}
	}
	if isDownstreamFailureSilent(err) {
		return exitResult{status: exitOK}
	}
	return exitResult{status: exitCopyError, diagnostic: err}
}

// isDownstreamFailureSilent reports whether err is a write failing with EPIPE
// (where recognized, see isDownstreamDisconnect): the reader of stdout went
// away, a normal way for a filter to end (interface spec C5, SPEC D-3), so it
// exits 0 silently. An EPIPE from reading stdin is not that, so read errors
// are excluded.
func isDownstreamFailureSilent(err error) bool {
	var inputErr *inputError
	return isDownstreamDisconnect(err) && !errors.As(err, &inputErr)
}

// reportFailure maps a failure of a meta-information output to its exit status
// and writes the diagnostic.
func reportFailure(errOut io.Writer, err error) int {
	if isDownstreamFailureSilent(err) {
		return exitOK
	}
	writeDiagnostic(errOut, err)
	return exitCopyError
}

// inputError marks a failure that came from reading stdin, so that the single
// error forwardStream returns can be told apart from an output write failure.
type inputError struct{ err error }

func (e *inputError) Error() string { return e.err.Error() }
func (e *inputError) Unwrap() error { return e.err }

// streamState records that forwarding stopped. A nil *streamState is never
// stopped (in-process callers that have no copy loop).
type streamState struct{ flag atomic.Bool }

func (s *streamState) stop() {
	if s != nil {
		s.flag.Store(true)
	}
}

func (s *streamState) stopped() bool { return s != nil && s.flag.Load() }

// hookInputRead is a test-only injection point (nil in production). It runs
// after every read of stdin returned, before the stop state is checked.
var hookInputRead func()

// hookBeforeInputRead is a test-only injection point (nil in production). It runs
// after the stop state was checked and immediately before each read of stdin,
// so a test can tell that a Read is about to be pending.
var hookBeforeInputRead func()

// hookCutoffEventsWritten is a test-only injection point (nil in production).
// It runs after the cutoff events of a condition that holds while the stream is
// forwarded were written, before the exit path removes the PID file.
var hookCutoffEventsWritten func()

// forwardStream copies src to dst until EOF, an error or stopped reports true.
// It replaces io.Copy so that forwarding can end at the cutoff: the exit path
// stops forwarding before it cleans up, and that cleanup can wait on bounded
// stderr diagnostics, so a Read that is already pending must not be able to
// forward input that arrived after the cutoff (SPEC §4-5).
// stopped is checked before each Read and again before bytes returned by a
// pending Read are written; those bytes are then dropped. A Write that has
// already started may complete or be partial. Read errors other than io.EOF
// are wrapped in *inputError; write errors are returned as they are. A nil
// return means EOF or a stop.
func forwardStream(dst io.Writer, src io.Reader, stopped func() bool) error {
	buf := make([]byte, 32*1024)
	for {
		if stopped() {
			return nil
		}
		if hookBeforeInputRead != nil {
			hookBeforeInputRead()
		}
		n, readErr := src.Read(buf)
		if hookInputRead != nil {
			hookInputRead()
		}
		for written := 0; written < n; {
			if stopped() {
				return nil
			}
			w, err := dst.Write(buf[written:n])
			if w < 0 || w > n-written {
				w = 0
				if err == nil {
					err = errors.New("invalid write result")
				}
			}
			written += w
			if err != nil {
				return err
			}
			if w == 0 {
				return io.ErrShortWrite
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				return nil
			}
			return &inputError{err: readErr}
		}
	}
}
