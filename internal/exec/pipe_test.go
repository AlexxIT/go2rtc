package exec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/exec"
	"github.com/AlexxIT/go2rtc/pkg/format"
	"github.com/AlexxIT/go2rtc/pkg/mjpeg"
	"github.com/AlexxIT/go2rtc/pkg/nut"
	"github.com/AlexxIT/go2rtc/pkg/wav"
)

// Register media formats for tests without running module Init.
func TestMain(m *testing.M) {
	// Skip the race detector's exit delay in helper processes.
	if err := os.Setenv("GORACE", os.Getenv("GORACE")+" atexit_sleep_ms=0"); err != nil {
		panic(err)
	}

	format.Register(nut.Signature, func(rd core.PeekReader) (core.Producer, error) {
		return nut.Open(rd)
	})
	format.Register(wav.FourCC, func(rd core.PeekReader) (core.Producer, error) {
		return wav.Open(rd)
	})
	format.Register("\xff\xd8", func(rd core.PeekReader) (core.Producer, error) {
		return mjpeg.Open(rd)
	})
	os.Exit(m.Run())
}

func openTestPipe(source string) (core.Producer, error) {
	source, query, _ := strings.Cut(source, "#")
	return Open(source, source[5:], streams.ParseQuery(query), nil)
}

func TestPipeProbeTimeout(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	source := fmt.Sprintf(
		`exec:"%s" -test.run=^TestPipeHelperProcess$ -- sleep#starttimeout=1#timeout=100ms`,
		exe,
	)

	ts := time.Now()
	prod, err := openTestPipe(source)
	elapsed := time.Since(ts)

	if prod != nil {
		t.Fatalf("producer = %v, want nil", prod)
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("error = %v, want %v", err, os.ErrDeadlineExceeded)
	}
	if err == nil || !strings.Contains(err.Error(), "exec: timeout") {
		t.Fatalf("error = %v, want substring %q", err, "exec: timeout")
	}
	if err == nil || !strings.Contains(err.Error(), "startup stalled") {
		t.Fatalf("error = %v, want substring %q", err, "startup stalled")
	}
	if got := elapsed; got < time.Second {
		t.Fatalf("elapsed = %v, want >= %v", got, time.Second)
	}
	if got := elapsed; got >= 10*time.Second {
		t.Fatalf("elapsed = %v, want < %v", got, 10*time.Second)
	}
}

func TestPipeProbeError(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	source := fmt.Sprintf(
		`exec:"%s" -test.run=^TestPipeHelperProcess$ -- garbage#starttimeout=10`,
		exe,
	)

	prod, err := openTestPipe(source)

	if prod != nil {
		t.Fatalf("producer = %v, want nil", prod)
	}
	if err == nil || !strings.Contains(err.Error(), "exec/pipe:") {
		t.Fatalf("error = %v, want substring %q", err, "exec/pipe:")
	}
}

