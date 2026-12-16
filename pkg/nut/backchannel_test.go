package nut

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
)

func TestBackchannel(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()

	p, err := NewBackchannel(&Producer{}, w, "PCMA/8000")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()

	media := p.GetMedias()[0]
	codec := media.Codecs[0]
	if media.Direction != core.DirectionSendonly || !media.AllowTranscode || codec.Name != core.CodecPCMA || codec.ClockRate != 8000 {
		t.Fatal(media)
	}

	// Bound the reads, including the first reverse NUT header.
	timer := time.AfterFunc(5*time.Second, func() { _ = r.Close() })
	defer timer.Stop()

	track := core.NewReceiver(media, codec)
	if err = p.AddTrack(media, codec, track); err != nil {
		t.Fatal(err)
	}
	track.WriteRTP(&rtp.Packet{Payload: []byte{1, 2, 3}})

	d, err := NewDemuxer(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Streams) != 1 || d.Streams[0].Tag != "ALAW" {
		t.Fatal(d.Streams)
	}
	frame, err := d.ReadFrame()
	if err != nil || !bytes.Equal(frame.Data, []byte{1, 2, 3}) {
		t.Fatalf("frame: %+v, %v", frame, err)
	}

	// Reattach a microphone without starting a second NUT stream.
	track.Close()
	src := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000}
	track = core.NewReceiver(media, src)
	if err = p.AddTrack(media, codec, track); err != nil {
		t.Fatal(err)
	}
	data := []byte{4, 5, 6}
	want := transcode.Bytes(codec, src)(data)
	track.WriteRTP(&rtp.Packet{Payload: data})

	next, err := d.ReadFrame()
	if err != nil || !bytes.Equal(next.Data, want) || next.PTS < frame.PTS {
		t.Fatalf("next frame: %+v, %v", next, err)
	}
}

func TestBackchannelReattachAfterWriteError(t *testing.T) {
	r, w := io.Pipe()
	_ = r.Close()

	p, err := NewBackchannel(nil, w, "PCMA/8000")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()

	media := p.GetMedias()[0]
	codec := media.Codecs[0]
	track := core.NewReceiver(media, codec)
	if err = p.AddTrack(media, codec, track); err != nil {
		t.Fatal(err)
	}

	// Drain the sender after writing to the closed pipe.
	track.WriteRTP(&rtp.Packet{Payload: []byte{1, 2, 3}})
	track.Close()
	p.Senders[0].Close()
	p.Senders[0].Wait()

	track = core.NewReceiver(media, codec)
	if err = p.AddTrack(media, codec, track); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("reattach error = %v, want %v", err, io.ErrClosedPipe)
	}
}

func TestBackchannelMetadata(t *testing.T) {
	for _, speaker := range []bool{false, true} {
		var b bytes.Buffer
		m, err := NewMuxer(&b, []Stream{{
			Class: 1, Tag: "ALAW", TimeBase: TimeBase{Num: 1, Den: 8000},
			SampleRate: 8000, Channels: 1,
		}})
		if err != nil {
			t.Fatal(err)
		}
		if speaker {
			if err = m.WriteMetadata("speaker", ""); err != nil {
				t.Fatal(err)
			}
		}
		if err = m.WriteFrame(Frame{Key: true, Data: []byte{1, 2, 3}}); err != nil {
			t.Fatal(err)
		}

		p, err := Open(&b)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := p.WithBackchannel(&consumerBuffer{}, "PCMA/8000")
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := conn.(core.Consumer); ok != speaker {
			t.Fatalf("speaker=%v: %T", speaker, conn)
		}
		if speaker {
			codec := conn.GetMedias()[1].Codecs[0]
			if codec.Name != core.CodecPCMA || codec.ClockRate != 8000 {
				t.Fatal(codec)
			}
		}
		frame, err := p.demuxer.ReadFrame()
		if err != nil || !bytes.Equal(frame.Data, []byte{1, 2, 3}) {
			t.Fatalf("frame: %+v, %v", frame, err)
		}
		_ = conn.Stop()
	}
}

