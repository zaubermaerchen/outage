# outage

> Convert external events into broken pipes.

`outage` forwards a byte stream until an external event tells it to exit. Put it
between a producer and consumer when the middle process should stop promptly on
USR1 or USR2 and let the resulting pipe closure propagate naturally upstream.

## Related pipeline tools

In a conventional Unix pipeline, a pipe primarily carries data from one process
to another. Pipe-driven software also gives meaning to the flow itself. The
small, composable tools below make that flow observable and controllable without
needing to understand the contents of the data being transferred.

External conditions or signals can control flow, while flow and lifecycle
transitions can drive other behavior, such as hooks or notifications. The
presence, absence, and transitions of flow can themselves act as signals. Each
tool has a distinct role; they do not all provide every capability.

An electrical circuit is a useful mental image for this interaction between
flow and signals, rather than a strict model of Unix pipes.

| Tool | Role |
| --- | --- |
| [khsier](https://github.com/zaubermaerchen/khsier) | Observe flow and lifecycle transitions |
| [pipewisp](https://github.com/zaubermaerchen/pipewisp) | React to lifecycle transitions |
| [dam](https://github.com/zaubermaerchen/dam) | Hold flow until release conditions are satisfied |
| [outage](https://github.com/zaubermaerchen/outage) | Cut flow when a condition is triggered |
| [sluice](https://github.com/zaubermaerchen/sluice) | Switch flow between open and closed states |

## Usage

```sh
producer | outage signal:USR1 | consumer
```

`signal:SIGUSR1` is an equivalent, case-sensitive alias:

```sh
producer | outage signal:SIGUSR1 | consumer
```

USR2 is also supported, with `signal:SIGUSR2` as its equivalent, case-sensitive
alias:

```sh
producer | outage signal:USR2 | consumer
producer | outage signal:SIGUSR2 | consumer
```

Multiple conditions can be combined in one positional condition group with the
exact separator ` && `:

```sh
producer | outage 'signal:USR1 && file:/tmp/foo' | consumer
```

Every condition must occur before `outage` exits. Once a condition occurs it is
latched for the lifetime of the process, so the conditions do not need to occur
simultaneously. The separator is the literal ASCII space-ampersand-ampersand-
space sequence; operands are not trimmed. Quote the complete expression so the
shell passes it as one positional argument. An expression containing a leading,
trailing, or consecutive separator is invalid. Paths containing the exact
separator cannot be represented.

Use `--or` (or `--or=CONDITION`) between alternative condition groups. `outage`
exits when any group is satisfied:

```sh
producer | outage 'signal:USR1 && file:/tmp/foo' --or duration:30s | consumer
```

To exit when a path resolves to a regular file, use a positional file event:

```sh
producer | outage file:/tmp/foo | consumer
```

The file event triggers immediately when `/tmp/foo` already resolves to a
regular file. Otherwise, `outage` polls for the path while continuing to
forward stdin to stdout. A symlink to a regular file triggers the event;
directories, dangling symlinks, and other non-regular paths do not. Stat errors,
including missing paths, non-directory parents, and permission errors, leave
the condition unsatisfied; `outage` keeps polling without reporting the error,
and an alternative `--or` condition can still trigger. The path after the first
`file:` prefix is passed through unchanged.

To exit after a duration, use a positional duration event:

```sh
producer | outage duration:30s | consumer
```

The value follows Go's duration syntax, such as `500ms` or `1m30s`, and is
measured from the start of the `outage` process. A zero duration exits
immediately without reading stdin. While a positive duration is pending,
`outage` forwards stdin to stdout; when it elapses, `outage` exits without
waiting for EOF or draining the remaining input. Empty, malformed, and
negative duration values are argument errors.

To exit at a local wall-clock time, use a positional datetime event:

```sh
producer | outage datetime:2026-09-03T18:00 | consumer
```

The accepted timezone-less forms are `YYYY-MM-DDTHH:MM` and
`YYYY-MM-DDTHH:MM:SS`; omitted seconds mean `00`. RFC3339 forms with an
explicit numeric offset or `Z` are also accepted, but seconds are required, for
example `YYYY-MM-DDTHH:MM:SS+09:00` or `YYYY-MM-DDTHH:MM:SSZ`. Timezone-less
values are interpreted in the local timezone captured when `outage` starts;
explicit timezone values identify their absolute instant directly. Datetimes
are monitored immediately, without waiting for stdin. A datetime that has
already been reached exits without reading stdin. Local times skipped by a
daylight-saving transition are invalid; when a local time occurs twice, the
earlier absolute occurrence is selected. IANA timezone names, fractional
seconds, and other formats are invalid. While a future datetime is pending,
stdin is forwarded to stdout; when it is reached, `outage` exits without waiting
for EOF or draining remaining input.

Normal forwarding:

```text
producer ──bytes──> outage ──same bytes──> consumer
```

After `outage` receives USR1:

```text
producer ──later write──> [outage stdin endpoint closed]
                         outage exits 0
consumer <──EOF───────── [outage stdout endpoint closed]
```

During normal operation, `outage` forwards stdin to stdout byte-for-byte. EOF,
including empty input, completes normally after all data already read has been
forwarded.

On USR1, `outage` itself exits with status 0 without waiting for EOF or draining
the remaining stdin. Delivery of data still in flight is not guaranteed.
USR2 has the same termination semantics.
Diagnostics are written to stderr. Stdin or stdout I/O errors exit with status
1; invalid normal-operation arguments exit with status 2.

On Unix-like systems, a downstream disconnect (a stdout write failing with
`EPIPE`) is a normal way to end: `outage` exits with status 0 without a
diagnostic and writes no events, and it is never killed by SIGPIPE. This also
applies to the output of `--help`, `--version`, and `--describe`. An `EPIPE`
while reading stdin is still an input error (status 1). On Windows and other
platforms, a stdout write failure keeps exiting with status 1 and a diagnostic.

For machine-readable lifecycle observations, pass an inherited observation
descriptor with `--events-fd N` (or `--events-fd=N`), where `N` is between 3 and 2147483647.
On Unix, `N` must be a writable pipe, FIFO, or socket that already has
`O_NONBLOCK` set. On Windows, it must be a writable pipe handle whose
`PIPE_NOWAIT` mode is already set and can be verified. `outage` validates the
descriptor and its write access before reading stdin and exits with status 2
when it is unsupported or unverifiable.

The following illustrative pipeline assumes a Unix supervisor has already
installed and configured a nonblocking pipe on FD 3 before starting `outage`:

```sh
producer | outage --events-fd 3 duration:30s | consumer
```

The supervisor owns and configures the descriptor. `outage` duplicates it for
its own writes. It never closes the caller's descriptor or changes its status
flags (such as `O_NONBLOCK`); on Unix-like systems it marks the descriptor
close-on-exec within outage's own process, and the
caller must keep the required nonblocking or `PIPE_NOWAIT` mode while `outage`
runs. Regular files, devices, read-only pipe handles, blocking descriptors,
and unverifiable handles are rejected because event delivery must not block
the primary stream. The Windows write-access probe duplicates and closes a
narrow handle without writing an event.

The descriptor receives JSONL records containing only `event` and an observation
`timestamp` in UTC RFC3339Nano format. When a condition causes the cutoff, the
records are emitted in this order:

```json
{"event":"condition-triggered","timestamp":"2026-09-14T12:00:00Z"}
{"event":"stream-cutoff","timestamp":"2026-09-14T12:00:00Z"}
```

Event output is optional and does not change the stdin-to-stdout data path. If
the descriptor mode changes, the consumer is unavailable, or an event write
fails or is short, outage warns once on stderr where possible, disables
further event output, and continues normal processing. A short write may leave
an incomplete final JSONL record. The descriptor remains owned by the caller.

## `--pidfile`

`--pidfile PATH` and `--pidfile=PATH` write the process ID of `outage` to `PATH`
so that a supervisor or script can send `outage` its control signals
(`signal:USR1`, `signal:USR2`) and stop it. The file is created with
[lapid](https://github.com/zaubermaerchen/lapid), which links a fully written
file into place and never overwrites an existing one, and is removed when
`outage` exits. `PATH` is resolved to an absolute path at startup, so a later
change of the working directory cannot move it. Use `--pidfile=PATH` for a
`PATH` that looks like an option. The option may be given once, and an empty
`PATH` is an error. It is available on Unix-like systems only; elsewhere
`--pidfile` is a startup validation error (exit status 2).

Precondition: the directory that holds the PID file must be writable only by the
user that runs `outage` and by root. `outage` removes the file only if it is
still the one it created, but that check and the removal are not atomic, so
another user who can write to the directory could replace the file in between.
Use a private directory such as one created by systemd's `RuntimeDirectory=`,
`/run` (for a service), or `$XDG_RUNTIME_DIR` (for a user), not a shared one
such as `/tmp`.

`outage` exits on its own at the end of its input (and as soon as a condition is
satisfied), so a script that wants to send it a signal needs an input that stays
open. The example below uses a FIFO that the script holds open itself; a real
producer would write to file descriptor 3. It uses a fresh directory per run, so
a file left by an earlier run can neither be mistaken for this run's file nor
hide a startup failure. `mktemp -d` creates a directory that only the current
user can write to, and the example stops if it fails. The script waits until
the PID file exists or `outage` has exited (for example with status 2). It sends
the signal only in the first case and exits with `outage`'s status:

```sh
dir=$(mktemp -d) || exit 1
mkfifo "$dir/in" || { rm -rf "$dir"; exit 1; }
exec 3<>"$dir/in"
outage --pidfile "$dir/outage.pid" signal:USR1 <"$dir/in" 3>&- >output.log &
job=$!
while [ ! -e "$dir/outage.pid" ] && kill -0 "$job" 2>/dev/null; do sleep 0.1; done
[ -e "$dir/outage.pid" ] && kill -USR1 "$job"
wait "$job"
status=$?
exec 3>&-
rm -rf "$dir"
exit "$status"
```

The PID in the file is the PID of `outage`, here also available as `$!`.
Opening the FIFO for reading and writing with `<>` does not block (a Linux, BSD,
and macOS behavior that POSIX leaves unspecified), and the script's descriptor 3
keeps the input from reaching end of file, so once the PID file exists the PID
still belongs to `outage`. `3>&-` closes that descriptor in `outage` itself:
otherwise `outage` would hold a write end of its own input, and closing the
script's descriptor would never produce end of file. The shell cannot close the gap between checking the file
and sending the signal completely: if `outage` ends in between anyway (for
example because of a termination signal from elsewhere), the shell reaps it and
the signal could reach a process that reused its PID.

Operational notes:

- The PID file appears only after `outage` has subscribed to its control
  signals, armed its timers, and probed its `file:` conditions, and before it
  reads standard input. Its existence therefore means `outage` is ready: send
  `USR1` or `USR2` only after the file exists, because an earlier signal is not
  received by `outage` and may terminate it by the default action.
- If a condition already holds at startup (for example `duration:0s` or an
  existing `file:` path), `outage` still creates the PID file, then removes it
  and exits 0 without reading stdin. A script must not insist on seeing the
  file: the loop above also stops when `outage` has exited.
- If a file already exists at `PATH`, or the file cannot be created, `outage`
  exits with status 2, writes nothing to stdout and no `--events-fd` events,
  and does not read stdin. An existing file is never overwritten. A file left
  behind by an `outage` that was killed with `SIGKILL` (or that crashed or lost
  power) is not cleaned up and must be removed before the next start.
- Do not trust the PID in a leftover file: the process ID may have been reused
  by an unrelated process. `outage` does not lock the file, check whether the
  recorded process is alive, or read it.
- The parent directory is not created; create it first. `outage` does not call
  `fsync`.
- The file is removed after a satisfied condition (after its `--events-fd`
  events), at the end of input, when the reader of stdout goes away, and after
  a runtime error, before `outage` exits. If removal fails (for example because
  someone replaced or removed the file), `outage` writes a warning to stderr and
  keeps its exit status.
- With `--pidfile`, `outage` also catches `SIGTERM`, `SIGINT`, and `SIGHUP`. It
  removes the PID file without waiting for any stdin or stdout I/O, then
  re-raises the same signal, so a parent sees termination by that signal. Data
  that is still being written is discarded, and a warning written during this
  exit may be lost. Once termination has begun, `outage` writes no further
  `--events-fd` events; a condition and a termination signal that arrive at the
  same moment may still produce the cutoff events before the signal ends the
  process. A signal that was ignored
  when `outage` started (for example `SIGHUP` under `nohup`) stays ignored.
  Without `--pidfile`, `outage` catches none of these signals and the Go default
  applies, as before.
- `--pidfile` has no effect with `--help`, `--version`, or `--describe`.

## Machine-readable self-description

Use `--describe` to print one compact JSON object describing the current CLI,
stream interfaces, lifecycle state machine, and side effects:

```sh
outage --describe
```

`--describe` is standalone and exits without reading stdin, copying the stream,
starting condition monitoring, or opening an event descriptor. It reports the
same build version as `--version`. `--help` has priority if it appears with
`--describe`; other combinations with conditions, `--or`, `--events-fd`,
`--pidfile`, or `--version` are argument errors. The description uses schema version `1`;
consumers should preserve the meaning of existing fields and ignore unknown
fields so compatible additions can be introduced later. `side_effects` is
empty because stream cutoff is outage's core operation rather than an external
side effect.

The top-level `capabilities` field lists only the optional features that work on
the running platform: `{"pidfile":true,"events_fd":{"profile":"best-effort"}}`
on Unix-like systems, `{"events_fd":{"profile":"best-effort"}}` on Windows, and
`{}` on other platforms. `cli_schema` lists `--events-fd` and `--pidfile` on
every platform, whether or not they work there. The `eof` and `error` entries
of `state_machine` are lifecycle triggers, not `--events-fd` events (only
`condition-triggered` and `stream-cutoff` are; see `event_fd_events`).

## Guarantee boundary

`outage` does not discover the producer or send it SIGPIPE or any other signal.
Exiting closes the stdin pipe endpoint held by `outage`. A later upstream write
may result in SIGPIPE, EPIPE, or producer-specific behavior, depending on the OS
and the producer. Stopping the producer itself is not guaranteed.

## Command-line interface

- Normal operation requires one positional condition followed by zero or more
  `--or CONDITION` or `--or=CONDITION` alternatives. The CLI supports
  `signal:USR1` and `signal:USR2`, plus their case-sensitive
  `signal:SIGUSR1` and `signal:SIGUSR2` aliases. `file:<path>` exits when the
  path resolves to a regular file, waiting and forwarding stdin to stdout if it
  is not one yet.
  The path may be relative or absolute and may contain colons. `duration:<value>`
  exits after the Go duration value elapses, measured from process start.
  `datetime:YYYY-MM-DDTHH:MM[:SS]` exits when the local wall clock reaches the
  specified time, using the local timezone captured at startup. RFC3339 values
  with seconds and an explicit numeric offset or `Z` are also supported. Any
  of these conditions may be combined with the exact ` && ` separator inside one
  group; all group members are latched independently and must be satisfied
  before that group is complete. Groups are OR alternatives, so any complete
  group exits `outage`.
- `-h` and `--help` display help. A help token has highest priority wherever it
  appears in the argument list, even alongside invalid arguments or `--version`.
- `--describe` prints the standalone machine-readable self-description. Help
  still takes priority when both tokens appear.
- Standalone `--version` prints the version.
- `--pidfile PATH` (or `--pidfile=PATH`) writes the process ID to `PATH` and
  removes it on exit; see [`--pidfile`](#--pidfile).
- `--events-fd N` (or `--events-fd=N`) enables JSONL condition lifecycle events on inherited descriptor `N`; `N` must be between 3 and 2147483647 and the option may be specified only once. Unix requires a writable nonblocking pipe, FIFO, or socket; Windows requires a writable, verifiable `PIPE_NOWAIT` pipe handle. The descriptor is checked before stdin processing, remains owned by the caller, and runtime delivery failures disable further records while attempting one warning.

## Migrating to v0.6.0

- A downstream disconnect on Unix-like systems now exits with status 0 instead
  of 1, and no diagnostic is written. Scripts that treated status 1 as "the
  reader of stdout went away" should treat 0 as normal and rely on the
  upstream and downstream tools' own statuses (for example `pipefail`).
- The same applies to `--help`, `--version`, and `--describe` when their output
  hits a closed pipe: status 0 instead of 1. Other write errors still exit 1.
- Windows and other non-Unix platforms are unchanged: such write failures exit
  with status 1 and a diagnostic.
- SIGPIPE is now subscribed at the start of the process instead of being
  ignored after argument parsing, so a closed stderr cannot terminate `outage`
  during startup either.
- Diagnostics for startup errors (exit status 2) and for failures while running
  (exit status 1) are written with a bound of 200 ms, so a closed or full
  stderr no longer delays or changes the exit status.
- `--events-fd N` with `N` above 2147483647 is now a startup error (status 2).
  Earlier versions accepted values up to the platform's `int` limit.
- On Unix-like systems, the descriptor passed to `--events-fd` is now also
  marked close-on-exec (the duplicate already was). Its status flags, such as
  `O_NONBLOCK`, are still left unchanged.
- Platforms other than Unix-like systems and Windows (such as plan9, js/wasm,
  and wasip1) now build. Every invocation except `--help`, `--version`, and
  `--describe` exits with status 2 and a diagnostic there.
- New option `--pidfile PATH` (Unix-like systems only); see
  [`--pidfile`](#--pidfile) for the directory precondition and the
  termination-signal behavior. Only when `--pidfile` is given, `SIGTERM`,
  `SIGINT`, and `SIGHUP` are caught: `outage` removes the PID file and then ends
  by the same signal. Without it nothing changes.
- `--describe` has a new top-level `capabilities` field, and `cli_schema` now
  lists the `--pidfile` option (on every platform, whether or not it works
  there). Consumers that validate the exact set of top-level fields or options
  must accept these additions.

## Platform support

`--pidfile` is available on Unix-like systems only; on Windows and other
platforms it is a startup validation error (exit status 2).

USR1 and USR2 events are supported on the Unix systems covered by the
implementation, including Linux and macOS. Windows builds support help and
version output, portable polling for `file:<path>` events, and portable
`duration:<value>` and datetime events. Signal events remain unsupported on
Windows. On platforms other than Unix-like systems and Windows (for example
plan9, js/wasm, and wasip1), outage builds, but every invocation other than
`--help`, `--version`, and `--describe` exits with status 2.

## Installation

Install with Homebrew:

```sh
brew install zaubermaerchen/tap/outage
```

Alternatively, download the archive for your platform from
[GitHub Releases](https://github.com/zaubermaerchen/outage/releases), extract the
`.tar.gz` or `.zip` file, and place the `outage` binary in a directory on your
`PATH`.

## Release builds

Inject the release version at build time with Go's linker flags:

```sh
go build -ldflags "-X main.version=v0.5.2" ./cmd/outage
```

Starting with v0.4.1, release archives include a Linux ARMv6 build for
Raspberry Pi Zero, named `outage-${VERSION}-linux-armv6.tar.gz`.
