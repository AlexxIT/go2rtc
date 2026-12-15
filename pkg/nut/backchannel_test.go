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
			if err = m.WriteMetadata("speaker", "PCMA/8000"); err != nil {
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
		conn, err := p.WithBackchannel(&consumerBuffer{})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := conn.(core.Consumer); ok != speaker {
			t.Fatalf("speaker=%v: %T", speaker, conn)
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
	if err := WriteSpeakerHeader(&b, "PCMA/8000"); err != nil {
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

	conn, err := p.WithBackchannel(&consumerBuffer{})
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
	conn, err = p.WithBackchannel(&consumerBuffer{})
	if err != nil || conn != p || len(conn.GetMedias()) != 0 {
		t.Fatalf("empty container: %v, %v", conn, err)
	}
	_ = conn.Stop()
}
