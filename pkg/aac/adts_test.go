package aac

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func TestADTS(t *testing.T) {
	// FFmpeg MPEG-TS AAC (one packet)
	s := "fff15080021ffc210049900219002380fff15080021ffc212049900219002380" //...
	src, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	codec := ADTSToCodec(src)
	if got := codec.ClockRate; got != uint32(44100) {
		t.Fatalf("codec.ClockRate = %v, want %v", got, uint32(44100))
	}
	if got := codec.Channels; got != uint8(2) {
		t.Fatalf("codec.Channels = %v, want %v", got, uint8(2))
	}

	size := ReadADTSSize(src)
	if got := size; got != uint16(16) {
		t.Fatalf("size = %v, want %v", got, uint16(16))
	}

	dst := CodecToADTS(codec)
	WriteADTSSize(dst, size)

	if want, got := src[:len(dst)], dst; !((got == nil) == (want == nil) && bytes.Equal(got, want)) {
		t.Fatalf("dst = %x, want %x", got, want)
	}
}

func TestADTSFrameLengths(t *testing.T) {
	frame := []byte{0xff, 0xf1, 0x50, 0x80, 0, 0x1f, 0xfc, 1, 2}
	WriteADTSSize(frame, uint16(len(frame)))
	for _, n := range []uint16{0, 1, 6, 10, 8191} {
		bad := bytes.Clone(frame)
		bad[3] &= 0xfc
		bad[4] = 0
		bad[5] &= 0x1f
		WriteADTSSize(bad, n)
		if ADTStoRTP(bad) != nil || ADTSTimeSize(bad) != 0 {
			t.Fatalf("invalid ADTS size %d accepted", n)
		}
	}
	for _, bad := range [][]byte{frame[:6], append(bytes.Clone(frame), 1), {1, 2, 3, 4, 5, 6, 7}} {
		if ADTStoRTP(bad) != nil || ADTSTimeSize(bad) != 0 {
			t.Fatal("invalid ADTS data accepted")
		}
	}
	src := append(bytes.Clone(frame), frame...)
	b := ADTStoRTP(src)
	if len(b) != 6+len(src) || binary.BigEndian.Uint16(b) != 32 || !bytes.Equal(b[6:], src) {
		t.Fatalf("invalid RTP framing: %x", b)
	}
	if ADTSTimeSize(src) != 2*AUTime {
		t.Fatal("incorrect ADTS duration")
	}
	if ADTStoRTP(bytes.Repeat(frame, 4096)) != nil {
		t.Fatal("AU headers length overflow accepted")
	}
}
