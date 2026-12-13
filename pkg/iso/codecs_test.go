package iso

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestWriteAudioFLAC(t *testing.T) {
	for _, rate := range []uint32{44100, 48000, 96000} {
		for _, channels := range []uint16{1, 2} {
			m := NewMovie(0)
			m.WriteAudio(core.CodecFLAC, channels, rate, nil)
			b := m.Bytes()

			entryRate := rate
			if rate == 96000 {
				entryRate = 48000
			}
			if string(b[4:8]) != "fLaC" || binary.BigEndian.Uint16(b[24:]) != channels ||
				binary.BigEndian.Uint32(b[32:]) != entryRate<<16 {
				t.Fatalf("incorrect FLAC sample entry: %x", b)
			}

			// dfLa contains a full-box header followed by STREAMINFO.
			if string(b[40:44]) != "dfLa" || binary.BigEndian.Uint32(b[62:])>>12 != rate ||
				uint16(b[64]>>1&7)+1 != channels {
				t.Fatalf("incorrect FLAC STREAMINFO: %x", b)
			}
		}
	}
}

func TestWriteAudioAAC(t *testing.T) {
	for _, tt := range []struct {
		rate, entry uint32
		conf        []byte
	}{
		{44100, 44100, []byte{0x12, 0x10}}, // AAC-LC stereo
		{64000, 64000, []byte{0x11, 0x10}},
		{88200, 44100, []byte{0x10, 0x90}},
		{96000, 48000, []byte{0x10, 0x10}},
	} {
		m := NewMovie(0)
		m.WriteAudio(core.CodecAAC, 2, tt.rate, tt.conf)
		b := m.Bytes()
		if binary.BigEndian.Uint32(b[32:]) != tt.entry<<16 {
			t.Fatalf("%d Hz: wrong sample entry rate: %x", tt.rate, b[32:36])
		}
		// Keep the full sample rate in the original AudioSpecificConfig.
		desc := append([]byte{5, 0x80, 0x80, 0x80, 2}, tt.conf...)
		if !bytes.Contains(b, desc) {
			t.Fatalf("%d Hz: missing AAC config", tt.rate)
		}
	}
}
