package exec

import (
	"runtime"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/format"
	"github.com/rs/zerolog"
)

// camera takes AAC-ELD only, like a HomeKit doorbell
type camera struct {
	core.Connection
	tracks chan *core.Receiver
	done   chan struct{}
}

func (c *camera) GetTrack(*core.Media, *core.Codec) (*core.Receiver, error) {
	return nil, core.ErrCantGetTrack
}

func (c *camera) AddTrack(_ *core.Media, _ *core.Codec, track *core.Receiver) error {
	c.tracks <- track
	return nil
}

func (c *camera) Start() error { <-c.done; return nil }
func (c *camera) Stop() error {
	select {
	case <-c.done:
	default:
		close(c.done)
	}
	return nil
}

// microphone is a consumer with a G.711 backchannel, like a WebRTC client
type microphone struct {
	core.Connection
}

func (m *microphone) GetTrack(media *core.Media, codec *core.Codec) (*core.Receiver, error) {
	return core.NewReceiver(media, codec), nil
}

func (m *microphone) AddTrack(*core.Media, *core.Codec, *core.Receiver) error { return nil }
func (m *microphone) Start() error                                            { return nil }

func TestTranscoderAutomatic(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	log = zerolog.Nop()
	format.Register("\x56", func(rd core.PeekReader) (core.Producer, error) {
		return aac.OpenLOAS(rd)
	})

	cam := &camera{
		Connection: core.Connection{Medias: []*core.Media{{
			Kind: core.KindAudio, Direction: core.DirectionSendonly,
			Codecs: []*core.Codec{{Name: core.CodecELD, ClockRate: 16000, Channels: 1}},
		}}},
		tracks: make(chan *core.Receiver, 1),
		done:   make(chan struct{}),
	}
	streams.HandleFunc("testcam", func(string) (core.Producer, error) { return cam, nil })

	// as in the config: a stand-in encoder that "encodes" by writing a ready
	// LOAS file and reads the microphone until it ends
	var output *core.Codec
	AddTranscoder("testeld", &core.Codec{Name: core.CodecELD}, func(codec *core.Codec) string {
		output = codec
		return "sh -c 'cat ../../pkg/aac/testdata/eld_16k_480.loas; cat > /dev/null'#audio=pcml/16000"
	})
	streams.HandleFunc("transcode", transcodeHandle)

	stream, err := streams.New("transcoder_test", "testcam:")
	if err != nil {
		t.Fatal(err)
	}

	mic := &microphone{Connection: core.Connection{Medias: []*core.Media{{
		Kind: core.KindAudio, Direction: core.DirectionRecvonly,
		Codecs: []*core.Codec{{Name: core.CodecPCMA, ClockRate: 8000}},
	}}}}

	// the camera doesn't take G.711, so the transcoder is used automatically
	if err := stream.AddConsumer(mic); err != nil {
		t.Fatal(err)
	}

	select {
	case track := <-cam.tracks:
		if track.Codec.Name != core.CodecELD {
			t.Fatal("unexpected transcoder result")
		}
		// the transcoder was asked for exactly the camera's codec
		if output.String() != "ELD/16000/1" {
			t.Fatal("unexpected transcoder result")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the camera got no track")
	}

	stream.RemoveConsumer(mic)
}

func TestTranscoderAudio(t *testing.T) {
	_, err := newTranscoder([]string{"true"}, "nope")
	if err == nil {
		t.Fatal("unexpected transcoder result")
	}

	tr, err := newTranscoder([]string{"true"}, "pcma")
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.GetMedias()[0].Codecs) != 1 {
		t.Fatal("unexpected transcoder result")
	}

	tr, err = newTranscoder([]string{"true"}, "")
	if err != nil {
		t.Fatal(err)
	}
	// PCM input also takes G.711 microphones
	media := tr.GetMedias()[0]
	if media.MatchCodec(&core.Codec{Name: core.CodecPCMA, ClockRate: 8000}) == nil {
		t.Fatal("unexpected transcoder result")
	}
	if media.MatchCodec(&core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}) != nil {
		t.Fatal("unexpected transcoder result")
	}
}

func TestTranscoderUnknown(t *testing.T) {
	_, err := transcodeHandle("transcode:missing#output=aac")
	if err == nil {
		t.Fatal("unexpected transcoder result")
	}
}
