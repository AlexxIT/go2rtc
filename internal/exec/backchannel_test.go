package exec

import (
	"io"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm/pipe"
	"github.com/AlexxIT/go2rtc/pkg/wav"
)

func TestExecBackchannelExitError(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	prod, err := handleBackchannel("exec:test", []string{exe, "-test.run=^TestBackchannelHelperProcess$", "--", "exit-error"}, url.Values{"format": {"pcm"}, "timeout": {"-1"}})
	if err != nil {
		t.Fatal(err)
	}
	p := prod.(*pipe.Backchannel)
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
		{"default PCM", nil, "wav", core.Codec{Name: core.CodecPCML, ClockRate: 24000, Channels: 1}, "wav-pcml"},
		{"default PCMA", nil, "wav", core.Codec{Name: core.CodecPCMA, ClockRate: 8000}, "wav-pcma"},
		{"default PCMU", nil, "wav", core.Codec{Name: core.CodecPCMU, ClockRate: 8000}, "wav-pcmu"},
		{"explicit WAV", url.Values{"format": {"wav"}, "audio": {"s16le/24000/1"}}, "wav", core.Codec{Name: core.CodecPCML, ClockRate: 24000, Channels: 1}, "wav-pcml"},
		{"WAV with audio", url.Values{"audio": {"s16le/24000/1"}}, "wav", core.Codec{Name: core.CodecPCML, ClockRate: 24000, Channels: 1}, "wav-pcml"},
		{"raw with audio", url.Values{"format": {"pcm"}, "audio": {"s16le/16000"}}, "pcm", core.Codec{Name: core.CodecPCML, ClockRate: 16000}, "raw"},
		{"explicit raw", url.Values{"format": {"pcm"}}, "pcm", core.Codec{Name: core.CodecPCML, ClockRate: 16000}, "raw"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			prod, err := handleBackchannel("exec:test", []string{exe, "-test.run=^TestBackchannelHelperProcess$", "--", tc.mode}, tc.query)
			if err != nil {
				t.Fatal(err)
			}
			p := prod.(*pipe.Backchannel)
			t.Cleanup(func() { _ = p.Stop() })
			if got, want := p.FormatName, tc.format; got != want {
				t.Fatalf("format = %q, want %q", got, want)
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
	args := []string{exe, "-test.run=^TestBackchannelHelperProcess$", "--", "sleep"}
	for _, query := range []url.Values{
		{"format": {"invalid"}},
		{"format": {"wav"}, "audio": {"opus/48000"}},
		{"format": {"wav"}, "audio": {"s16le"}},
		{"format": {"wav"}, "audio": {"s16le/24000/2"}},
	} {
		_, err := handleBackchannel("exec:test", args, query)
		if err == nil || !strings.Contains(err.Error(), "unsupported") {
			t.Fatalf("error = %v, want substring %q", err, "unsupported")
		}
	}
}

// Opening a backchannel launches the process immediately. A startup error
// must be returned before a producer is handed to streams.
func TestExecBackchannelStartFailure(t *testing.T) {
	prod, err := handleBackchannel("exec:test", []string{t.TempDir() + "/missing-executable"}, nil)
	if err == nil {
		t.Fatal("expected an error")
	}
	if prod != nil {
		t.Fatalf("producer = %v, want nil", prod)
	}
}

// A real process checks both raw audio and WAV on stdin without FFmpeg.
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
