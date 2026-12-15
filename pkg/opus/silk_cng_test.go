package opus

import (
	"fmt"
	"math"
	"slices"
	"testing"
	"time"
)

func TestSILKCNGLearning(t *testing.T) {
	for _, rate := range []int{8000, 12000, 16000} {
		for _, subframes := range []int{2, 4} {
			n := rate / 200 * subframes
			order := 10
			if rate == 16000 {
				order = 16
			}
			var lsf [16]int32
			for i := range lsf[:order] {
				lsf[i] = int32((i + 1) * 32767 / (order + 1))
			}
			var exc [320]int32
			for i := range exc[:n] {
				exc[i] = int32(i%7-3) << 14
			}
			var c silkCNG
			gain := int32(32 << 16)
			gains := [4]int32{gain, gain, gain, gain}
			c.decoded(lsf[:order], exc[:n], rate, silkVoiced, gains)
			if c != (silkCNG{}) {
				t.Fatal("speech must not train the noise model")
			}
			for i := 0; i < 40; i++ {
				c.decoded(lsf[:order], exc[:n], rate, silkInactive, gains)
			}
			if c.gain < gain*95/100 || c.gain > gain || c.seed != 3176576 {
				t.Fatal("noise estimate did not converge")
			}
			var dst [320]int16
			clone := c
			c.conceal(dst[:n], order, 16384, gain)
			if silkPLCEnergy(dst[:n]) != 0 {
				t.Fatal("CNG added noise when PLC already supplies enough energy")
			}
			c = clone
			c.conceal(dst[:n], order, 0, gain)
			var copyPCM [320]int16
			clone.conceal(copyPCM[:n], order, 0, gain)
			if silkPLCEnergy(dst[:n]) == 0 || c != clone || !slices.Equal(dst[:n], copyPCM[:n]) {
				t.Fatal("missing or non-deterministic comfort noise")
			}
			before := c
			c.decoded(lsf[:order], exc[:n], rate, silkUnvoiced, gains)
			clear(before.lpc[:])
			if c != before {
				t.Fatal("active frame changed the background estimate")
			}
			quiet := gain / 8
			c.decoded(lsf[:order], exc[:n], rate, silkInactive, [4]int32{quiet, quiet, quiet, quiet})
			if c.gain != quiet {
				t.Fatal("noise estimate did not adapt to lower gain")
			}
		}
	}
}

func TestSILKCNGReference(t *testing.T) {
	for i, v := range readFECVectors(t, "silk_cng") {
		packet := fecPacket(t, v.Next)
		channels := int(parseChannels(packet[0] >> 2 & 1))
		t.Run(fmt.Sprintf("%d/%d/%d", v.Rate, channels, i), func(t *testing.T) {
			d, _ := NewDecoder(48000, channels)
			var pcm [11520]int16
			for _, p := range v.Packets {
				if _, err := d.Decode(pcm[:], fecPacket(t, p)); err != nil {
					t.Fatal(err)
				}
			}
			if d.decoder.silk.channels[0].cng.gain == 0 {
				t.Fatal("missing inactive-frame estimate")
			}
			// The prediction history must not include CNG: compare against
			// an otherwise identical decoder with its noise model cleared.
			without := *d
			for c := range without.decoder.silk.channels {
				without.decoder.silk.channels[c].cng = silkCNG{}
			}
			var raw [11520]int16
			for i := 0; i < 5; i++ {
				n, err := d.Conceal(pcm[:], 120*time.Millisecond)
				if n != len(v.Fec) || err != nil || d.decoder.finalRange != 0 {
					t.Fatal(n, err)
				}
				if n, err := without.Conceal(raw[:], 120*time.Millisecond); n != len(v.Fec) || err != nil {
					t.Fatal(n, err)
				}
				for c := 0; c < channels; c++ {
					if d.decoder.silk.channels[c].synthesis != without.decoder.silk.channels[c].synthesis {
						t.Fatal("comfort noise contaminated speech prediction")
					}
				}
			}
			// Noise samples need not match; the background level should.
			e, want := silkPLCEnergy(pcm[:len(v.Fec)]), silkPLCEnergy(v.Fec)
			if e == 0 || want == 0 || math.Abs(10*math.Log10(float64(e)/float64(want))) > 3 {
				t.Fatalf("comfort noise level: energy %d, reference %d", e, want)
			}
			if e <= silkPLCEnergy(raw[:len(v.Fec)]) {
				t.Fatal("no sustained background noise")
			}
			n, err := d.Decode(pcm[:], packet)
			if n != len(v.After) || err != nil || d.decoder.finalRange != v.NextRng {
				t.Fatal("next packet", n, err)
			}
			d.Reset()
			for _, c := range d.decoder.silk.channels {
				if c.cng != (silkCNG{}) {
					t.Fatal("Reset retained comfort noise")
				}
			}
		})
	}
}
