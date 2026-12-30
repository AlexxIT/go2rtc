# exec

A small wrapper around Go's `os/exec` for running external processes with
streaming input and output, I/O deadlines, stderr capture and optional process
termination. Designed for long-running media producers and consumers such as
FFmpeg, but not tied to any particular application or media format.

## Features

- Independently owned stdin and stdout pipes. Buffered stdout remains readable
  after the process exits, unlike `os/exec.Cmd.StdoutPipe` after `Cmd.Wait`.
- Absolute read and write deadlines, with a timer-based fallback for pipes
  without native deadline support.
- A bounded, thread-safe stderr buffer that retains the last 4 KiB, with
  optional forwarding to an external writer.
- Repeatable `Wait`, a `Done` channel and concurrent-safe lifecycle operations.
- Opt-in termination with an optional initial signal and delayed forced kill.
- Linux process group supervision when termination is enabled.

## Usage

```go
import (
    "io"
    "os"
    "time"

    "github.com/AlexxIT/go2rtc/pkg/exec"
)
```

Start a process, read its stdout and wait for its exit:

```go
func readOutput(args []string) ([]byte, error) {
    p, err := exec.Start(args, exec.Options{
        Stdout:     true,
        KillSignal: os.Kill,
    })
    if err != nil {
        return nil, err
    }
    defer p.Close()

    if err := p.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
        return nil, err
    }

    b, err := io.ReadAll(p)
    if err != nil {
        return b, err
    }
    return b, p.Wait()
}
```

`Start` takes an executable and its arguments, not a shell command. To use
shell syntax, invoke the shell explicitly. Enable `Stdin` to write to the
child, `Stdout` to read from it, or both for bidirectional streaming. Disabled
streams are connected to the null device.

## Termination

Termination is opt-in. The zero value of `Options` does not send signals or
schedule a forced kill. `KillSignal` and `KillTimeout` are independent:

| `KillSignal` | `KillTimeout` | Behavior on abort |
| --- | --- | --- |
| `nil` | `0` | Close media pipes; let the process exit on its own |
| `nil` | Positive | Close media pipes; force a kill after the delay if needed |
| Soft signal (e.g. `syscall.SIGTERM` on Unix) | `0` | Request termination without timed escalation |
| Soft signal | Positive | Request termination, then force a kill after the delay if needed |
| `os.Kill` | Any | Force termination immediately |

A negative timeout has the same meaning as zero. Use `nil`, not a numeric
signal zero, to disable the initial signal portably. A failed initial signal
can fall back to an immediate kill even if timed escalation is disabled.

For example, to give a Unix process five seconds to shut down gracefully:

```go
opt := exec.Options{
    Stdout:      true,
    KillSignal:  syscall.SIGTERM, // import "syscall"
    KillTimeout: 5 * time.Second,
}
```

`Close` and I/O deadline failures both request termination according to these
options. The timeout starts at the termination request, not at process launch.
There is no implicit runtime limit or default signal grace period. Closing pipes
may itself cause a child to exit (for example, on stdin EOF or a broken stdout
pipe), even when no signals are sent by this package.

Applications that must stop unresponsive processes should explicitly enable
forced termination. Application-specific defaults belong in the caller, not
in this package.

## Process lifecycle

| Method | Behavior |
| --- | --- |
| `Start(args, opt)` | Launches a child and starts a background waiter |
| `Read` / `Write` | Reads stdout / writes stdin; the corresponding pipe must be enabled |
| `CloseStdin()` | Closes stdin to deliver EOF without requesting termination or closing stdout |
| `Close()` | Requests termination according to options and closes both media pipes; safe to call repeatedly |
| `Done()` | Returns a channel closed after the child is reaped and stderr cleanup finishes |
| `Wait()` | Waits for `Done` and returns the recorded result; safe to call repeatedly |
| `Stderr()` | Returns a snapshot of the last 4 KiB of stderr |

Always call `Close`, even after `Wait`, to release caller-owned pipes. To retain
remaining stdout, read it before closing the process. `Done` does not imply
that stdout has been consumed. Drain stdout concurrently with `Wait` if the
child may block on a full pipe. For bidirectional streaming, read and write
concurrently when necessary to avoid pipe deadlocks.

`Close` does not wait for the signal grace period; use `Wait` to join the
process. On an intentional `Close` with a soft `KillSignal` (`!= nil` and
`!= os.Kill`) and native pipe deadlines, stdout is unblocked immediately with
`os.ErrClosed` and drained in the background until EOF or process exit so the
child can finish graceful shutdown without hitting `SIGPIPE` or blocking on a
full pipe buffer. With `KillSignal == nil`, `os.Kill`, an I/O deadline timeout,
or pipes without native deadlines, both media pipes are closed immediately.
Closing a blocked pipe can itself block on platforms without native pipe
deadlines. Without forced termination, `Wait` can block indefinitely if the
child does not exit.

`Wait` reports the exit error, the first abort cause (such as an I/O deadline),
or nil on success or intentional close. Errors from process waiting or resource
cleanup take precedence over cancellation. One reader and one writer may run
concurrently with `Close`, `Wait` and deadline setters.

## I/O deadlines

```go
p.SetReadDeadline(time.Now().Add(15 * time.Second))
p.SetWriteDeadline(time.Now().Add(15 * time.Second))
p.SetDeadline(time.Time{}) // clear deadlines on all enabled pipes
```

Deadlines are absolute and remain active across successful I/O operations.
To implement an idle timeout, renew the relevant deadline before each operation.
A zero `time.Time` disables a deadline. An expired deadline while idle is
observed on the next I/O operation; it is not an independent process timer.

An I/O deadline error (`os.ErrDeadlineExceeded`, detectable with `errors.Is`)
is terminal: both media pipes are closed and the configured termination policy
is triggered. EOF and ordinary I/O errors do not automatically abort the process.
Native file deadlines are preferred; otherwise a timer closes the pipes to
interrupt blocked I/O, subject to the platform's pipe behavior.

## Stderr

Stderr is drained independently of the media pipes. `Options.Stderr` can forward
all diagnostic output to an `io.Writer` while the internal buffer retains only
the last 4 KiB. Writer errors do not interrupt stderr capture. The writer must
return promptly and must not call `Wait` on the same process.

The underlying `os/exec.Cmd.WaitDelay` is set to one second to bound stderr
pipe cleanup after child exit, for example when a descendant inherits stderr.
This is separate from `KillTimeout` and does not limit the child's runtime.
It cannot interrupt a blocked external stderr writer.

## Platform behavior

On Linux, if `KillSignal != nil` or `KillTimeout > 0`, the child starts in a
private process group. Signals can reach descendants that remain in that group.
`Pdeathsig` also requests SIGTERM for the child if the creating OS thread dies.
On natural exit, the supervisor kills remaining group members. During timed
escalation it keeps the group leader unreaped until all group signals have been
sent, even if the leader exits early. `waitid` with `WNOWAIT` prevents PID reuse
before group signaling completes. A supervision failure falls back to killing
and reaping the direct child.

On other platforms, only the direct child is supervised. Unsupported signals
(e.g. Unix soft signals on Windows) fall back to a forced kill. Descendants may
outlive their parent or retain inherited pipes. On any platform, disabled
termination provides no guarantee that a child exits; Linux group supervision
and `Pdeathsig` are also disabled in that mode. Processes that leave the Linux
process group are not guaranteed to be cleaned up.

## Tests

```sh
go test -race ./pkg/exec
```

The tests exercise process lifecycle, stdout retention, stderr capture, I/O
deadlines, termination options and Linux process group cleanup.
