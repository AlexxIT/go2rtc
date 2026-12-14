package nut

import (
	"bytes"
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

func TestBackchannelSpeakerOnly(t *testing.T) {
	var header bytes.Buffer
	if err := WriteSpeakerHeader(&header, "PCMA/8000"); err != nil {
		t.Fatal(err)
	}

	// Ordinary NUT input must still reject streams without media.
	if _, err := Open(bytes.NewReader(header.Bytes())); err == nil {
		t.Fatal("accepted metadata-only header as media input")
	}

	d, err := NewDemuxer(bytes.NewReader(header.Bytes()))
	if err != nil || len(d.Streams) != 0 {
		t.Fatalf("metadata-only header: %v", err)
	}
	if _, err = d.ReadFrame(); err == nil {
		t.Fatal("accepted frame without streams")
	}

	p, err := OpenBackchannel(&header, &consumerBuffer{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()

	medias := p.GetMedias()
	if len(medias) != 1 || medias[0].Direction != core.DirectionSendonly || medias[0].Codecs[0].Name != core.CodecPCMA {
		t.Fatalf("medias: %v", medias)
	}
	if _, ok := p.(core.Consumer); !ok {
		t.Fatal("missing consumer")
	}
}
