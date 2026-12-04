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

func TestPipeProbeTimeout(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)

	source := fmt.Sprintf(
		`exec:"%s" -test.run=^TestPipeHelperProcess$ -- sleep#starttimeout=1`,
		exe,
	)

	ts := time.Now()
	prod, err := execHandle(source)
	elapsed := time.Since(ts)

	require.Nil(t, prod)
	require.EqualError(t, err, "exec: timeout")
	require.GreaterOrEqual(t, elapsed, time.Second)
	require.Less(t, elapsed, 10*time.Second)
}

func TestPipeProbeError(t *testing.T) {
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
	exe, err := os.Executable()
	require.NoError(t, err)

	// A process may close stdout but continue running. Start must reap it
	// before returning to streams, even if Stop has not been called yet.
	for _, timeout := range []string{"0", "-1"} {
		t.Run(timeout, func(t *testing.T) {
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
	exe, err := os.Executable()
	require.NoError(t, err)

	source := fmt.Sprintf(`exec:"%s" -test.run=^TestPipeHelperProcess$ -- mjpeg#starttimeout=1`, exe)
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
	// been cleared, so this read cannot fail until Stop is called.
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

// TestPipeHelperProcess acts as a cross-platform exec source.
func TestPipeHelperProcess(t *testing.T) {
	args := os.Args
	if len(args) < 3 || args[len(args)-2] != "--" {
		return
	}

	switch args[len(args)-1] {
	case "sleep":
		time.Sleep(time.Minute)
	case "garbage":
		_, _ = os.Stdout.WriteString("garbage-not-a-stream")
	case "eof", "mjpeg", "exit-error":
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
