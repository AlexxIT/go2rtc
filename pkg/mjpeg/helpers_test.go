package mjpeg

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"
)

// testFrames returns a small JPEG and the same frame without its Huffman
// tables, as many USB cameras send it.
func testFrames(t *testing.T) (encoded, withoutDHT []byte) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewYCbCr(image.Rect(0, 0, 32, 24), image.YCbCrSubsampleRatio420), nil); err != nil {
		t.Fatal(err)
	}
	encoded = buf.Bytes()

	// The encoder writes its DHT segment right before SOS.
	dht := bytes.Index(encoded, []byte{0xFF, markerDHT})
	sos := bytes.Index(encoded, []byte{0xFF, markerSOS})
	if dht < 0 || sos < dht {
		t.Fatal("unexpected JPEG layout")
	}
	withoutDHT = append(bytes.Clone(encoded[:dht]), encoded[sos:]...)
	if _, err := jpeg.Decode(bytes.NewReader(withoutDHT)); err == nil {
		t.Fatal("frame without tables must not decode")
	}
	return encoded, withoutDHT
}

func TestInjectDHT(t *testing.T) {
	encoded, withoutDHT := testFrames(t)

	// afterSOI puts a segment or fill bytes at the start of a frame.
	afterSOI := func(frame []byte, b ...byte) []byte {
		return append(append([]byte{0xFF, markerSOI}, b...), frame[2:]...)
	}
	// Comment segments that hold the bytes of a marker.
	dhtBytes := []byte{0xFF, 0xFE, 0, 4, 0xFF, markerDHT}
	sosBytes := []byte{0xFF, 0xFE, 0, 4, 0xFF, markerSOS}

	tests := []struct {
		name  string
		frame []byte
		fixed bool
	}{
		{"adds missing tables", withoutDHT, true},
		{"keeps existing tables", encoded, false},
		{"ignores DHT bytes inside a segment", afterSOI(withoutDHT, dhtBytes...), true},
		{"ignores SOS bytes inside a segment", afterSOI(withoutDHT, sosBytes...), true},
		{"keeps existing tables after such a segment", afterSOI(encoded, sosBytes...), false},
		{"skips fill bytes", afterSOI(withoutDHT, 0xFF, 0xFF), true},
		{"keeps a segment that runs past the end", []byte{0xFF, markerSOI, 0xFF, 0xE0, 0xFF, 0xFF, 0, 0}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := InjectDHT(tt.frame)
			if !tt.fixed {
				if !bytes.Equal(got, tt.frame) {
					t.Fatal("frame was changed")
				}
				return
			}
			if len(got) != len(tt.frame)+dhtSize {
				t.Fatalf("len = %d, want %d", len(got), len(tt.frame)+dhtSize)
			}
			if _, err := jpeg.Decode(bytes.NewReader(got)); err != nil {
				t.Fatal(err)
			}
		})
	}

	// A frame cut short at any point must not panic.
	for n := range withoutDHT {
		InjectDHT(withoutDHT[:n])
	}
}
