package exec

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/nut"
	"github.com/AlexxIT/go2rtc/pkg/pcm/pipe"
	"github.com/AlexxIT/go2rtc/pkg/wav"
)

func openTestBackchannel(source, command string, query url.Values) (core.Producer, error) {
	if query == nil {
		query = make(url.Values)
	}
	query.Set("backchannel", "1")
	return Open(source, command, query, nil)
}

func TestExecBackchannelExitError(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	prod, err := openTestBackchannel("exec:test", fmt.Sprintf(`"%s" -test.run=^TestBackchannelHelperProcess$ -- exit-error`, exe), url.Values{"format": {"pcm"}, "timeout": {"-1"}})
	if err != nil {
		t.Fatal(err)
	}
	p := prod.(*duplexProducer)
	defer p.Stop()
	media := p.GetMedias()[0]
	track := core.NewReceiver(media, media.Codecs[0])
	if err := p.AddTrack(media, track.Codec, track); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- p.Start() }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "backchannel test failure") {
			t.Fatalf("error = %v, want substring %q", err, "backchannel test failure")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("backchannel did not finish")
	}
}

func TestExecBackchannelFormats(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		query  url.Values
		format string
		codec  core.Codec
		mode   string
	}{
		{"default NUT", nil, "nut", core.Codec{Name: core.CodecPCML, ClockRate: 16000}, "nut-pcml"},
		{"explicit NUT", url.Values{"format": {"nut"}, "audio": {"pcma/8000"}}, "nut", core.Codec{Name: core.CodecPCMA, ClockRate: 8000}, "nut-pcma"},
		{"WAV PCM", url.Values{"format": {"wav"}}, "wav", core.Codec{Name: core.CodecPCML, ClockRate: 24000, Channels: 1}, "wav-pcml"},
		{"WAV PCMA", url.Values{"format": {"wav"}}, "wav", core.Codec{Name: core.CodecPCMA, ClockRate: 8000}, "wav-pcma"},
		{"WAV PCMU", url.Values{"format": {"wav"}}, "wav", core.Codec{Name: core.CodecPCMU, ClockRate: 8000}, "wav-pcmu"},
		{"explicit WAV", url.Values{"format": {"wav"}, "audio": {"s16le/24000/1"}}, "wav", core.Codec{Name: core.CodecPCML, ClockRate: 24000, Channels: 1}, "wav-pcml"},
		{"NUT with audio", url.Values{"audio": {"pcma/8000"}}, "nut", core.Codec{Name: core.CodecPCMA, ClockRate: 8000}, "nut-pcma"},
		{"raw with audio", url.Values{"format": {"pcm"}, "audio": {"s16le/16000"}}, "pcm", core.Codec{Name: core.CodecPCML, ClockRate: 16000}, "raw"},
		{"explicit raw", url.Values{"format": {"pcm"}}, "pcm", core.Codec{Name: core.CodecPCML, ClockRate: 16000}, "raw"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			prod, err := openTestBackchannel("exec:test", fmt.Sprintf(`"%s" -test.run=^TestBackchannelHelperProcess$ -- %s`, exe, tc.mode), tc.query)
			if err != nil {
				t.Fatal(err)
			}
			p := prod.(*duplexProducer)
			t.Cleanup(func() { _ = p.Stop() })

			var info struct {
				FormatName string `json:"format_name"`
			}
			b, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			if err = json.Unmarshal(b, &info); err != nil {
				t.Fatal(err)
			}
			if info.FormatName != tc.format {
				t.Fatalf("format = %q, want %q", info.FormatName, tc.format)
			}

			media := p.GetMedias()[0]
			remote := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{&tc.codec}}
			codec, remoteCodec := media.MatchMedia(remote)
			if codec == nil {
				t.Fatal("no matching codec")
			}
			track := core.NewReceiver(remote, remoteCodec)
			if err := p.AddTrack(media, codec, track); err != nil {
				t.Fatal(err)
			}
			track.WriteRTP(&core.Packet{Payload: []byte("pcm test")})

			done := make(chan error, 1)
			go func() { done <- p.Start() }()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("backchannel did not finish")
			}
		})
	}
}

func TestExecBackchannelInvalidFormat(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := fmt.Sprintf(`"%s" -test.run=^TestBackchannelHelperProcess$ -- sleep`, exe)
	for _, query := range []url.Values{
		{"format": {"invalid"}},
		{"format": {"wav"}, "audio": {"opus/48000"}},
		{"format": {"wav"}, "audio": {"s16be/24000"}},
		{"format": {"wav"}, "audio": {"s16le/24000/256"}},
	} {
		_, err := openTestBackchannel("exec:test", command, query)
		if err == nil || !strings.Contains(err.Error(), "unsupported") {
			t.Fatalf("error = %v, want substring %q", err, "unsupported")
		}
	}
}

// Opening a backchannel launches the process immediately. A startup error
// must be returned before a producer is handed to streams.
func TestExecBackchannelStartFailure(t *testing.T) {
	prod, err := openTestBackchannel("exec:test", fmt.Sprintf(`"%s/missing-executable"`, t.TempDir()), nil)
	if err == nil {
		t.Fatal("expected an error")
	}
	if prod != nil {
		t.Fatalf("producer = %v, want nil", prod)
	}
}

