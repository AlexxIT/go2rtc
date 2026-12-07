package aac

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestADTS(t *testing.T) {
	// FFmpeg MPEG-TS AAC (one packet)
	s := "fff15080021ffc210049900219002380fff15080021ffc212049900219002380" //...
	src, err := hex.DecodeString(s)
	require.Nil(t, err)

	codec := ADTSToCodec(src)
	require.Equal(t, uint32(44100), codec.ClockRate)
	require.Equal(t, uint8(2), codec.Channels)

	size := ReadADTSSize(src)
	require.Equal(t, uint16(16), size)

	dst := CodecToADTS(codec)
	WriteADTSSize(dst, size)

	require.Equal(t, src[:len(dst)], dst)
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
