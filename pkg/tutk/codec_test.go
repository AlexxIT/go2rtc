package tutk

import "testing"

func TestGetSampleRateAndFrameInfoSampleRate(t *testing.T) {
	wantRates := []uint32{8000, 11025, 12000, 16000, 22050, 24000, 32000, 44100, 48000}

	for idx, want := range wantRates {
		for _, extraBits := range []byte{0x00, 0x02, 0x03, 0xC2} {
			flags := byte(idx<<2) | extraBits
			if got := GetSampleRate(flags); got != want {
				t.Fatalf("GetSampleRate(0x%02x) = %d, want %d", flags, got, want)
			}
			if got := (&FrameInfo{Flags: flags}).SampleRate(); got != want {
				t.Fatalf("FrameInfo{Flags: 0x%02x}.SampleRate() = %d, want %d", flags, got, want)
			}
		}
	}

	for idx := len(wantRates); idx <= 0x0F; idx++ {
		for _, extraBits := range []byte{0x00, 0x02, 0xC3} {
			flags := byte(idx<<2) | extraBits
			if got := GetSampleRate(flags); got != 0 {
				t.Fatalf("GetSampleRate(0x%02x) = %d, want 0", flags, got)
			}
			if got := (&FrameInfo{Flags: flags}).SampleRate(); got != 16000 {
				t.Fatalf("FrameInfo{Flags: 0x%02x}.SampleRate() = %d, want 16000", flags, got)
			}
		}
	}
}
