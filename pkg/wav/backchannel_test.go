package wav

import (
	"bytes"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
)

func TestBackchannelInvalidAudioNumbers(t *testing.T) {
	for _, audio := range []string{
		"s16le/-1", "alaw/-1", "alaw/4294967296", "alaw/abc",
		"s16le/48000/-1", "s16le/48000/256", "s16le/48000/abc",
		"s16le/0", "s16le/4294967295",
	} {
		_, err := NewBackchannel(nil, audio)
		if err == nil {
			t.Fatalf("expected an error for %v", audio)
		}
	}
}

// The destination advertises codec names only; the actual input determines
// the WAV header in either direction and after reconnect.
func TestBackchannelMatch(t *testing.T) {
	for _, tt := range []struct {
		src   *core.Codec
		index int
	}{
		{&core.Codec{Name: core.CodecPCMA, ClockRate: 8000}, 0},
		{&core.Codec{Name: core.CodecPCMU, ClockRate: 11025, Channels: 1}, 1},
		{&core.Codec{Name: core.CodecPCML, ClockRate: 22050, Channels: 2}, 2},
		{&core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}, -1},
	} {
		src := tt.src
		t.Run(src.String(), func(t *testing.T) {
			wr := &backchannelWriter{}
			p, err := NewBackchannel(wr, "")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = p.Stop() })

			dst := p.GetMedias()[0]
			if len(dst.Codecs) != 3 || dst.AllowTranscode {
				t.Fatal("expected three copy-only codecs")
			}
			for _, codec := range dst.Codecs {
				if codec.ClockRate != 0 || codec.Channels != 0 {
					t.Fatal("expected unspecified rate and channels")
				}
			}

			input := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{src}}
			var wantDst, wantSrc *core.Codec
			if tt.index >= 0 {
				wantDst, wantSrc = dst.Codecs[tt.index], src
				if wantDst.Name != src.Name {
					t.Fatalf("unexpected advertised codec: %v", wantDst)
				}
			}
			if a, b := transcode.MatchMedia(dst, input); a != wantDst || b != wantSrc {
				t.Fatalf("backchannel = %v, %v; want %v, %v", a, b, wantDst, wantSrc)
			}
			if a, b := transcode.MatchMedia(input, dst); a != wantSrc || b != wantDst {
				t.Fatalf("forward = %v, %v; want %v, %v", a, b, wantSrc, wantDst)
			}
			if got := transcode.MatchCodec(dst, src); got != wantDst {
				t.Fatalf("reconnect = %v, want %v", got, wantDst)
			}
			if wantDst == nil {
				return
			}

			track := core.NewReceiver(input, src)
			if err = p.AddTrack(dst, wantDst, track); err != nil {
				t.Fatal(err)
			}
			codec, err := ReadHeader(bytes.NewReader(wr.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			if codec.Name != src.Name || codec.ClockRate != src.ClockRate || codec.Channels != max(src.Channels, 1) {
				t.Fatalf("WAV header = %v, want %v", codec, src)
			}
		})
	}
}

func TestBackchannelProbe(t *testing.T) {
	p, err := NewBackchannel(nil, "")
	if err != nil {
		t.Fatal(err)
	}
	dst := p.GetMedias()[0]
	for _, name := range []string{core.CodecAny, core.CodecAll, core.CodecPCMA} {
		query := &core.Codec{Name: name}
		src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{query}}
		if a, b := transcode.MatchMedia(dst, src); a != dst.Codecs[0] || b != query {
			t.Fatalf("probe %s = %v, %v", name, a, b)
		}
	}
}

// A fixed WAV format uses the same converter as a raw PCM backchannel.
func TestBackchannelTranscode(t *testing.T) {
	wr := &backchannelWriter{}
	p, err := NewBackchannel(wr, "s16le/16000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Stop() })

	src := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000}
	input := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{src}}
	media := p.GetMedias()[0]
	dst, matched := transcode.MatchMedia(media, input)
	if dst != media.Codecs[0] || matched != src {
		t.Fatalf("unexpected match: %v -> %v", matched, dst)
	}

	track := core.NewReceiver(input, src)
	if err = p.AddTrack(media, dst, track); err != nil {
		t.Fatal(err)
	}
	track.WriteRTP(&core.Packet{Payload: bytes.Repeat([]byte{0xff}, 160)})
	if err = p.Stop(); err != nil {
		t.Fatal(err)
	}

	r := bytes.NewReader(wr.Bytes())
	codec, err := ReadHeader(r)
	if err != nil || !transcode.SameFormat(codec, dst) {
		t.Fatalf("WAV header = %v, %v; want %v", codec, err, dst)
	}
	if payload := wr.Bytes()[wr.Len()-r.Len():]; !bytes.Equal(payload, make([]byte, 640)) {
		t.Fatalf("unexpected payload: %d bytes", len(payload))
	}
}

type backchannelWriter struct{ bytes.Buffer }

func (*backchannelWriter) Close() error { return nil }