// A real process checks NUT, WAV and raw audio on stdin without FFmpeg.
func TestBackchannelHelperProcess(t *testing.T) {
	args := os.Args
	if len(args) < 3 || args[len(args)-2] != "--" {
		return
	}
	switch mode := args[len(args)-1]; mode {
	case "sleep":
		time.Sleep(time.Minute)
	case "exit-error":
		_, _ = os.Stderr.WriteString("backchannel test failure")
		os.Exit(7)
	case "nut-pcml", "nut-pcma":
		d, err := nut.NewDemuxer(os.Stdin)
		if err != nil {
			t.Fatal(err)
		}
		tag, rate := "PSD\x10", uint32(16000)
		if mode == "nut-pcma" {
			tag, rate = "ALAW", 8000
		}
		if len(d.Streams) != 1 || d.Streams[0].Tag != tag || d.Streams[0].SampleRate != rate {
			t.Fatalf("streams: %+v", d.Streams)
		}
		frame, err := d.ReadFrame()
		if err != nil || string(frame.Data) != "pcm test" {
			t.Fatalf("frame: %+v, %v", frame, err)
		}
		os.Exit(0)
	case "wav-pcml", "wav-pcma", "wav-pcmu":
		codec, err := wav.ReadHeader(os.Stdin)
		if err != nil {
			t.Fatal(err)
		}
		switch mode {
		case "wav-pcml":
			if got, want := codec.Name, core.CodecPCML; got != want {
				t.Fatalf("codec = %q, want %q", got, want)
			}
			if codec.ClockRate != 24000 {
				t.Fatalf("clock rate = %d, want 24000", codec.ClockRate)
			}
			if codec.Channels != 1 {
				t.Fatalf("channels = %d, want 1", codec.Channels)
			}
		case "wav-pcma":
			if got, want := codec.Name, core.CodecPCMA; got != want {
				t.Fatalf("codec = %q, want %q", got, want)
			}
			if codec.ClockRate != 8000 {
				t.Fatalf("clock rate = %d, want 8000", codec.ClockRate)
			}
			if codec.Channels != 1 {
				t.Fatalf("channels = %d, want 1", codec.Channels)
			}
		case "wav-pcmu":
			if got, want := codec.Name, core.CodecPCMU; got != want {
				t.Fatalf("codec = %q, want %q", got, want)
			}
			if codec.ClockRate != 8000 {
				t.Fatalf("clock rate = %d, want 8000", codec.ClockRate)
			}
			if codec.Channels != 1 {
				t.Fatalf("channels = %d, want 1", codec.Channels)
			}
		}
	case "raw":
	default:
		os.Exit(1)
	}
	b := make([]byte, len("pcm test"))
	_, err := io.ReadFull(os.Stdin, b)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(b), "pcm test"; got != want {
		t.Fatalf("payload = %q, want %q", got, want)
	}
	os.Exit(0)
}

type testPCMProducer struct {
	*duplexProducer
	media  *pipe.Backchannel
	writer *testPCMWriter
}

func openTestPCM(t *testing.T, mode, timeout string) *testPCMProducer {
	t.Helper()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	command := fmt.Sprintf(`"%s" -test.run=^TestPCMHelperProcess$ -- %s`, exe, mode)
	query := url.Values{"backchannel": {"1"}, "format": {"pcm"}, "timeout": {timeout}}
	prod, err := Open("exec:test", command, query, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := prod.(*duplexProducer)
	t.Cleanup(func() { _ = p.Stop() })

	media := p.connection.(*pipe.Backchannel)
	writer := &testPCMWriter{WriteCloser: media.Writer, writing: make(chan struct{}, 1)}
	media.Writer = writer

	return &testPCMProducer{duplexProducer: p, media: media, writer: writer}
}

func newTestBackchannel(t *testing.T, mode, timeout string) (*testPCMProducer, *core.Receiver) {
	t.Helper()

	p := openTestPCM(t, mode, timeout)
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
	if got := p.media.Senders[0].State(); got != "connected" {
		t.Fatalf("p.media.Senders[0].State() = %q, want %q", got, "connected")
	}
	if p.AddTrack(p.GetMedias()[0], track.Codec, track) == nil {
		t.Fatalf("expected an error from p.AddTrack(p.GetMedias()[0], track.Codec, track)")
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
	p := openTestPCM(t, "sleep", "-1")
	process := p.process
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
	if got := p.media.Senders[0].State(); got != "closed" {
		t.Fatalf("p.media.Senders[0].State() = %q, want %q", got, "closed")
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
	case <-p.process.Done():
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
	process := p.process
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
	wr := p.writer
	process := p.process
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
	if got := p.media.Senders[0].State(); got != "closed" {
		t.Fatalf("p.media.Senders[0].State() = %q, want %q", got, "closed")
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
}

// Child processes exercise real stdin pipes without depending on FFmpeg.
func TestPCMHelperProcess(t *testing.T) {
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

// Notify the test when a sender enters a write that may block on stdin.
type testPCMWriter struct {
	io.WriteCloser
	writing chan struct{}
}

func (w *testPCMWriter) Write(b []byte) (int, error) {
	select {
	case w.writing <- struct{}{}:
	default:
	}
	return w.WriteCloser.Write(b)
}

// An early exit must be reported even if writing the WAV header fails before Start.
func TestBackchannelHeaderExitDiagnostics(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := fmt.Sprintf(`"%s" -test.run=^TestBackchannelHelperProcess$ -- exit-error`, exe)
	prod, err := openTestBackchannel("exec:test", command, url.Values{
		"format": {"wav"}, "audio": {"s16le/16000/1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = prod.Stop() })
	p := prod.(*duplexProducer)

	// Done also guarantees that the process's stderr has been collected.
	select {
	case <-p.process.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("child did not exit")
	}

	media := p.GetMedias()[0]
	codec := media.Codecs[0]
	track := core.NewReceiver(media, codec)
	err = p.AddTrack(media, codec, track)
	if err == nil || !strings.Contains(err.Error(), "backchannel test failure") {
		t.Fatalf("AddTrack error = %v, want child stderr", err)
	}
}
