package opus

import (
	"testing"
	"time"
)

func TestSideFEC(t *testing.T) {
	vectors := readFECVectors(t, "side_fec")
	// Side LBRR can be decoded even when the corresponding mid frame
	// and stereo predictor are absent. Conceal mid and reuse the predictor.
	testFECVectors(t, vectors, 30, 20)

	for _, v := range vectors {
		p := fecPacket(t, v.Next)
		frames, err := splitFrames(p)
		if err != nil || len(frames) != 1 {
			t.Fatal("expected one Opus frame")
		}
		r := newRangeDecoder(frames[0])
		h := decodeSILKHeader(&r, max(1, v.Ms/20), 2)
		if h.lbrr[1]&^h.lbrr[0] == 0 {
			t.Fatal("expected side redundancy without corresponding mid")
		}

		d, _ := NewDecoder(48000, 2)
		var pcm [11520]int16
		for _, packet := range v.Packets {
			if _, err := d.Decode(pcm[:], fecPacket(t, packet)); err != nil {
				t.Fatal(err)
			}
		}
		fallback := *d
		duration := time.Duration(v.Ms) * time.Millisecond
		errorEnergy := func(want []int16) int64 {
			var sum int64
			for i, x := range want {
				delta := int64(pcm[i]) - int64(x)
				sum += delta * delta
			}
			return sum
		}

		if _, err := fallback.Conceal(pcm[:], duration); err != nil {
			t.Fatal(err)
		}
		before := errorEnergy(v.Fec)
		if _, err := fallback.Decode(pcm[:], p); err != nil {
			t.Fatal(err)
		}
		after := errorEnergy(v.After)

		if n, err := d.DecodeFEC(pcm[:], p, duration); err != nil || n != len(v.Fec) {
			t.Fatalf("FEC: %d %v", n, err)
		}
		if errorEnergy(v.Fec) >= before {
			t.Fatal("side FEC did not improve on native PLC")
		}
		if _, err := d.Decode(pcm[:], p); err != nil {
			t.Fatal(err)
		}
		if errorEnergy(v.After) >= after {
			t.Fatal("side FEC did not improve prediction of the next packet")
		}
	}
}
