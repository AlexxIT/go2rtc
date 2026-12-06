package pcm

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/exec"
	"github.com/stretchr/testify/require"
)

func newTestBackchannel(t *testing.T, mode, timeout string) (*Backchannel, *core.Receiver) {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	d, err := time.ParseDuration(timeout)
	if timeout == "-1" {
		d, err = -time.Second, nil
	}
	require.NoError(t, err)
	args := []string{exe, "-test.run=^TestBackchannelHelperProcess$", "--", mode}
	process, err := exec.Start(args, exec.Options{Stdin: true, KillSignal: os.Kill})
	require.NoError(t, err)
	t.Cleanup(func() { _ = process.Close(); _ = process.Wait() })
	wr := &testProcessTransport{TimeoutWriter: core.NewTimeoutWriter(process, d), process: process, writing: make(chan struct{}, 1)}
	p, err := NewBackchannel(wr, "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Stop() })

	media := p.GetMedias()[0]
	codec := media.Codecs[0]
	require.Equal(t, core.CodecPCML, codec.Name)
	require.EqualValues(t, 16000, codec.ClockRate)
	track := core.NewReceiver(media, codec)
	require.NoError(t, p.AddTrack(media, codec, track))
	return p, track
}

func waitTestBackchannelResult(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("backchannel did not finish")
		return nil
	}
}

// The already running child receives audio and Start reports its normal exit.
func TestBackchannelWrite(t *testing.T) {
	p, track := newTestBackchannel(t, "read", "5s")
	require.Equal(t, "connected", p.Senders[0].State())
	require.Error(t, p.AddTrack(p.Medias[0], track.Codec, track))

	track.WriteRTP(&core.Packet{Payload: []byte("pcm test")})
	done := make(chan error, 1)
	go func() { done <- p.Start() }()
	require.NoError(t, waitTestBackchannelResult(t, done))
	require.NoError(t, p.Stop())

	b, err := json.Marshal(p)
	require.NoError(t, err)
	require.Contains(t, string(b), `"bytes_send":8`)
	require.NoError(t, p.Stop())
}

// A producer may be stopped even before a track has been selected.
func TestBackchannelStopBeforeAddTrack(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	process, err := exec.Start([]string{exe, "-test.run=^TestBackchannelHelperProcess$", "--", "sleep"}, exec.Options{Stdin: true, KillSignal: os.Kill})
	require.NoError(t, err)
	t.Cleanup(func() { _ = process.Close(); _ = process.Wait() })
	p, err := NewBackchannel(process, "")
	require.NoError(t, err)
	require.NoError(t, p.Stop())
	require.NoError(t, p.Start())
	select {
	case <-process.Done():
	default:
		t.Fatal("process was not reaped before Stop returned")
	}
	require.NoError(t, p.Stop())
}

// Stop after AddTrack but before Start must also release the child and sender.
func TestBackchannelStopBeforeStart(t *testing.T) {
	p, _ := newTestBackchannel(t, "sleep", "-1")
	require.NoError(t, p.Stop())
	require.NoError(t, p.Start())
	require.Equal(t, "closed", p.Senders[0].State())
	require.NoError(t, p.Stop())
}

// The child never reads stdin. A packet larger than the pipe buffer must
// time out, abort the process, and propagate the deadline error to Start.
func TestBackchannelWriteTimeout(t *testing.T) {
	p, track := newTestBackchannel(t, "sleep", "250ms")
	track.WriteRTP(&core.Packet{Payload: make([]byte, 4<<20)})
	done := make(chan error, 1)
	go func() { done <- p.Start() }()

	require.ErrorIs(t, waitTestBackchannelResult(t, done), os.ErrDeadlineExceeded)
	select {
	case <-p.Writer.(*testProcessTransport).process.Done():
	default:
		t.Fatal("process was not reaped before Start returned")
	}
	require.ErrorIs(t, p.Stop(), os.ErrDeadlineExceeded)
}

