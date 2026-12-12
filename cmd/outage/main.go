package main

// This file validates command-line arguments and coordinates self-description,
// version output, event monitoring, and stream copying.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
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
  --version                 Print the version (standalone).
  -h, --help                Show this help.
Help options take priority over every other argument.
`

var version = "dev"

func main() {
	// G3: before anything can be written to stdout or stderr.
	subscribeSIGPIPE()
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, in io.Reader, out io.Writer, errOut io.Writer) int {
	return runWithClock(args, in, out, errOut, defaultRuntimeClock())
}

func runWithClock(args []string, in io.Reader, out io.Writer, errOut io.Writer, clock runtimeClock) int {
	if cli.HelpRequested(args) {
		if _, err := fmt.Fprint(out, helpText); err != nil {
			return reportFailure(errOut, err)
		}
		return exitOK
	}

	if describeRequested(args) {
		if len(args) != 1 {
			writeDiagnostic(errOut, fmt.Errorf("--describe cannot be combined with other arguments"))
			return exitArgError
		}
		if err := printDescription(out); err != nil {
			return reportFailure(errOut, err)
		}
		return exitOK
	}

	if cli.VersionRequested(args) {
		if _, err := fmt.Fprintf(out, "outage %s\n", version); err != nil {
			return reportFailure(errOut, err)
		}
		return exitOK
	}

	// Meta-information options are handled above; everything else needs a
	// supported platform (SPEC §2, §11.2 Q-6). Nothing has been read or written.
	if !platformSupported {
		writeDiagnostic(errOut, errors.New("outage is not supported on this platform"))
		return exitArgError
	}

	clock = clock.normalized()
	startedAt := clock.now()

	plan, err := cli.Parse(args, clock.location)
	if err != nil {
		writeDiagnostic(errOut, err)
		return exitArgError
	}
	var emitter *eventEmitter
	if plan.EventsFDSet {
		if err := validateEventDescriptor(plan.EventsFD); err != nil {
			writeDiagnostic(errOut, fmt.Errorf("invalid --events-fd %d: %w", plan.EventsFD, err))
			return exitArgError
		}
		emitter = newEventEmitterWithClock(plan.EventsFD, errOut, clock.now)
		if emitter == nil {
			return exitArgError
		}
		defer emitter.close()
	}
	initialSatisfied := initialConditionStates(plan, startedAt, clock, true)
	satisfied := conditionPlanSatisfied(plan, initialSatisfied)
	root, err := buildConditionTree(plan, startedAt, clock, initialSatisfied)
	if err != nil {
		writeDiagnostic(errOut, err)
		return exitArgError
	}
	monitorContext, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := root.Run(monitorContext, condition.Once)
	if satisfied {
		// Start every monitor before returning so alternative timers and signal
		// subscriptions are cleaned up by the deferred context cancellation.
		emitCutoffEvents(emitter)
		return exitOK
	}
	// Parsing and monitor setup can consume enough time for a deadline or
	// duration to become satisfied before stdin forwarding starts. Recheck the
	// typed conditions while no copy goroutine exists so an immediate event
	// cannot race an input error.
	select {
	case _, ok := <-events:
		if ok {
			emitCutoffEvents(emitter)
			return exitOK
		}
		return exitOK
	default:
	}
	satisfied = initialConditionSatisfaction(plan, startedAt, clock, false)
	if satisfied {
		emitCutoffEvents(emitter)
		return exitOK
	}

	copyDone := make(chan error, 1)
	go func() {
		_, err := io.Copy(out, inputErrorTagger{r: in})
		copyDone <- err
	}()

	return waitForCopyOrCondition(events, copyDone, emitter, errOut)
}

// waitForCopyOrCondition retains the original channel arbitration when event
// output is disabled. With event output enabled, it checks terminal input
// completion before selecting a condition event so copy/EOF outcomes are not
// suppressed when both channels become ready at the same time.
func waitForCopyOrCondition(events <-chan condition.Event, copyDone <-chan error, emitter *eventEmitter, errOut io.Writer) int {
	if emitter == nil {
		for {
			select {
			case _, ok := <-events:
				if !ok {
					return exitOK
				}
				return exitOK
			case err := <-copyDone:
				return copyResult(err, errOut)
			}
		}
	}

	select {
	case err := <-copyDone:
		return copyResult(err, errOut)
	default:
	}

	select {
	case _, ok := <-events:
		return handleConditionEvent(ok, copyDone, emitter, errOut)
	case err := <-copyDone:
		return copyResult(err, errOut)
	}
}

func handleConditionEvent(open bool, copyDone <-chan error, emitter *eventEmitter, errOut io.Writer) int {
	// A copy result may become ready while the condition event is being
	// selected. Check it before treating the event as a cutoff, including when
	// the condition stream has closed without an event.
	select {
	case err := <-copyDone:
		return copyResult(err, errOut)
	default:
	}
	if !open {
		return exitOK
	}
	emitCutoffEvents(emitter)
	return exitOK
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
func copyResult(err error, errOut io.Writer) int {
	if err == nil {
		return exitOK
	}
	return reportFailure(errOut, err)
}

// reportFailure maps a write or read failure to its exit status and writes
// the diagnostic. A write failing with EPIPE (where recognized, see
// isDownstreamDisconnect) means the reader of stdout went away, a normal way
// for a filter to end (interface spec C5, SPEC D-3): it exits 0 silently.
// An EPIPE from reading stdin is not that, so read errors are excluded.
func reportFailure(errOut io.Writer, err error) int {
	var inputErr *inputError
	if isDownstreamDisconnect(err) && !errors.As(err, &inputErr) {
		return exitOK
	}
	writeDiagnostic(errOut, err)
	return exitCopyError
}

// inputError marks a failure that came from reading stdin, so that io.Copy's
// single error return can be told apart from an output write failure.
type inputError struct{ err error }

func (e *inputError) Error() string { return e.err.Error() }
func (e *inputError) Unwrap() error { return e.err }

// inputErrorTagger wraps non-EOF read errors in *inputError. It forwards only
// Read, so io.Copy never sees the input as an *os.File and uses a plain
// read/write loop (no copy_file_range or splice); this keeps read errors
// distinguishable from write errors. io.EOF is passed through unwrapped.
type inputErrorTagger struct{ r io.Reader }

func (t inputErrorTagger) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err != nil && err != io.EOF {
		err = &inputError{err: err}
	}
	return n, err
}
