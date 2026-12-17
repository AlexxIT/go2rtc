package pipe

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
)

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
		if err := p.Wait(); !errors.Is(err, io.ErrShortWrite) {
			t.Fatalf("Wait = %v, want %v", err, io.ErrShortWrite)
		}
		if got := p.sent.Load(); got != 2 {
			t.Fatalf("p.sent.Load() = %v, want %v", got, 2)
		}
	}
}

type partialPipeWriter struct{}

func (partialPipeWriter) Write(b []byte) (int, error) { return len(b) / 2, io.ErrShortWrite }
func (partialPipeWriter) Close() error                { return nil }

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
				if !transcode.SameFormat(codec, dst) {
					t.Fatal("header must describe the output format")
				}
				return []byte("head")
			}
			track := core.NewReceiver(nil, tt.src)
			if err := p.AddTrack(media, dst, track); err != nil {
				t.Fatal(err)
			}
			if !transcode.SameFormat(p.Senders[0].Codec, dst) {
				t.Fatal("sender must advertise the output format")
			}
			track.WriteRTP(&core.Packet{Payload: tt.payload})
			if err := p.Stop(); err != nil {
				t.Fatal(err)
			}
			if err := p.Wait(); err != nil {
				t.Fatal(err)
			}
			want := append([]byte("head"), tt.want...)
			if !bytes.Equal(wr.Bytes(), want) || p.sent.Load() != int64(len(want)) {
				t.Fatalf("wrong output: got %d bytes, want %d", wr.Len(), len(want))
			}
		})
	}
}

// A codec-only request preserves the input rate and channels for both copy
// and conversion. Check the actual output bytes, not just the negotiated codec.
func TestBackchannelAutoFormat(t *testing.T) {
	for _, name := range []string{core.CodecPCML, core.CodecPCMU} {
		t.Run(name, func(t *testing.T) {
			wr := &bufferPipeWriter{}
			p, err := NewBackchannel(wr, "s16le")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = p.Stop() })

			src := &core.Codec{Name: name, ClockRate: 22050, Channels: 2}
			input := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{src}}
			media := p.GetMedias()[0]
			dst, matched := transcode.MatchMedia(media, input)
			if dst != media.Codecs[0] || matched != src || transcode.MatchCodec(media, src) != dst {
				t.Fatalf("unexpected match: %v -> %v", matched, dst)
			}

			track := core.NewReceiver(input, src)
			if err = p.AddTrack(media, dst, track); err != nil {
				t.Fatal(err)
			}
			out := p.Senders[0].Codec
			if out.Name != core.CodecPCML || out.ClockRate != src.ClockRate || out.Channels != src.Channels {
				t.Fatalf("unexpected output codec: %v", out)
			}
			if name == core.CodecPCML && out != src {
				t.Fatal("expected passthrough")
			}

			payload, want := []byte{1, 2, 3, 4, 5, 6, 7, 8}, []byte{1, 2, 3, 4, 5, 6, 7, 8}
			if name == core.CodecPCMU {
				payload, want = bytes.Repeat([]byte{0xff}, 4), make([]byte, 8)
			}
			track.WriteRTP(&core.Packet{Payload: payload})
			if err = p.Stop(); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(wr.Bytes(), want) {
				t.Fatalf("unexpected payload: %x, want %x", wr.Bytes(), want)
			}
		})
	}
}

// An explicit mono request can copy mono even outside the
// transcoder's supported sample rates.
func TestBackchannelAutoMono(t *testing.T) {
	p, err := NewBackchannel(&bufferPipeWriter{}, "s16le//1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Stop() })

	src := &core.Codec{Name: core.CodecPCML, ClockRate: 192000, Channels: 1}
	input := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{src}}
	media := p.GetMedias()[0]
	dst := media.Codecs[0]

	if a, b := transcode.MatchMedia(media, input); a != dst || b != src {
		t.Fatalf("unexpected backchannel match: %v -> %v", b, a)
	}
	if a, b := transcode.MatchMedia(input, media); a != src || b != dst {
		t.Fatalf("unexpected forward match: %v -> %v", a, b)
	}
	if transcode.MatchCodec(media, src) != dst {
		t.Fatal("unexpected reconnect match")
	}

	if err = p.AddTrack(media, dst, core.NewReceiver(input, src)); err != nil {
		t.Fatal(err)
	}
	if p.Senders[0].Codec != src {
		t.Fatal("expected passthrough")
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
	track := core.NewReceiver(nil, &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2})
	if err := p.AddTrack(media, media.Codecs[0], track); err == nil {
		t.Fatal("unsupported conversion was accepted")
	}
	if wr.Len() != 0 || len(p.Senders) != 0 {
		t.Fatal("invalid conversion changed the pipe or sender list")
	}
}

type bufferPipeWriter struct{ bytes.Buffer }

func (*bufferPipeWriter) Close() error { return nil }

// A write-only endpoint must not create receivers via an embedded Connection.
func TestBackchannelRejectsGetTrack(t *testing.T) {
	p, err := NewBackchannel(&bufferPipeWriter{}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Stop() })

	media := p.GetMedias()[0]
	track, err := p.GetTrack(media, media.Codecs[0])
	if track != nil || !errors.Is(err, core.ErrCantGetTrack) {
		t.Fatalf("GetTrack = %v, %v; want nil, ErrCantGetTrack", track, err)
	}
	if len(p.Receivers) != 0 {
		t.Fatal("write-only endpoint created a receiver")
	}
}
