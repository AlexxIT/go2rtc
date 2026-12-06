package exec

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/exec"
	"github.com/stretchr/testify/require"
)

func TestProcessOptions(t *testing.T) {
	for _, test := range []struct {
		query string
		sig   os.Signal
		grace time.Duration
	}{
		{"", os.Kill, 5 * time.Second},
		{"killsignal=0&killtimeout=0", os.Kill, 5 * time.Second},
		{"killsignal=-1", os.Kill, 5 * time.Second},
		{"killsignal=invalid&killtimeout=invalid", os.Kill, 5 * time.Second},
		{"killsignal=15", syscall.Signal(15), 5 * time.Second},
		{"killsignal=15&killtimeout=2", syscall.Signal(15), 2 * time.Second},
		{"killsignal=15&killtimeout=-1", syscall.Signal(15), -time.Second},
		{"killtimeout=250ms", os.Kill, 250 * time.Millisecond},
		{"killtimeout=0s", os.Kill, 5 * time.Second},
		{"killtimeout=-250ms", os.Kill, -250 * time.Millisecond},
	} {
		t.Run(test.query, func(t *testing.T) {
			query, err := url.ParseQuery(test.query)
			if err != nil {
				t.Fatal(err)
			}
			opt := processOptions(query)
			if opt.KillSignal != test.sig || opt.KillTimeout != test.grace {
				t.Fatalf("got signal %v, timeout %v; want %v, %v", opt.KillSignal, opt.KillTimeout, test.sig, test.grace)
			}
		})
	}
}

func TestIOTimeout(t *testing.T) {
	for _, test := range []struct {
		value string
		want  time.Duration
	}{
		{"", core.ConnDeadline},
		{"0", core.ConnDeadline},
		{"0s", core.ConnDeadline},
		{"invalid", core.ConnDeadline},
		{"2", 2 * time.Second},
		{"250ms", 250 * time.Millisecond},
		{"-1", -time.Second},
	} {
		t.Run(test.value, func(t *testing.T) {
			if got := ioTimeout(url.Values{"timeout": {test.value}}); got != test.want {
				t.Fatalf("timeout = %v, want %v", got, test.want)
			}
		})
	}
}

func TestPipeProbeTimeout(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	require.NoError(t, err)

	source := fmt.Sprintf(
		`exec:"%s" -test.run=^TestPipeHelperProcess$ -- sleep#starttimeout=1#timeout=100ms`,
		exe,
	)

	ts := time.Now()
	prod, err := execHandle(source)
	elapsed := time.Since(ts)

	require.Nil(t, prod)
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)
	require.ErrorContains(t, err, "exec: timeout")
	require.ErrorContains(t, err, "startup stalled")
	require.GreaterOrEqual(t, elapsed, time.Second)
	require.Less(t, elapsed, 10*time.Second)
}

func TestPipeProbeError(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	require.NoError(t, err)

	source := fmt.Sprintf(
		`exec:"%s" -test.run=^TestPipeHelperProcess$ -- garbage#starttimeout=10`,
		exe,
	)

	prod, err := execHandle(source)

	require.Nil(t, prod)
	require.ErrorContains(t, err, "exec/pipe:")
}

func TestPipeProducerEOF(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	require.NoError(t, err)

	// A process may close stdout but continue running. Start must reap it
	// before returning to streams, even if Stop has not been called yet.
	for _, timeout := range []string{"0", "-1"} {
		t.Run(timeout, func(t *testing.T) {
			t.Parallel()

			source := fmt.Sprintf(`exec:"%s" -test.run=^TestPipeHelperProcess$ -- eof#starttimeout=%s`, exe, timeout)
			prod, err := execHandle(source)
			require.NoError(t, err)
			p := prod.(*pipeProducer)
			defer p.Stop()

			err = p.Start()
			require.ErrorIs(t, err, io.EOF)
			select {
			case <-p.process.Done():
			default:
				t.Fatal("process was not reaped before Start returned")
			}
		})
	}
}

func TestPipeProducerExitError(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	require.NoError(t, err)

	source := fmt.Sprintf(`exec:"%s" -test.run=^TestPipeHelperProcess$ -- exit-error#starttimeout=5`, exe)
	prod, err := execHandle(source)
	require.NoError(t, err)
	defer prod.Stop()

	// The child's final diagnostic output must be available after EOF.
	err = prod.Start()
	require.ErrorContains(t, err, "pipe test failure")
}

