package opus

import (
	"bytes"
	"reflect"
	"testing"
)

func TestSplitFrames(t *testing.T) {
	large := bytes.Repeat([]byte{1}, 252)
	maxFrame := bytes.Repeat([]byte{1}, 1275)

	for _, tt := range []struct {
		name   string
		packet []byte
		frames [][]byte
	}{
		{"single", []byte{0x48, 1, 2}, [][]byte{{1, 2}}},
		{"empty frame", []byte{0x48}, [][]byte{{}}},
		{"two CBR", []byte{0x49, 1, 2}, [][]byte{{1}, {2}}},
		{"two VBR", []byte{0x4A, 1, 1, 2, 3}, [][]byte{{1}, {2, 3}}},
		{"two VBR long", append(append([]byte{0x4A, 252, 0}, large...), 2), [][]byte{large, {2}}},
		{"max frame", append([]byte{0x48}, maxFrame...), [][]byte{maxFrame}},
		{"multiple CBR", []byte{0x4B, 3, 1, 2, 3}, [][]byte{{1}, {2}, {3}}},
		{"multiple VBR", []byte{0x4B, 0x83, 1, 2, 1, 2, 3, 4}, [][]byte{{1}, {2, 3}, {4}}},
		{"padding", []byte{0x4B, 0x42, 2, 1, 2, 0, 0}, [][]byte{{1}, {2}}},
		{"long padding", append([]byte{0x4B, 0x41, 255, 0, 1}, make([]byte, 254)...), [][]byte{{1}}},
		{"VBR padding", []byte{0x4B, 0xC2, 1, 1, 1, 2, 3, 0}, [][]byte{{1}, {2, 3}}},
		{"120 ms", []byte{0x4B, 6, 1, 2, 3, 4, 5, 6}, [][]byte{{1}, {2}, {3}, {4}, {5}, {6}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			frames, err := splitFrames(tt.packet)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(frames, tt.frames) {
				t.Fatalf("got %v, want %v", frames, tt.frames)
			}
		})
	}
}

func TestSplitFramesInvalid(t *testing.T) {
	for _, tt := range []struct {
		name   string
		packet []byte
	}{
		{"empty", nil},
		{"unequal CBR", []byte{0x49, 1}},
		{"missing VBR length", []byte{0x4A}},
		{"truncated VBR length", []byte{0x4A, 252}},
		{"invalid VBR length", []byte{0x4A, 2, 1}},
		{"missing count", []byte{0x4B}},
		{"zero count", []byte{0x4B, 0}},
		{"too many frames", []byte{0x83, 49}},
		{"too long", []byte{0x4B, 7}},
		{"missing padding length", []byte{0x4B, 0x41}},
		{"invalid padding length", []byte{0x4B, 0x41, 2, 0}},
		{"truncated long padding", append([]byte{0x4B, 0x41, 255}, bytes.Repeat([]byte{255}, 254)...)},
		{"oversized frame", append([]byte{0x48}, make([]byte, 1276)...)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := splitFrames(tt.packet); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func FuzzSplitFrames(f *testing.F) {
	f.Add([]byte{0x48, 1})
	f.Add([]byte{0x4B, 0xC2, 1, 1, 1, 2, 3, 0})
	f.Fuzz(func(t *testing.T, b []byte) {
		frames, err := splitFrames(b)
		if err != nil {
			return
		}
		if len(frames) == 0 || len(frames) > 48 {
			t.Fatal("invalid frame count")
		}
		for _, frame := range frames {
			if len(frame) > 1275 {
				t.Fatal("invalid frame length")
			}
		}
	})
}
