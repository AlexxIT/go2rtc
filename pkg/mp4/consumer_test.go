package mp4

import (
	"bytes"
	"testing"
	"testing/synctest"
	"time"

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
		{"Opus only", ParseCodecs(MimeOpus, true), "", false},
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

func TestConsumerAACEncode(t *testing.T) {
	rtpCodec := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 48000, 2, false))
	rtpCodec.PayloadType = 97
	rtpMedia := &core.Media{
		Kind:           core.KindAudio,
		Direction:      core.DirectionSendonly,
		Codecs:         []*core.Codec{rtpCodec},
		AllowTranscode: true,
	}

	for _, medias := range [][]*core.Media{
		nil,
		ParseCodecs(MimeAAC, true),
		ParseQuery(map[string][]string{"mp4": {""}}),
		{rtpMedia},
	} {
		c := NewConsumer(medias)
		defer c.Stop()
		codec := &core.Codec{Name: core.CodecPCML, ClockRate: 48000, Channels: 2, PayloadType: core.PayloadTypeRAW}
		src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{codec}}
		var dst *core.Media
		for _, media := range c.Medias {
			if media.Kind == core.KindAudio {
				dst = media
				break
			}
		}
		if dst == nil || !dst.AllowTranscode {
			t.Fatal("missing AAC encoding capability")
		}
		a, b := transcode.MatchMedia(src, dst)
		if a != codec || b == nil || b.Name != core.CodecAAC {
			t.Fatalf("unexpected AAC match: %v -> %v", a, b)
		}
		if err := c.AddTrack(dst, b, core.NewReceiver(src, a)); err != nil {
			t.Fatal(err)
		}
		defer c.Senders[0].Wait()
		defer c.Senders[0].Close()
		out := c.Senders[0].Codec
		if out.Name != core.CodecAAC || out.ClockRate != 48000 || out.Channels != 2 || out.IsRTP() ||
			c.muxer.codecs[0] != out || aac.LCConfig(out) == nil || codec.Name != core.CodecPCML || MimeCodecs(c.Codecs()) != MimeAAC {
			t.Fatalf("unexpected output codec: %v", out)
		}
		if init, err := c.muxer.GetInit(); err != nil || !bytes.Contains(init, []byte("esds")) {
			t.Fatalf("missing AAC sample entry: %v", err)
		}
	}
	if rtpCodec.PayloadType != 97 {
		t.Fatal("negotiated AAC codec modified")
	}
}

func TestConsumerSilentAudio(t *testing.T) {
	for _, tt := range []struct {
		name   string
		delay  time.Duration // of the first audio packet
		tracks int
	}{
		{"late audio", 500 * time.Millisecond, 2},
		{"silent audio", time.Minute, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := NewConsumer(nil)
				defer c.Stop()
				video := core.NewReceiver(&core.Media{}, &core.Codec{
					Name: core.CodecH264, ClockRate: 90000, PayloadType: core.PayloadTypeRAW,
				})
				audio := core.NewReceiver(&core.Media{}, &core.Codec{
					Name: core.CodecAAC, ClockRate: 8000, Channels: 1, FmtpLine: "config=1588", PayloadType: core.PayloadTypeRAW,
				})
				for i, track := range []*core.Receiver{video, audio} {
					if err := c.AddTrack(c.Medias[i], track.Codec, track); err != nil {
						t.Fatal(err)
					}
				}

				video.Input(&core.Packet{Payload: []byte{0, 0, 0, 1, 0x65}})
				synctest.Wait()
				defer time.AfterFunc(tt.delay, func() {
					audio.Input(&core.Packet{Payload: []byte{0}})
				}).Stop()

				init := &core.OnceBuffer{} // keeps the first write and ends WriteTo
				done := make(chan struct{})
				go func() {
					_, _ = c.WriteTo(init)
					close(done)
				}()
				select {
				case <-done:
				case <-time.After(3 * time.Second): // players give up waiting after that
					t.Fatal("no init segment in time")
				}

				if bytes.Contains(init.Buffer(), []byte("mp4a")) != (tt.tracks == 2) || len(c.Codecs()) != tt.tracks {
					t.Fatalf("expected %d tracks", tt.tracks)
				}
			})
		})
	}
}
