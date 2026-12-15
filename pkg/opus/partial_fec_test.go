package opus

import (
	"io"
	"testing"
	"time"
)

func TestPartialFEC(t *testing.T) {
	// Missing internal SILK frames use excitation PLC. The output is
	// approximate, but both the recovered and next frames must be close.
	vectors := readFECVectors(t, "partial_fec")
	testFECVectors(t, vectors, 6, 15)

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
		fallback.plc.conceal(pcm[:48*v.Ms*channels], 48000, channels)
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
	// Hybrid stereo with only mid LBRR, and trailing mid loss in SILK.
	for _, v := range []silkFECVector{vectors[0], vectors[5], vectors[len(vectors)-3], vectors[3], readFECVectors(t, "trailing_fec")[2]} {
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

func TestTrailingFEC(t *testing.T) {
	vectors := readFECVectors(t, "trailing_fec")
	// The last internal mid frame is missing. Native SILK PLC must
	// advance the prediction history after the available LBRR frames.
	testFECVectors(t, vectors, 18, 6)

	for _, v := range vectors {
		p := fecPacket(t, v.Next)
		frames, err := splitFrames(p)
		if err != nil || len(frames) != 1 {
			t.Fatal("expected one Opus frame")
		}
		r := newRangeDecoder(frames[0])
		channels := int(parseChannels(p[0] >> 2 & 1))
		h := decodeSILKHeader(&r, v.Ms/20, channels)
		if h.lbrr[0] == 0 || h.lbrr[0]&(1<<(v.Ms/20-1)) != 0 {
			t.Fatal("expected trailing mid loss")
		}

		d, _ := NewDecoder(48000, channels)
		pcm := make([]int16, 5760*channels)
		for _, packet := range v.Packets {
			if _, err := d.Decode(pcm, fecPacket(t, packet)); err != nil {
				t.Fatal(err)
			}
		}
		fallback := *d
		duration := time.Duration(v.Ms) * time.Millisecond
		errorEnergy := func(got, want []int16) int64 {
			var sum int64
			for i, x := range want {
				delta := int64(got[i]) - int64(x)
				sum += delta * delta
			}
			return sum
		}
		if _, err := fallback.Conceal(pcm, duration); err != nil {
			t.Fatal(err)
		}
		before := errorEnergy(pcm, v.Fec)
		if _, err := fallback.Decode(pcm, p); err != nil {
			t.Fatal(err)
		}
		after := errorEnergy(pcm, v.After)

		if _, err := d.DecodeFEC(pcm, p, duration); err != nil {
			t.Fatal(err)
		}
		if errorEnergy(pcm, v.Fec) >= before {
			t.Fatal("FEC did not improve on native PLC")
		}
		if _, err := d.Decode(pcm, p); err != nil {
			t.Fatal(err)
		}
		if errorEnergy(pcm, v.After) >= after {
			t.Fatal("FEC did not improve prediction of the next packet")
		}
	}
}