func TestBackchannelSpeakerOnly(t *testing.T) {
	var b bytes.Buffer
	if err := WriteSpeakerHeader(&b, ""); err != nil {
		t.Fatal(err)
	}

	p, err := Open(bytes.NewReader(b.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.GetMedias()) != 0 {
		t.Fatal(p.GetMedias())
	}
	if _, err = p.demuxer.ReadFrame(); err == nil {
		t.Fatal("accepted frame without streams")
	}

	conn, err := p.WithBackchannel(&consumerBuffer{}, "PCMA/8000")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Stop()
	medias := conn.GetMedias()
	if len(medias) != 1 || medias[0].Direction != core.DirectionSendonly || medias[0].Codecs[0].Name != core.CodecPCMA {
		t.Fatalf("speaker: %v", medias)
	}
	if _, ok := conn.(core.Consumer); !ok {
		t.Fatal("missing consumer")
	}

	b.Reset()
	m, err := NewMuxer(&b, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.WriteFrame(Frame{Key: true, Data: []byte{1}}); err == nil {
		t.Fatal("wrote a frame without streams")
	}
	// Empty containers can be opened, but do not advertise a speaker
	// unless metadata actually requests one.
	p, err = Open(&b)
	if err != nil {
		t.Fatal(err)
	}
	conn, err = p.WithBackchannel(&consumerBuffer{}, "PCMA/8000")
	if err != nil || conn != p || len(conn.GetMedias()) != 0 {
		t.Fatalf("empty container: %v, %v", conn, err)
	}
	_ = conn.Stop()
}

func TestBackchannelAuto(t *testing.T) {
	for _, tc := range []struct {
		codec core.Codec
		tag   string
		rate  uint32
		ch    uint8
		data  []byte
	}{
		{core.Codec{Name: core.CodecPCML, ClockRate: 24000, Channels: 2}, "PSD\x10", 24000, 2, []byte{1, 2, 3, 4}},
		{core.Codec{Name: core.CodecPCMA, ClockRate: 8000}, "ALAW", 8000, 1, []byte{1, 2, 3}},
		{core.Codec{Name: core.CodecG722, ClockRate: 8000}, "\x8f\x02\x00\x00", 16000, 1, []byte{1, 2, 3}},
		{core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}, "Opus", 48000, 2, []byte{0xf8, 0xff, 0xfe}},
		{core.Codec{Name: core.CodecAAC, ClockRate: 16000, Channels: 1, PayloadType: core.PayloadTypeRAW, FmtpLine: "config=1408"}, "\xff\x00\x00\x00", 16000, 1, []byte{1, 2, 3}},
	} {
		t.Run(tc.codec.String(), func(t *testing.T) {
			var b consumerBuffer
			p, err := NewBackchannel(nil, &b, "")
			if err != nil {
				t.Fatal(err)
			}
			defer p.Stop()

			media := p.GetMedias()[0]
			if media.AllowTranscode {
				t.Fatal("ANY must not request transcoding")
			}
			remote := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{&tc.codec}}
			codec, src := transcode.MatchMedia(media, remote)
			if codec != media.Codecs[0] || codec.Name != core.CodecAny || src != &tc.codec {
				t.Fatalf("no passthrough match: %v, %v", codec, src)
			}
			if input, selected := transcode.MatchMedia(remote, media); input != src || selected != codec {
				t.Fatalf("play selected a different codec: %v", selected)
			}
			track := core.NewReceiver(remote, src)
			if err = p.AddTrack(media, codec, track); err != nil {
				t.Fatal(err)
			}
			track.WriteRTP(&rtp.Packet{Payload: tc.data})
			p.Senders[0].Close()
			p.Senders[0].Wait()

			d, err := NewDemuxer(&b)
			if err != nil {
				t.Fatal(err)
			}
			if len(d.Streams) != 1 || d.Streams[0].Tag != tc.tag || d.Streams[0].SampleRate != tc.rate || d.Streams[0].Channels != tc.ch {
				t.Fatalf("streams: %+v", d.Streams)
			}
			frame, err := d.ReadFrame()
			if err != nil || !bytes.Equal(frame.Data, tc.data) {
				t.Fatalf("frame: %+v, %v", frame, err)
			}
		})
	}
}

func TestBackchannelAutoReattach(t *testing.T) {
	var b consumerBuffer
	p, err := NewBackchannel(nil, &b, "")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()

	media := p.GetMedias()[0]
	data := []byte{1, 2, 3}
	pcma := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}
	pcmu := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000}
	for _, src := range []*core.Codec{pcma, pcmu} {
		codec := transcode.MatchCodec(media, src)
		if codec != media.Codecs[0] || codec.Name != core.CodecAny {
			t.Fatalf("unexpected match: %v", codec)
		}
		track := core.NewReceiver(media, src)
		if err = p.AddTrack(media, codec, track); err != nil {
			t.Fatal(err)
		}
		track.WriteRTP(&rtp.Packet{Payload: data})
		p.Senders[0].Close()
		p.Senders[0].Wait()
	}

	// The second track must use the first stream's format, not a new header.
	d, err := NewDemuxer(&b)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Streams) != 1 || d.Streams[0].Tag != "ALAW" {
		t.Fatal(d.Streams)
	}
	first, err := d.ReadFrame()
	if err != nil || !bytes.Equal(first.Data, data) {
		t.Fatalf("first frame: %+v, %v", first, err)
	}
	want := transcode.Bytes(pcma, pcmu)(data)
	second, err := d.ReadFrame()
	if err != nil || !bytes.Equal(second.Data, want) || second.PTS < first.PTS {
		t.Fatalf("second frame: %+v, %v", second, err)
	}
}
