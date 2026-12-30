package nut

import (
	"bytes"
	"errors"
	"testing"
)

func TestMetadata(t *testing.T) {
	for _, metadata := range []bool{false, true} {
		var b bytes.Buffer
		m, err := NewMuxer(&b, []Stream{{
			Class: classAudio, Tag: "ALAW", TimeBase: TimeBase{1, 8000},
			SampleRate: 8000, Channels: 1,
		}})
		if err != nil {
			t.Fatal(err)
		}

		if metadata {
			for _, tag := range [][2]string{{"title", "camera"}, {"speaker", "PCMA/8000"}} {
				if err = m.WriteMetadata(tag[0], tag[1]); err != nil {
					t.Fatal(err)
				}
			}
		}

		if err = m.WriteFrame(Frame{Key: true, Data: []byte{1, 2, 3}}); err != nil {
			t.Fatal(err)
		}
		if err = m.WriteMetadata("late", "tag"); !errors.Is(err, errInvalid) {
			t.Fatalf("late metadata: %v", err)
		}

		d, err := NewDemuxer(&b)
		if err != nil {
			t.Fatal(err)
		}
		tags, err := d.ReadMetadata()
		if err != nil {
			t.Fatal(err)
		}
		if metadata {
			if len(tags) != 2 || tags["title"] != "camera" || tags["speaker"] != "PCMA/8000" {
				t.Fatal(tags)
			}
		} else if len(tags) != 0 {
			t.Fatal(tags)
		}

		f, err := d.ReadFrame()
		if err != nil || !bytes.Equal(f.Data, []byte{1, 2, 3}) {
			t.Fatalf("frame: %+v, %v", f, err)
		}
	}
}

func TestMetadataOtherTypes(t *testing.T) {
	// An integer, a typed binary value and a string in a single INFO packet.
	b := appendFields(nil, 0, 0, 0, 0, 3, 1)
	b = append(b, 'n')
	b = appendFields(b, 7, 1) // positive integer 4
	b = append(b, 'b')
	b = appendFields(b, 4, 1)
	b = append(b, 'x')
	b = appendFields(b, 1)
	b = append(b, 0xff)
	b = appendFields(b, 1)
	b = append(b, 's')
	b = appendFields(b, 2, 1)
	b = append(b, 'v')

	initCRC()
	tags, err := readMetadata(b, nil)
	if err != nil || len(tags) != 1 || tags["s"] != "v" {
		t.Fatalf("tags: %v, %v", tags, err)
	}
	if _, err = readMetadata(b[:len(b)-1], nil); err == nil {
		t.Fatal("accepted truncated tag")
	}
}