func TestPipeProducerEOF(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	// A process may close stdout but continue running. Start must reap it
	// before returning to streams, even if Stop has not been called yet.
	for _, timeout := range []string{"0", "-1"} {
		t.Run(timeout, func(t *testing.T) {
			t.Parallel()

			source := fmt.Sprintf(`exec:"%s" -test.run=^TestPipeHelperProcess$ -- eof#starttimeout=%s`, exe, timeout)
			prod, err := openTestPipe(source)
			if err != nil {
				t.Fatal(err)
			}
			p := prod.(*producer)
			defer p.Stop()

			err = p.Start()
			if !errors.Is(err, io.EOF) {
				t.Fatalf("error = %v, want %v", err, io.EOF)
			}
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
	if err != nil {
		t.Fatal(err)
	}

	source := fmt.Sprintf(`exec:"%s" -test.run=^TestPipeHelperProcess$ -- exit-error#starttimeout=5`, exe)
	prod, err := openTestPipe(source)
	if err != nil {
		t.Fatal(err)
	}
	defer prod.Stop()

	// The child's final diagnostic output must be available after EOF.
	err = prod.Start()
	if err == nil || !strings.Contains(err.Error(), "pipe test failure") {
		t.Fatalf("error = %v, want substring %q", err, "pipe test failure")
	}
}

func TestPipeProducerStop(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	source := fmt.Sprintf(`exec:"%s" -test.run=^TestPipeHelperProcess$ -- mjpeg#starttimeout=1#timeout=-1`, exe)
	prod, err := openTestPipe(source)
	if err != nil {
		t.Fatal(err)
	}
	p := prod.(*producer)
	defer p.Stop()

	// The wrapper must preserve metadata and JSON output of the demuxer.
	if got, want := prod.(core.Info).GetSource(), fmt.Sprintf(`exec:"%s" -test.run=^TestPipeHelperProcess$ -- mjpeg`, exe); got != want {
		t.Fatalf("source = %q, want %q", got, want)
	}
	b, err := json.Marshal(prod)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"protocol":"pipe"`) {
		t.Fatalf("JSON = %s, missing %q", string(b), `"protocol":"pipe"`)
	}
	if !strings.Contains(string(b), `"format_name":"mjpeg"`) {
		t.Fatalf("JSON = %s, missing %q", string(b), `"format_name":"mjpeg"`)
	}

	done := make(chan error, 1)
	go func() { done <- p.Start() }()

	// The child is silent after its header. The startup deadline must have
	// been cleared, and the streaming timeout is disabled.
	select {
	case err := <-done:
		t.Fatalf("stream ended before Stop: %v", err)
	case <-time.After(1200 * time.Millisecond):
	}

	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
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
	if err != nil {
		t.Fatal(err)
	}

	source := fmt.Sprintf(`exec:"%s" -test.run=^TestPipeHelperProcess$ -- delayed#starttimeout=10#timeout=250ms`, exe)
	prod, err := openTestPipe(source)
	if err != nil {
		t.Fatal(err)
	}
	p := prod.(*producer)
	defer p.Stop()

	time.Sleep(300 * time.Millisecond)
	started := time.Now()
	done := make(chan error, 1)
	go func() { done <- p.Start() }()

	select {
	case err = <-done:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("error = %v, want %v", err, os.ErrDeadlineExceeded)
		}
		if got := time.Since(started); got < 250*time.Millisecond {
			t.Fatalf("elapsed = %v, want >= %v", got, 250*time.Millisecond)
		}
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
	case "echo", "echo-eof":
		// The probe cannot finish until the input pipe has been connected.
		b := make([]byte, 4)
		if _, err := io.ReadFull(os.Stdin, b); err != nil {
			os.Exit(1)
		}
		_, _ = os.Stdout.Write(b)
		if args[len(args)-1] == "echo" {
			time.Sleep(time.Minute)
		}
	case "echo-close":
		// Output is produced only after stdin has been closed.
		b, err := io.ReadAll(os.Stdin)
		if err != nil || len(b) != 4 {
			os.Exit(1)
		}
		_, _ = os.Stdout.Write(b)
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

func TestOpenPipe(t *testing.T) {
	for _, mode := range []string{"echo", "echo-eof", "echo-close"} {
		t.Run(mode, func(t *testing.T) {
			command := fmt.Sprintf(`"%s" -test.run=^TestPipeHelperProcess$ -- %s`, os.Args[0], mode)
			query := url.Values{"starttimeout": {"5"}}
			cleaned := make(chan struct{})
			var stdin io.WriteCloser

			prod, err := Open("test", command, query, func(w io.WriteCloser) (func(), error) {
				stdin = w
				_, err := w.Write([]byte{0xff, 0xd8, 0xff, 0xdb})
				if err == nil && mode == "echo-close" {
					err = w.Close()
				}
				return func() { close(cleaned) }, err
			})
			if err != nil {
				t.Fatal(err)
			}
			defer prod.Stop()

			if _, ok := prod.(core.Consumer); ok {
				t.Fatal("stdout producer exposes a reverse channel")
			}
			p := prod.(*producer)

			if mode != "echo" {
				// Cleanup may run before the remaining stdout has been read.
				waitPipeCleanup(t, cleaned)
				if err := stdin.Close(); err != nil {
					t.Fatal(err)
				}
			}

			finished := make(chan error, 1)
			go func() { finished <- prod.Start() }()

			if mode == "echo" {
				if err = prod.Stop(); err != nil {
					t.Fatal(err)
				}
			}

			select {
			case err = <-finished:
				if mode != "echo" && !errors.Is(err, io.EOF) {
					t.Fatalf("Start: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Start blocked")
			}

			select {
			case <-p.process.Done():
			default:
				t.Fatal("process not reaped")
			}
			waitPipeCleanup(t, cleaned)
		})
	}
}

func TestOpenPipeError(t *testing.T) {
	for _, mode := range []string{"attach", "probe"} {
		t.Run(mode, func(t *testing.T) {
			command := fmt.Sprintf(`"%s" -test.run=^TestPipeHelperProcess$ -- garbage`, os.Args[0])
			query := url.Values{"starttimeout": {"5"}}
			want := errors.New("input attachment failed")
			cleaned := make(chan struct{})

			prod, err := Open("test", command, query, func(io.WriteCloser) (func(), error) {
				cleanup := func() { close(cleaned) }
				if mode == "attach" {
					return cleanup, want
				}
				return cleanup, nil
			})
			if prod != nil || err == nil {
				t.Fatalf("producer = %v, error = %v", prod, err)
			}
			if mode == "attach" && !errors.Is(err, want) {
				t.Fatalf("error = %v, want %v", err, want)
			}

			waitPipeCleanup(t, cleaned)
		})
	}
}

func waitPipeCleanup(t *testing.T, done <-chan struct{}) {
	t.Helper()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("input cleanup did not run")
	}
}

// A synchronous input may exceed the deadline, but Open must reject its output
// rather than starting a fresh timeout after attachment.
func TestOpenInputStartupTimeout(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := fmt.Sprintf(`"%s" -test.run=^TestPipeHelperProcess$ -- echo`, exe)
	cleaned := make(chan struct{})
	prod, err := Open("exec:test", command, url.Values{"starttimeout": {"1s"}}, func(w io.WriteCloser) (func(), error) {
		time.Sleep(1200 * time.Millisecond)
		_, err := w.Write([]byte{0xff, 0xd8, 0xff, 0xdb})
		return func() { close(cleaned) }, err
	})
	if prod != nil {
		_ = prod.Stop()
	}
	if prod != nil || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Open = %v, %v; want startup timeout", prod, err)
	}
	waitPipeCleanup(t, cleaned)
}

// The output probe must use the remaining startup budget, not a fresh timeout.
func TestOpenSharesStartupDeadline(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := fmt.Sprintf(`"%s" -test.run=^TestPipeHelperProcess$ -- echo`, exe)
	prod, err := Open("exec:test", command, url.Values{"starttimeout": {"2s"}}, func(w io.WriteCloser) (func(), error) {
		// Each stage takes less than two seconds, but together they exceed it.
		time.Sleep(1200 * time.Millisecond)
		timer := time.AfterFunc(1200*time.Millisecond, func() {
			_, _ = w.Write([]byte{0xff, 0xd8, 0xff, 0xdb})
		})
		return func() { timer.Stop() }, nil
	})
	if prod != nil {
		_ = prod.Stop()
	}
	if prod != nil || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Open = %v, %v; want shared startup timeout", prod, err)
	}
}

func TestPipeNUTSpeaker(t *testing.T) {
	for _, mode := range []string{"speaker", "no-speaker", "input", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			command := fmt.Sprintf(`"%s" -test.run=^TestPipeNUTSpeakerHelper$ -- %s`, os.Args[0], mode)
			query := url.Values{"starttimeout": {"5"}, "timeout": {"5"}}
			if mode == "disabled" {
				query.Set("backchannel", "0")
			} else if mode == "speaker" {
				query.Set("audio", "PCMA/8000")
			}

			var input Input
			if mode == "input" {
				input = func(w io.WriteCloser) (func(), error) {
					return nil, writeNUTAudio(w, false)
				}
			}

			prod, err := Open("test", command, query, input)
			if err != nil {
				t.Fatal(err)
			}
			defer prod.Stop()

			medias := prod.GetMedias()
			cons, ok := prod.(core.Consumer)
			if mode == "speaker" {
				if !ok || len(medias) != 2 || medias[1].Direction != core.DirectionSendonly {
					t.Fatalf("missing speaker: %v", medias)
				}
				codec := medias[1].Codecs[0]
				if codec.Name != core.CodecPCMA || codec.ClockRate != 8000 {
					t.Fatal(codec)
				}
			} else if ok || len(medias) != 1 {
				t.Fatalf("unexpected speaker: %v", medias)
			}

			finished := make(chan error, 1)
			go func() { finished <- prod.Start() }()

			if ok {
				media := medias[len(medias)-1]
				codec := media.Codecs[0]
				track := core.NewReceiver(media, codec)
				if err = cons.AddTrack(media, codec, track); err != nil {
					t.Fatal(err)
				}
				track.WriteRTP(&core.Packet{Payload: []byte{1, 2, 3}})
			}

			// The helper verifies reverse audio, or EOF for unused stdin.
			select {
			case err = <-finished:
				if !errors.Is(err, io.EOF) {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("producer did not stop")
			}

			var p *producer
			switch v := prod.(type) {
			case *producer:
				p = v
			case *duplexProducer:
				p = v.producer
			default:
				t.Fatalf("unexpected producer: %T", prod)
			}
			if err = p.process.Wait(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func writeNUTAudio(w io.Writer, speaker bool) error {
	m, err := nut.NewMuxer(w, []nut.Stream{{
		Class: 1, Tag: "ALAW", TimeBase: nut.TimeBase{Num: 1, Den: 8000},
		SampleRate: 8000, Channels: 1,
	}})
	if err != nil {
		return err
	}
	if speaker {
		if err = m.WriteMetadata("speaker", ""); err != nil {
			return err
		}
	}
	return m.WriteFrame(nut.Frame{Key: true, Data: []byte{1, 2, 3}})
}

func TestPipeNUTSpeakerHelper(t *testing.T) {
	args := os.Args
	if len(args) < 3 || args[len(args)-2] != "--" {
		return
	}
	mode := args[len(args)-1]

	if mode == "speaker-only" {
		if err := nut.WriteSpeakerHeader(os.Stdout, ""); err != nil {
			t.Fatal(err)
		}
		if err := os.Stdout.Close(); err != nil {
			t.Fatal(err)
		}
		d, err := nut.NewDemuxer(os.Stdin)
		if err != nil {
			t.Fatal(err)
		}
		if len(d.Streams) != 1 || d.Streams[0].Tag != "PSD\x10" || d.Streams[0].SampleRate != 16000 || d.Streams[0].Channels != 1 {
			t.Fatal(d.Streams)
		}
		f, err := d.ReadFrame()
		if err != nil || !bytes.Equal(f.Data, []byte{1, 2, 3, 4}) {
			t.Fatalf("speaker frame: %+v, %v", f, err)
		}
		os.Exit(0)
	}

	if mode == "broken-speaker" {
		// Simulate a duplex child that failed to attach its camera speaker.
		if err := os.Stdin.Close(); err != nil {
			t.Fatal(err)
		}
		if err := writeNUTAudio(os.Stdout, true); err != nil {
			t.Fatal(err)
		}
		// Keep stdout open until the parent stops the process.
		time.Sleep(time.Minute)
		os.Exit(0)
	}

	if mode == "metadata-timeout" {
		// Valid container headers, but no metadata or first frame yet.
		if _, err := nut.NewMuxer(os.Stdout, []nut.Stream{{
			Class: 1, Tag: "ALAW", TimeBase: nut.TimeBase{Num: 1, Den: 8000},
			SampleRate: 8000, Channels: 1,
		}}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		os.Exit(0)
	}

	// With discovery disabled, stdin must be EOF even before stdout probing.
	if mode == "disabled" {
		if _, err := io.ReadAll(os.Stdin); err != nil {
			t.Fatal(err)
		}
	}

	if err := writeNUTAudio(os.Stdout, mode != "no-speaker" && mode != "disabled"); err != nil {
		t.Fatal(err)
	}

	if mode == "no-speaker" {
		if _, err := io.ReadAll(os.Stdin); err != nil {
			t.Fatal(err)
		}
	} else if mode != "disabled" {
		d, err := nut.NewDemuxer(os.Stdin)
		if err != nil {
			t.Fatal(err)
		}
		f, err := d.ReadFrame()
		if err != nil || !bytes.Equal(f.Data, []byte{1, 2, 3}) {
			t.Fatalf("reverse frame: %+v, %v", f, err)
		}
	}
	os.Exit(0)
}

func TestPipeNUTBrokenSpeaker(t *testing.T) {
	command := fmt.Sprintf(`"%s" -test.run=^TestPipeNUTSpeakerHelper$ -- broken-speaker`, os.Args[0])
	prod, err := Open("test", command, url.Values{"starttimeout": {"5s"}, "timeout": {"5s"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer prod.Stop()

	p, ok := prod.(*duplexProducer)
	if !ok {
		t.Fatalf("missing speaker: %T", prod)
	}
	sink := p.connection.(*nut.Backchannel)
	media := sink.Medias[len(sink.Medias)-1]
	codec := media.Codecs[0]
	track := core.NewReceiver(media, codec)
	if err = p.AddTrack(media, codec, track); err != nil {
		t.Fatal(err)
	}

	// Wait for the sender to attempt the write to the closed stdin.
	track.WriteRTP(&core.Packet{Payload: []byte{1, 2, 3}})
	sink.Senders[0].Close()
	sink.Senders[0].Wait()

	// The old error path closes both process pipes synchronously.
	// Stdout must still be open after the reverse write fails.
	if err = p.process.SetReadDeadline(time.Time{}); err != nil {
		t.Fatalf("speaker error closed stdout: %v", err)
	}
	select {
	case <-p.process.Done():
		t.Fatal("speaker error stopped the child")
	default:
	}
}

func TestPipeNUTMetadataStartupTimeout(t *testing.T) {
	command := fmt.Sprintf(`"%s" -test.run=^TestPipeNUTSpeakerHelper$ -- metadata-timeout`, os.Args[0])
	started := time.Now()
	prod, err := Open("test", command, url.Values{"starttimeout": {"1s"}, "timeout": {"10s"}}, nil)
	if prod != nil {
		_ = prod.Stop()
	}
	if prod != nil || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Open = %v, %v; want startup timeout", prod, err)
	}
	if elapsed := time.Since(started); elapsed >= 5*time.Second {
		t.Fatalf("metadata probe exceeded startup budget: %v", elapsed)
	}
}

func TestPipeNUTSpeakerOnly(t *testing.T) {
	command := fmt.Sprintf(`"%s" -test.run=^TestPipeNUTSpeakerHelper$ -- speaker-only`, os.Args[0])
	prod, err := Open("test", command, url.Values{"starttimeout": {"5s"}, "timeout": {"100ms"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer prod.Stop()

	medias := prod.GetMedias()
	cons, ok := prod.(core.Consumer)
	if !ok || len(medias) != 1 || medias[0].Direction != core.DirectionSendonly {
		t.Fatalf("speaker: %v", medias)
	}
	if codec := medias[0].Codecs[0]; codec.Name != core.CodecPCML || codec.ClockRate != 16000 {
		t.Fatal(codec)
	}

	finished := make(chan error, 1)
	go func() { finished <- prod.Start() }()

	// stdout is already at EOF. An idle speaker must not hit the read timeout.
	select {
	case err = <-finished:
		t.Fatalf("speaker ended before audio: %v", err)
	case <-time.After(300 * time.Millisecond):
	}

	media := medias[0]
	codec := media.Codecs[0]
	track := core.NewReceiver(media, codec)
	if err = cons.AddTrack(media, codec, track); err != nil {
		t.Fatal(err)
	}
	track.WriteRTP(&core.Packet{Payload: []byte{1, 2, 3, 4}})

	select {
	case err = <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("speaker did not stop after child exit")
	}
}
