package opus

import (
	"encoding/hex"
	"testing"
)

func TestSILKHeader(t *testing.T) {
	// Synthetic range-coded prefixes; expected flags and state calculated
	// with an independent cumulative-frequency decoder.
	tests := []struct {
		data             string
		frames, channels int
		vad, lbrr        [2]uint8
		rng              uint32
		tell             int
	}{
		{"dcf18838d5", 1, 2, [2]uint8{1, 0}, [2]uint8{1, 1}, 0x8000000, 5},
		{"6c401a1bc6", 2, 1, [2]uint8{2, 0}, [2]uint8{2, 0}, 0x3500000, 7},
		{"76130e460c", 2, 2, [2]uint8{2, 1}, [2]uint8{3, 1}, 0x3e1c0000, 11},
		{"d58e44f058", 3, 2, [2]uint8{3, 2}, [2]uint8{5, 7}, 0x2670000, 15},
		{"6f7a15e1ad", 3, 2, [2]uint8{6, 7}, [2]uint8{0, 4}, 0x14800000, 12},
	}
	for _, tt := range tests {
		t.Run(tt.data, func(t *testing.T) {
			b, err := hex.DecodeString(tt.data)
			if err != nil {
				t.Fatal(err)
			}
			d := newRangeDecoder(b)
			h := decodeSILKHeader(&d, tt.frames, tt.channels)
			if h.vad != tt.vad || h.lbrr != tt.lbrr {
				t.Fatalf("header = %+v, want VAD %v LBRR %v", h, tt.vad, tt.lbrr)
			}
			if d.rng != tt.rng || d.tell() != tt.tell {
				t.Fatalf("range = %#x, tell = %d", d.rng, d.tell())
			}
		})
	}
}
