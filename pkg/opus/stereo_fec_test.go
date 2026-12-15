package opus

import (
	"io"
	"testing"
	"time"
)

func TestStereoFEC(t *testing.T) {
	testFECVectors(t, readFECVectors(t, "stereo_fec"), 30, 30)
}

func TestStereoFECFormats(t *testing.T) {
	vectors := readFECVectors(t, "stereo_fec")
	// Complete LBRR in SILK and Hybrid, and side-only redundancy.
	side := readFECVectors(t, "side_fec")
	for _, v := range []silkFECVector{vectors[0], vectors[12], side[0], side[len(side)-1]} {
		packet := fecPacket(t, v.Next)
		duration := time.Duration(v.Ms) * time.Millisecond
		for _, rate := range []int{8000, 12000, 16000, 24000, 48000} {
			for _, channels := range []int{1, 2} {
				d, _ := NewDecoder(rate, channels)
				var pcm [11520]int16
				for _, p := range v.Packets {
					if _, err := d.Decode(pcm[:], fecPacket(t, p)); err != nil {
						t.Fatal(err)
					}
				}
				before, output := *d, pcm
				n := rate * v.Ms / 1000 * channels
				if got, err := d.DecodeFEC(pcm[:n-1], packet, duration); got != 0 || err != io.ErrShortBuffer || *d != before || pcm != output {
					t.Fatal("short buffer changed state")
				}
				mono := append([]byte(nil), packet...)
				mono[0] &^= 4
				if got, err := d.DecodeFEC(pcm[:], mono, duration); got != 0 || err != nil || *d != before || pcm != output {
					t.Fatal("channel change modified state")
				}

				if got, err := d.DecodeFEC(pcm[:], packet, duration); got != n || err != nil || d.decoder.finalRange != v.Rng {
					t.Fatalf("%d/%d: %d %v", rate, channels, got, err)
				}
				if channels == 2 {
					different := false
					for i := 0; i < n; i += 2 {
						different = different || pcm[i] != pcm[i+1]
					}
					if !different {
						t.Fatal("stereo FEC lost side channel")
					}
				}
				if got, err := d.Decode(pcm[:], packet); got != n || err != nil || d.decoder.finalRange != v.NextRng {
					t.Fatalf("next packet: %d %v", got, err)
				}
			}
		}
	}
}
