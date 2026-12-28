package exec

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/nut"
	"github.com/pion/rtp"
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

// microphone is a consumer with a G.722 backchannel, like a WebRTC client
type microphone struct {
	track *core.Receiver
	core.Connection
}

func (m *microphone) GetTrack(media *core.Media, codec *core.Codec) (*core.Receiver, error) {
	m.track = core.NewReceiver(media, codec)
	m.Receivers = append(m.Receivers, m.track)
	return m.track, nil
}

func (m *microphone) AddTrack(*core.Media, *core.Codec, *core.Receiver) error { return nil }
func (m *microphone) Start() error                                            { return nil }

func TestTranscoderAutomatic(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	log = zerolog.Nop()
	cam := &camera{
		Connection: core.Connection{Medias: []*core.Media{{
			Kind: core.KindAudio, Direction: core.DirectionSendonly,
			Codecs: []*core.Codec{{Name: core.CodecELD, ClockRate: 16000, Channels: 1}},
		}}},
		tracks: make(chan *core.Receiver, 1),
		done:   make(chan struct{}),
	}
	streams.HandleFunc("testcam", func(string) (core.Producer, error) { return cam, nil })

	// The stand-in encoder waits for 320 mono PCM samples before sending NUT.
	path := filepath.Join(t.TempDir(), "output.nut")
	if err := os.WriteFile(path, nutAudio(t, aac.TypeAACELD, true), 0600); err != nil {
		t.Fatal(err)
	}
	source := "sh -c 'dd bs=1 count=640 of=/dev/null 2>/dev/null; cat \"$1\"; cat >/dev/null' sh \"" + path + "\"#audio=pcml/16000#output=eld/16000/1"
	if err := registerTranscoder("testeld", source); err != nil {
		t.Fatal(err)
	}

	stream, err := streams.New("transcoder_test", "testcam:")
	if err != nil {
		t.Fatal(err)
	}

	mic := &microphone{Connection: core.Connection{Medias: []*core.Media{{
		Kind: core.KindAudio, Direction: core.DirectionRecvonly,
		Codecs: []*core.Codec{{Name: core.CodecPCMA, ClockRate: 8000}, {Name: core.CodecG722, ClockRate: 8000}},
	}}}}

	// the camera doesn't take G.722, so the transcoder is used automatically
	if err := stream.AddConsumer(mic); err != nil {
		t.Fatal(err)
	}

	defer stream.RemoveConsumer(mic)
	mic.track.Input(&rtp.Packet{Payload: make([]byte, 160)})
	select {
	case track := <-cam.tracks:
		if track.Codec.Name != core.CodecELD {
			t.Fatal("unexpected transcoder result")
		}
		if mic.track.Codec.Name != core.CodecG722 {
			t.Fatal(mic.track.Codec)
		}
		if track.Codec.ClockRate != 16000 || track.Codec.Channels != 1 {
			t.Fatal(track.Codec)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the camera got no track")
	}

}

func TestTranscoderAudio(t *testing.T) {
	_, err := newTranscoder([]string{"true"}, "nope", nil, nil)
	if err == nil {
		t.Fatal("unexpected transcoder result")
	}

	tr, err := newTranscoder([]string{"true"}, "pcma", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.GetMedias()[0].Codecs) != 1 {
		t.Fatal("unexpected transcoder result")
	}

	tr, err = newTranscoder([]string{"true"}, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// PCM input also takes G.722 microphones
	media := tr.GetMedias()[0]
	if media.MatchCodec(&core.Codec{Name: core.CodecG722, ClockRate: 8000}) == nil {
		t.Fatal("unexpected transcoder result")
	}
	if media.MatchCodec(&core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}) != nil {
		t.Fatal("unexpected transcoder result")
	}
}

func TestTranscoderRequiresOutput(t *testing.T) {
	err := registerTranscoder("missing", "encoder")
	if err == nil {
		t.Fatal("unexpected transcoder result")
	}
}

func nutAudio(t *testing.T, profile byte, short bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	m, err := nut.NewMuxer(&buf, []nut.Stream{{
		Class: 1, Tag: "mp4a", TimeBase: nut.TimeBase{Num: 1, Den: 16000},
		SampleRate: 16000, Channels: 1, Extra: aac.EncodeConfig(profile, 16000, 1, short),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err = m.WriteFrame(nut.Frame{Data: []byte{1, 2, 3}}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestEncoderOutput(t *testing.T) {
	lc, eld := nutAudio(t, aac.TypeAACLC, false), nutAudio(t, aac.TypeAACELD, true)
	for _, tc := range []struct {
		data   []byte
		output string
		ok     bool
	}{
		{lc, "aac/16000", true}, {eld, "eld/16000", true},
		{lc, "eld/16000", false}, {eld, "aac/16000", false},
		{nutAudio(t, aac.TypeAACELD, false), "eld/16000", false},
		{eld, "eld/24000", false}, {eld, "eld/16000/2", false},
	} {
		_, err := openAudio(bytes.NewReader(tc.data), core.ParseCodecString(tc.output))
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.output, err)
		}
	}
}