// A closed stdin is not necessarily a process exit. Even without a deadline,
// an ordinary write failure must terminate the child rather than leave Wait blocked.
func TestBackchannelWriteError(t *testing.T) {
	p, track := newTestBackchannel(t, "closed", "-1")
	done := make(chan error, 1)
	go func() { done <- p.Start() }()
	process := p.Writer.(*testProcessTransport).process
	require.Eventually(t, func() bool {
		return process.Stderr() == "stdin closed\n"
	}, 5*time.Second, 10*time.Millisecond)

	track.WriteRTP(&core.Packet{Payload: []byte("x")})
	require.NoError(t, waitTestBackchannelResult(t, done))
	require.NoError(t, p.Start())
	select {
	case <-process.Done():
	default:
		t.Fatal("process was not reaped after write error")
	}
}

// A process may exit independently of incoming audio. Preserve its stderr.
func TestBackchannelExitError(t *testing.T) {
	p, _ := newTestBackchannel(t, "exit-error", "-1")
	done := make(chan error, 1)
	go func() { done <- p.Start() }()
	require.ErrorContains(t, waitTestBackchannelResult(t, done), "backchannel test failure")
}

// Even without a write timeout, Stop must join the process and sender.
func TestBackchannelStop(t *testing.T) {
	p, track := newTestBackchannel(t, "sleep", "-1")
	track.WriteRTP(&core.Packet{Payload: make([]byte, 4<<20)})
	done := make(chan error, 1)
	go func() { done <- p.Start() }()
	wr := p.Writer.(*testProcessTransport)
	process := wr.process
	select {
	case <-wr.writing:
	case <-time.After(5 * time.Second):
		t.Fatal("sender did not begin writing")
	}

	stopped := make(chan error, 1)
	go func() { stopped <- p.Stop() }()
	require.NoError(t, waitTestBackchannelResult(t, stopped))
	_ = waitTestBackchannelResult(t, done) // Stop can interrupt a pending write.
	select {
	case <-process.Done():
	default:
		t.Fatal("process was not reaped before Stop returned")
	}
	require.Equal(t, "closed", p.Senders[0].State())
	require.NoError(t, p.Stop())
}

// Child processes exercise real stdin pipes without depending on FFmpeg.
func TestBackchannelHelperProcess(t *testing.T) {
	args := os.Args
	if len(args) < 3 || args[len(args)-2] != "--" {
		return
	}

	switch args[len(args)-1] {
	case "read":
		b := make([]byte, len("pcm test"))
		_, err := io.ReadFull(os.Stdin, b)
		require.NoError(t, err)
		require.Equal(t, "pcm test", string(b))
	case "sleep":
		time.Sleep(time.Minute)
	case "closed":
		_ = os.Stdin.Close()
		_, _ = os.Stderr.WriteString("stdin closed\n")
		time.Sleep(time.Minute)
	case "exit-error":
		_, _ = os.Stderr.WriteString("backchannel test failure")
		os.Exit(7)
	default:
		os.Exit(1)
	}
	os.Exit(0)
}

// Adapt a real process for package-level tests without depending on internal/exec.
type testProcessTransport struct {
	*core.TimeoutWriter
	process *exec.Process
	writing chan struct{}
}

func (t *testProcessTransport) Write(b []byte) (int, error) {
	select {
	case t.writing <- struct{}{}:
	default:
	}
	return t.TimeoutWriter.Write(b)
}

func (t *testProcessTransport) Wait() error {
	err := t.process.Wait()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(t.process.Stderr()))
	}
	return nil
}

// A write can return both a byte count and an error. Count the bytes that
// reached the transport, including when a container header is only partly written.
func TestBackchannelPartialWrite(t *testing.T) {
	for _, header := range []bool{false, true} {
		p, err := NewBackchannel(partialPipeWriter{}, "")
		require.NoError(t, err)
		media := p.Medias[0]
		track := core.NewReceiver(media, media.Codecs[0])

		if header {
			p.Header = func(*core.Codec) []byte { return []byte("head") }
			require.ErrorIs(t, p.AddTrack(media, track.Codec, track), io.ErrShortWrite)
		} else {
			require.NoError(t, p.AddTrack(media, track.Codec, track))
			track.WriteRTP(&core.Packet{Payload: []byte("data")})
		}

		require.NoError(t, p.Stop())
		require.EqualValues(t, 2, p.sent.Load())
	}
}

type partialPipeWriter struct{}

func (partialPipeWriter) Write(b []byte) (int, error) { return len(b) / 2, io.ErrShortWrite }
func (partialPipeWriter) Close() error                { return nil }
func (partialPipeWriter) Wait() error                 { return nil }
