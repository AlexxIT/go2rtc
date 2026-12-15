package opus

import "testing"

func TestPacketSamples(t *testing.T) {
	for _, tc := range []struct {
		packet []byte
		want   int
	}{
		{nil, 0},
		{[]byte{0x00}, 480},  // SILK 10 ms
		{[]byte{0x19}, 5760}, // two SILK 60 ms frames
		{[]byte{0x82}, 240},  // two CELT 2.5 ms frames
		{[]byte{0xf8}, 960},
		{[]byte{0xfb, 6}, 5760},
		{[]byte{0x83, 0xF0}, 5760}, // 48 frames, VBR and padding flags
		{[]byte{0xfb}, 0},
		{[]byte{0xfb, 0}, 0},
		{[]byte{0xfb, 7}, 0},
		{[]byte{0x83, 49}, 0},
	} {
		if got := PacketSamples(tc.packet); got != tc.want {
			t.Fatalf("%x: got %d samples, want %d", tc.packet, got, tc.want)
		}
	}
}
