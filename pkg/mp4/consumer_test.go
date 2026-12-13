package mp4

import (
	"bytes"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
)

func TestConsumerFLAC(t *testing.T) {
	for _, tt := range []struct {
		name      string
		medias    []*core.Media
		wantCodec string
		allow     bool
	}{
		{"MSE FLAC", ParseCodecs(MimeFlac, true), core.CodecFLAC, true},
		{"HTTP FLAC", ParseQuery(map[string][]string{"mp4": {"flac"}}), core.CodecFLAC, true},
		{"explicit FLAC", ParseQuery(map[string][]string{"audio": {"flac"}}), core.CodecFLAC, true},
		{"legacy PCM filter", ParseQuery(map[string][]string{"audio": {"pcml"}}), core.CodecPCML, false},
		{"legacy MP4", ParseQuery(map[string][]string{"mp4": {""}}), "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := NewConsumer(tt.medias)
			defer c.Stop()
			src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{
				{Name: core.CodecPCML, ClockRate: 16000, PayloadType: core.PayloadTypeRAW},
			}}
			for _, media := range c.Medias {
				if media.Kind != core.KindAudio {
					continue
				}
				if media.AllowTranscode != tt.allow {
					t.Fatal("unexpected transcoding capability")
				}
				a, b := transcode.MatchMedia(src, media)
				if tt.wantCodec == "" {
					if a != nil || b != nil {
						t.Fatal("unexpected PCM match without FLAC support")
					}
					return
				}
				if a != src.Codecs[0] || b == nil || b.Name != tt.wantCodec {
					t.Fatalf("unexpected match %v, %v", a, b)
				}
				if err := c.AddTrack(media, b, core.NewReceiver(src, a)); err != nil {
					t.Fatal(err)
				}
				defer c.Senders[0].Wait()
				defer c.Senders[0].Close()
				// The sender, MIME type and muxer must describe the encoded output.
				codec := c.Senders[0].Codec
				if codec.Name != core.CodecFLAC || codec.ClockRate != 16000 || codec.Channels != 1 || codec.IsRTP() {
					t.Fatalf("unexpected output codec %v", codec)
				}
				if MimeCodecs(c.Codecs()) != MimeFlac || c.muxer.codecs[0] != codec || a.Name != core.CodecPCML {
					t.Fatal("incorrect output metadata or modified input codec")
				}
				init, err := c.muxer.GetInit()
				if err != nil || !bytes.Contains(init, []byte("fLaC")) || !bytes.Contains(init, []byte("dfLa")) {
					t.Fatalf("missing FLAC sample entry or STREAMINFO: %v", err)
				}
				return
			}
			t.Fatal("missing audio media")
		})
	}
}

func TestConsumerG722(t *testing.T) {
	c := NewConsumer(ParseCodecs(MimeFlac, true))
	defer c.Stop()
	codec := &core.Codec{Name: core.CodecG722, ClockRate: 8000, PayloadType: 9}
	src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{codec}}
	media := c.Medias[0]
	a, b := transcode.MatchMedia(src, media)
	if a != codec || b == nil || b.Name != core.CodecFLAC {
		t.Fatalf("unexpected FLAC match: %v, %v", a, b)
	}
	if err := c.AddTrack(media, b, core.NewReceiver(src, a)); err != nil {
		t.Fatal(err)
	}
	defer c.Senders[0].Wait()
	defer c.Senders[0].Close()
	out := c.Senders[0].Codec
	if out.Name != core.CodecFLAC || out.ClockRate != 16000 || out.Channels != 1 || out.IsRTP() {
		t.Fatalf("unexpected output codec: %v", out)
	}
	if MimeCodecs(c.Codecs()) != MimeFlac || c.muxer.codecs[0] != out || a.Name != core.CodecG722 {
		t.Fatal("incorrect output metadata or modified input codec")
	}
	if _, err := c.muxer.GetInit(); err != nil {
		t.Fatal(err)
	}
}

func TestConsumerAAC(t *testing.T) {
	for _, want := range []string{core.CodecFLAC, core.CodecAAC} {
		t.Run(want, func(t *testing.T) {
			dst := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: []*core.Codec{{Name: core.CodecFLAC}}}
			if want == core.CodecAAC {
				dst.Codecs = append(dst.Codecs, &core.Codec{Name: core.CodecAAC})
			}
			c := NewConsumer([]*core.Media{dst})
			defer c.Stop()
			codec := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 48000, 2, false))
			src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{codec}}
			a, b := transcode.MatchMedia(src, dst)
			if a != codec || b == nil || b.Name != want {
				t.Fatalf("unexpected match: %v -> %v", a, b)
			}
			if err := c.AddTrack(dst, b, core.NewReceiver(src, a)); err != nil {
				t.Fatal(err)
			}
			defer c.Senders[0].Wait()
			defer c.Senders[0].Close()
			out := c.Senders[0].Codec
			if out.Name != want || out.ClockRate != 48000 || out.Channels != 2 || out.IsRTP() ||
				c.muxer.codecs[0] != out || codec.Name != core.CodecAAC {
				t.Fatalf("unexpected output codec %v", out)
			}
			if _, err := c.muxer.GetInit(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
