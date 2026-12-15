package pipe

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/exec"
)

func newTestBackchannel(t *testing.T, mode, timeout string) (*Backchannel, *core.Receiver) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	d, err := time.ParseDuration(timeout)
	if timeout == "-1" {
		d, err = -time.Second, nil
	}
	if err != nil {
		t.Fatal(err)
	}
	args := []string{exe, "-test.run=^TestBackchannelHelperProcess$", "--", mode}
	process, err := exec.Start(args, exec.Options{Stdin: true, KillSignal: os.Kill})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = process.Close(); _ = process.Wait() })
	wr := &testProcessTransport{TimeoutWriter: core.NewTimeoutWriter(process, d), process: process, writing: make(chan struct{}, 1)}
	p, err := NewBackchannel(wr, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Stop() })

	media := p.GetMedias()[0]
	codec := media.Codecs[0]
	if got := codec.Name; got != core.CodecPCML {
		t.Fatalf("codec.Name = %q, want %q", got, core.CodecPCML)
	}
	if got := codec.ClockRate; got != 16000 {
		t.Fatalf("codec.ClockRate = %v, want %v", got, 16000)
	}
	track := core.NewReceiver(media, codec)
	if err := p.AddTrack(media, codec, track); err != nil {
		t.Fatal(err)
	}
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
	if got := p.Senders[0].State(); got != "connected" {
		t.Fatalf("p.Senders[0].State() = %q, want %q", got, "connected")
	}
	if (p.AddTrack(p.Medias[0], track.Codec, track)) == nil {
		t.Fatalf("expected an error from p.AddTrack(p.Medias[0], track.Codec, track)")
	}

	track.WriteRTP(&core.Packet{Payload: []byte("pcm test")})
	done := make(chan error, 1)
	go func() { done <- p.Start() }()
	if err := waitTestBackchannelResult(t, done); err != nil {
		t.Fatal(err)
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}

	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if got, part := string(b), `"bytes_send":8`; !strings.Contains(got, part) {
		t.Fatalf("string(b) = %q, want to contain %q", got, part)
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
}

// A producer may be stopped even before a track has been selected.
func TestBackchannelStopBeforeAddTrack(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	process, err := exec.Start([]string{exe, "-test.run=^TestBackchannelHelperProcess$", "--", "sleep"}, exec.Options{Stdin: true, KillSignal: os.Kill})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = process.Close(); _ = process.Wait() })
	p, err := NewBackchannel(process, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-process.Done():
	default:
		t.Fatal("process was not reaped before Stop returned")
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
}

