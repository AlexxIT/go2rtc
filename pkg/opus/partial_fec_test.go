package opus

import (
	"io"
	"testing"
	"time"
)

func TestPartialFEC(t *testing.T) {
	// Missing internal SILK frames use approximate waveform PLC. Their
	// PCM need not match libopus, but the next decoded frame must recover.
	vectors := readFECVectors(t, "partial_fec")
	testFECVectors(t, vectors, -8, 6)

	for _, v := range vectors {
		if !v.Available {
			continue
		}
		p := fecPacket(t, v.Next)
		channels := int(parseChannels(p[0] >> 2 & 1))
		d, _ := NewDecoder(48000, channels)
		var pcm [11520]int16
		for _, packet := range v.Packets {
			if _, err := d.Decode(pcm[:], fecPacket(t, packet)); err != nil {
				t.Fatal(err)
			}
		}
		fallback := *d
		duration := time.Duration(v.Ms) * time.Millisecond
		if _, err := fallback.Conceal(pcm[:], duration); err != nil {
			t.Fatal(err)
		}
		if _, err := fallback.Decode(pcm[:], p); err != nil {
			t.Fatal(err)
		}
		// Relative to the reference, the next packet should be closer than
		// with the old whole-packet PLC fallback.
		errorEnergy := func(got []int16) int64 {
			var sum int64
			for i, want := range v.After {
				delta := int64(got[i]) - int64(want)
				sum += delta * delta
			}
			return sum
		}
		before := errorEnergy(pcm[:])
		if _, err := d.DecodeFEC(pcm[:], p, duration); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Decode(pcm[:], p); err != nil {
			t.Fatal(err)
		}
		if after := errorEnergy(pcm[:]); after >= before {
			t.Fatalf("next packet: partial FEC error %d, PLC error %d", after, before)
		}
	}
}

func TestPartialFECFormats(t *testing.T) {
	vectors := readFECVectors(t, "partial_fec")
	// Mono with missing leading frames, stereo with partial side LBRR,
	// and Hybrid stereo with only mid LBRR.
	for _, v := range []silkFECVector{vectors[0], vectors[5], vectors[len(vectors)-3]} {
		p := fecPacket(t, v.Next)
		duration := time.Duration(v.Ms) * time.Millisecond
		for _, rate := range []int{8000, 12000, 16000, 24000, 48000} {
			for _, channels := range []int{1, 2} {
				d, _ := NewDecoder(rate, channels)
				var pcm [11520]int16
				for _, packet := range v.Packets {
					if _, err := d.Decode(pcm[:], fecPacket(t, packet)); err != nil {
						t.Fatal(err)
					}
				}
				before, output := *d, pcm
				n := rate * v.Ms / 1000 * channels
				if got, err := d.DecodeFEC(pcm[:n-1], p, duration); got != 0 || err != io.ErrShortBuffer || *d != before || pcm != output {
					t.Fatal("short buffer changed state")
				}
				if got, err := d.DecodeFEC(pcm[:], p, duration); got != n || err != nil || d.decoder.finalRange != v.Rng {
					t.Fatalf("%d/%d: %d %v", rate, channels, got, err)
				}
				if got, err := d.Decode(pcm[:], p); got != n || err != nil || d.decoder.finalRange != v.NextRng {
					t.Fatalf("next packet: %d %v", got, err)
				}
			}
		}
	}
}