func TestPipeProducerStop(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	require.NoError(t, err)

	source := fmt.Sprintf(`exec:"%s" -test.run=^TestPipeHelperProcess$ -- mjpeg#starttimeout=1#timeout=-1`, exe)
	prod, err := execHandle(source)
	require.NoError(t, err)
	p := prod.(*pipeProducer)
	defer p.Stop()

	// The wrapper must preserve metadata and JSON output of the demuxer.
	require.Equal(t, fmt.Sprintf(`exec:"%s" -test.run=^TestPipeHelperProcess$ -- mjpeg`, exe), prod.(core.Info).GetSource())
	b, err := json.Marshal(prod)
	require.NoError(t, err)
	require.Contains(t, string(b), `"protocol":"pipe"`)
	require.Contains(t, string(b), `"format_name":"mjpeg"`)

	done := make(chan error, 1)
	go func() { done <- p.Start() }()

	// The child is silent after its header. The startup deadline must have
	// been cleared, and the streaming timeout is disabled.
	select {
	case err := <-done:
		t.Fatalf("stream ended before Stop: %v", err)
	case <-time.After(1200 * time.Millisecond):
	}

	require.NoError(t, p.Stop())
	select {
	case <-p.process.Done():
	default:
		t.Fatal("process was not reaped before Stop returned")
	}
	select {
	case err := <-done:
		if err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("unexpected read result: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("read blocked after Stop")
	}
}

// The streaming timeout starts on the first blocking read, not during
// probing or while the producer is waiting for its first consumer.
func TestPipeProducerReadTimeout(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	require.NoError(t, err)

	source := fmt.Sprintf(`exec:"%s" -test.run=^TestPipeHelperProcess$ -- delayed#starttimeout=10#timeout=250ms`, exe)
	prod, err := execHandle(source)
	require.NoError(t, err)
	p := prod.(*pipeProducer)
	defer p.Stop()

	time.Sleep(300 * time.Millisecond)
	started := time.Now()
	done := make(chan error, 1)
	go func() { done <- p.Start() }()

	select {
	case err = <-done:
		require.ErrorIs(t, err, os.ErrDeadlineExceeded)
		require.GreaterOrEqual(t, time.Since(started), 250*time.Millisecond)
	case <-time.After(5 * time.Second):
		t.Fatal("read timeout did not stop the producer")
	}
	select {
	case <-p.process.Done():
	default:
		t.Fatal("process was not reaped before Start returned")
	}
}

// Several successful reads can span more than one timeout period. Each
// read must get a fresh deadline instead of reusing the first one.
func TestPipeReaderRefresh(t *testing.T) {
	t.Parallel()

	process, err := exec.Start([]string{os.Args[0], "-test.run=^TestPipeHelperProcess$", "--", "paced"}, exec.Options{
		Stdout: true, KillSignal: os.Kill,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = process.Close()
		_ = process.Wait()
	}()

	// Wait for the child to start before measuring read deadlines.
	if err = process.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 1)
	if _, err = io.ReadFull(process, b); err != nil {
		t.Fatal(err)
	}
	reader := core.NewTimeoutReader(process, time.Second)
	for i := 0; i < 5; i++ {
		if _, err = io.ReadFull(reader, b); err != nil || b[0] != 'x' {
			t.Fatalf("read %d: %q, %v", i, b, err)
		}
	}
}

// TestPipeHelperProcess acts as a cross-platform exec source.
func TestPipeHelperProcess(t *testing.T) {
	args := os.Args
	if len(args) < 3 || args[len(args)-2] != "--" {
		return
	}

	switch args[len(args)-1] {
	case "sleep":
		_, _ = os.Stderr.WriteString("startup stalled")
		time.Sleep(time.Minute)
	case "garbage":
		_, _ = os.Stdout.WriteString("garbage-not-a-stream")
	case "paced":
		_, _ = os.Stdout.WriteString("x")
		for i := 0; i < 5; i++ {
			time.Sleep(300 * time.Millisecond)
			_, _ = os.Stdout.WriteString("x")
		}
	case "eof", "mjpeg", "exit-error", "delayed":
		if args[len(args)-1] == "delayed" {
			time.Sleep(500 * time.Millisecond)
		}
		_, _ = os.Stdout.Write([]byte{0xFF, 0xD8, 0xFF, 0xDB})
		switch args[len(args)-1] {
		case "eof":
			_ = os.Stdout.Close()
		case "exit-error":
			_, _ = os.Stderr.WriteString("pipe test failure")
			os.Exit(7)
		}
		time.Sleep(time.Minute)
	default:
		os.Exit(1)
	}

	os.Exit(0)
}