// Stop after AddTrack but before Start must also release the child and sender.
func TestBackchannelStopBeforeStart(t *testing.T) {
	p, _ := newTestBackchannel(t, "sleep", "-1")
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	if got := p.Senders[0].State(); got != "closed" {
		t.Fatalf("p.Senders[0].State() = %q, want %q", got, "closed")
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
}

// The child never reads stdin. A packet larger than the pipe buffer must
// time out, abort the process, and propagate the deadline error to Start.
func TestBackchannelWriteTimeout(t *testing.T) {
	p, track := newTestBackchannel(t, "sleep", "250ms")
	track.WriteRTP(&core.Packet{Payload: make([]byte, 4<<20)})
	done := make(chan error, 1)
	go func() { done <- p.Start() }()

	if err, want := waitTestBackchannelResult(t, done), os.ErrDeadlineExceeded; !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
	select {
	case <-p.Writer.(*testProcessTransport).process.Done():
	default:
		t.Fatal("process was not reaped before Start returned")
	}
	if err, want := p.Stop(), os.ErrDeadlineExceeded; !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

// A closed stdin is not necessarily a process exit. Even without a deadline,
// an ordinary write failure must terminate the child rather than leave Wait blocked.
func TestBackchannelWriteError(t *testing.T) {
	p, track := newTestBackchannel(t, "closed", "-1")
	done := make(chan error, 1)
	go func() { done <- p.Start() }()
	process := p.Writer.(*testProcessTransport).process
	{
		check := func() bool {
			return process.Stderr() == "stdin closed\n"
		}
		deadline := time.Now().Add(5 * time.Second)
		for !check() {
			if !time.Now().Before(deadline) {
				t.Fatalf("condition not met within %v", 5*time.Second)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	track.WriteRTP(&core.Packet{Payload: []byte("x")})
	if err := waitTestBackchannelResult(t, done); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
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
	if err, want := waitTestBackchannelResult(t, done), "backchannel test failure"; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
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
	if err := waitTestBackchannelResult(t, stopped); err != nil {
		t.Fatal(err)
	}
	_ = waitTestBackchannelResult(t, done) // Stop can interrupt a pending write.
	select {
	case <-process.Done():
	default:
		t.Fatal("process was not reaped before Stop returned")
	}
	if got := p.Senders[0].State(); got != "closed" {
		t.Fatalf("p.Senders[0].State() = %q, want %q", got, "closed")
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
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
		if err != nil {
			t.Fatal(err)
		}
		if got := string(b); got != "pcm test" {
			t.Fatalf("string(b) = %q, want %q", got, "pcm test")
		}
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
		if err != nil {
			t.Fatal(err)
		}
		media := p.Medias[0]
		track := core.NewReceiver(media, media.Codecs[0])

		if header {
			p.Header = func(*core.Codec) []byte { return []byte("head") }
			if err, want := p.AddTrack(media, track.Codec, track), io.ErrShortWrite; !errors.Is(err, want) {
				t.Fatalf("error = %v, want %v", err, want)
			}
		} else {
			if err := p.AddTrack(media, track.Codec, track); err != nil {
				t.Fatal(err)
			}
			track.WriteRTP(&core.Packet{Payload: []byte("data")})
		}

		if err := p.Stop(); err != nil {
			t.Fatal(err)
		}
		if got := p.sent.Load(); got != 2 {
			t.Fatalf("p.sent.Load() = %v, want %v", got, 2)
		}
	}
}

type partialPipeWriter struct{}

func (partialPipeWriter) Write(b []byte) (int, error) { return len(b) / 2, io.ErrShortWrite }
func (partialPipeWriter) Close() error                { return nil }
func (partialPipeWriter) Wait() error                 { return nil }

// The pipe must receive the negotiated format, not the input format.
// A memory writer lets Stop drain the sender queue without a child process.
func TestBackchannelTranscode(t *testing.T) {
	for _, tt := range []struct {
		name          string
		audio         string
		src           *core.Codec
		payload, want []byte
	}{
		{"default PCM", "", &core.Codec{Name: core.CodecPCMU, ClockRate: 8000}, bytes.Repeat([]byte{0xff}, 160), make([]byte, 640)},
		{"explicit G711", "pcmu/8000", &core.Codec{Name: core.CodecPCML, ClockRate: 16000}, make([]byte, 640), bytes.Repeat([]byte{0xff}, 160)},
		{"copy PCM", "", &core.Codec{Name: core.CodecPCML, ClockRate: 16000, Channels: 1}, []byte{1, 2, 3, 4}, []byte{1, 2, 3, 4}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			wr := &bufferPipeWriter{}
			p, err := NewBackchannel(wr, tt.audio)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = p.Stop() })
			media := p.Medias[0]
			dst := media.Codecs[0]
			if !media.AllowTranscode {
				t.Fatal("concrete PCM format did not opt in")
			}
			p.Header = func(codec *core.Codec) []byte {
				if codec != dst {
					t.Fatal("header must describe the output format")
				}
				return []byte("head")
			}
			track := core.NewReceiver(nil, tt.src)
			if err := p.AddTrack(media, dst, track); err != nil {
				t.Fatal(err)
			}
			if p.Senders[0].Codec != dst {
				t.Fatal("sender must advertise the output format")
			}
			track.WriteRTP(&core.Packet{Payload: tt.payload})
			if err := p.Stop(); err != nil {
				t.Fatal(err)
			}
			want := append([]byte("head"), tt.want...)
			if !bytes.Equal(wr.Bytes(), want) || p.sent.Load() != int64(len(want)) {
				t.Fatalf("wrong output: got %d bytes, want %d", wr.Len(), len(want))
			}
		})
	}
}

// Invalid input must not write even a container header.
func TestBackchannelUnsupportedTranscode(t *testing.T) {
	wr := &bufferPipeWriter{}
	p, err := NewBackchannel(wr, "")
	if err != nil {
		t.Fatal(err)
	}
	p.Header = func(*core.Codec) []byte { return []byte("head") }
	media := p.Medias[0]
	track := core.NewReceiver(nil, &core.Codec{Name: core.CodecOpus, ClockRate: 16000, Channels: 2})
	if err := p.AddTrack(media, media.Codecs[0], track); err == nil {
		t.Fatal("unsupported conversion was accepted")
	}
	if wr.Len() != 0 || len(p.Senders) != 0 {
		t.Fatal("invalid conversion changed the pipe or sender list")
	}
}

type bufferPipeWriter struct{ bytes.Buffer }

func (*bufferPipeWriter) Close() error { return nil }
func (*bufferPipeWriter) Wait() error  { return nil }
