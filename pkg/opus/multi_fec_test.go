package opus

import (
	"io"
	"slices"
	"testing"
	"time"
)

func TestMultiFrameFEC(t *testing.T) {
	vectors := readFECVectors(t, "multi_fec")
	// The PLC prefix is approximate. Include difficult cases as well as
	// SILK and Hybrid packets with two, three and six compressed frames.
	testFECVectors(t, vectors, 2, 6)
}

func TestMultiFrameFECFormats(t *testing.T) {
	for _, v := range readFECVectors(t, "multi_fec") {
		packet := fecPacket(t, v.Next)
		frames, err := splitFrames(packet)
		if err != nil || len(frames) < 2 {
			t.Fatal("expected multiple Opus frames")
		}
		frameDuration := parseFrameSize(packet[0] >> 3)
		if !v.Available {
			channels := int(parseChannels(packet[0] >> 2 & 1))
			count := max(1, int(frameDuration/(20*time.Millisecond)))
			hasLBRR := func(frame []byte) bool {
				r := newRangeDecoder(frame)
				h := decodeSILKHeader(&r, count, channels)
				return h.lbrr[0]|h.lbrr[1] != 0
			}
			if hasLBRR(frames[0]) || !hasLBRR(frames[1]) {
				t.Fatal("expected LBRR only in a later frame")
			}
		}
		duration := time.Duration(v.Ms) * time.Millisecond
		// Strip the packet framing; only the first frame can contain LBRR
		// for the immediately preceding loss.
		first := append([]byte{packet[0] &^ 3}, frames[0]...)
		for _, rate := range []int{8000, 12000, 16000, 24000, 48000} {
			for _, channels := range []int{1, 2} {
				d, _ := NewDecoder(rate, channels)
				var pcm, want [11520]int16
				for _, p := range v.Packets {
					if _, err := d.Decode(pcm[:], fecPacket(t, p)); err != nil {
						t.Fatal(err)
					}
				}
				before, output := *d, pcm
				if !v.Available {
					if n, err := d.DecodeFEC(pcm[:], packet, duration); n != 0 || err != nil || *d != before || pcm != output {
						t.Fatal("unavailable first-frame LBRR changed state")
					}
					continue
				}

				samples := rate * v.Ms / 1000 * channels
				if n, err := d.DecodeFEC(pcm[:samples-1], packet, duration); n != 0 || err != io.ErrShortBuffer || *d != before || pcm != output {
					t.Fatal("short buffer changed state")
				}
				for _, invalid := range []time.Duration{frameDuration - 10*time.Millisecond, 125 * time.Millisecond, 121 * time.Millisecond, duration - time.Millisecond} {
					if n, err := d.DecodeFEC(pcm[:], packet, invalid); n != 0 || err != nil || *d != before || pcm != output {
						t.Fatal("invalid loss duration changed state")
					}
				}

				// A combined recovery must match separate calls to Conceal
				// and DecodeFEC, including all prediction and FIR history.
				separate := before
				prefix, err := separate.Conceal(want[:], duration-frameDuration)
				if err != nil {
					t.Fatal(err)
				}
				n, err := separate.DecodeFEC(want[prefix:], first, frameDuration)
				if err != nil || prefix+n != samples {
					t.Fatalf("separate recovery: %d + %d %v", prefix, n, err)
				}
				if n, err := d.DecodeFEC(pcm[:], packet, duration); n != samples || err != nil || *d != separate || !slices.Equal(pcm[:n], want[:samples]) {
					t.Fatalf("combined recovery differs: %d/%d/%d ms: %d %v", rate, channels, v.Ms, n, err)
				}

				// The received packet may have a different number of frames
				// than the lost packet. FEC duration follows the first frame.
				*d = before
				separate = before
				n, err = separate.DecodeFEC(want[:], first, frameDuration)
				if err != nil || n == 0 {
					t.Fatal("first-frame recovery failed")
				}
				if got, err := d.DecodeFEC(pcm[:], packet, frameDuration); got != n || err != nil || *d != separate || !slices.Equal(pcm[:got], want[:n]) {
					t.Fatal("FEC depended on later frames")
				}
			}
		}
	}
}
