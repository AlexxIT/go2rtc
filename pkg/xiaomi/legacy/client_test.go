package legacy

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/tutk"
)

// Frame layout from the Aqara G2 (lumi.camera.gwagl01) report in issue #2620:
// 8 byte nonce, flag 1, two LE uint32 (offset, size), then Annex B data.
func g2Frame(flag byte, annexb ...byte) []byte {
	b := []byte{1, 2, 3, 4, 5, 6, 7, 8, flag}
	b = append(b, 0, 0, 0, 0)                 // offset
	b = append(b, byte(len(annexb)), 0, 0, 0) // size
	return append(b, annexb...)
}

func TestDecodePayloadAqaraG2H264(t *testing.T) {
	key := make([]byte, 32)
	start := []byte{0, 0, 0, 1, 0x67, 0x42, 0x00, 0x2a}
	payload := g2Frame(1, start...)

	got, err := decodePayload(ModelAqaraG2, tutk.CodecH264, payload, key)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(start) {
		t.Fatalf("H264 must use the video decoder: got %x, want %x", got, start)
	}
}
