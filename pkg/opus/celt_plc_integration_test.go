package opus

import (
	"fmt"
	"io"
	"math"
	"slices"
	"testing"
	"time"
)

func TestCELTPLCReference(t *testing.T) {
	for i, v := range readFECVectors(t, "celt_plc") {
		packet := fecPacket(t, v.Next)
		f, _ := celtFrameFromTOC(packet[0])
		t.Run(fmt.Sprintf("%d/%d/%d/%d", f.end, f.lm, f.channels, i), func(t *testing.T) {
			d, _ := NewDecoder(48000, f.channels)
			var pcm [11520]int16
			for _, p := range v.Packets {
				if _, err := d.Decode(pcm[:], fecPacket(t, p)); err != nil {
					t.Fatal(err)
				}
			}
			before := *d
			duration := time.Duration(len(v.Fec)/f.channels) * time.Second / 48000
			n, err := d.Conceal(pcm[:], duration)
			if err != nil || n != len(v.Fec) {
				t.Fatal(n, err)
			}
			// The last two fixtures have reliable pitch and deliberately keep
			// the old PCM path until native CELT pitch PLC is implemented.
			if i >= 10 {
				var want [11520]int16
				before.plc.conceal(want[:n], 48000, f.channels)
				if *d != before || !slices.Equal(pcm[:n], want[:n]) || !d.plc.voiced {
					t.Fatal("periodic audio did not use PCM pitch PLC")
				}
			} else {
				s := &d.decoder.celt
				if d.plc.lost != 0 || s.lossDuration != len(v.Fec)/f.channels/120 || d.decoder.finalRange != 0 || s.seed == before.decoder.celt.seed || s.filter.history == before.decoder.celt.filter.history || s.mdct == before.decoder.celt.mdct {
					t.Fatal("native CELT history did not advance")
				}
				if s.filter.old != before.decoder.celt.filter.old || s.filter.current != before.decoder.celt.filter.current || s.prev1 != before.decoder.celt.prev1 || s.prev2 != before.decoder.celt.prev2 {
					t.Fatal("noise PLC changed pitch filter parameters or log energy history")
				}
			}

			// libopus uses pitch PLC even for some noise inputs. Our noise
			// synthesis is not sample-equivalent; check broad regression
			// bounds, not decoder conformance or perceptual quality.
			check := func(got, want []int16, floor float64) {
				t.Helper()
				var energy, noise float64
				for i, x := range want {
					e := float64(x) - float64(got[i])
					energy += float64(x) * float64(x)
					noise += e * e
				}
				if noise != 0 && !(10*math.Log10(energy/noise) >= floor) {
					t.Fatalf("reference PCM SNR %.2f dB (want %.0f)", 10*math.Log10(energy/noise), floor)
				}
			}
			check(pcm[:n], v.Fec, -4)
			n, err = d.Decode(pcm[:], packet)
			if err != nil || n != len(v.After) || d.decoder.finalRange != v.NextRng || d.decoder.celt.lossDuration != 0 || d.plc.lost != 0 {
				t.Fatal("recovery", n, err)
			}
			check(pcm[:n], v.After, -1)
		})
	}
}

func TestCELTPLCFormats(t *testing.T) {
	for _, v := range readFECVectors(t, "celt_plc")[:8] {
		packet := fecPacket(t, v.Next)
		for _, rate := range []int{8000, 12000, 16000, 24000, 48000} {
			for _, channels := range []int{1, 2} {
				d, _ := NewDecoder(rate, channels)
				var pcm [11520]int16
				for _, p := range v.Packets {
					if _, err := d.Decode(pcm[:], fecPacket(t, p)); err != nil {
						t.Fatal(err)
					}
				}
				native := d.plc.pitch(rate, channels) == 0
				for units := 1; units <= 48; units++ {
					a, b := *d, *d
					n := rate / 400 * channels * units
					one, split := make([]int16, n+1), make([]int16, n+1)
					one[n], split[n] = 123, 123
					duration := time.Duration(units) * 2500 * time.Microsecond
					if got, err := a.Conceal(one[:n-1], duration); got != 0 || err != io.ErrShortBuffer || a != *d || !slices.Equal(one, split) {
						t.Fatal("short buffer changed state", err)
					}
					if got, err := a.Conceal(one, duration); got != n || err != nil {
						t.Fatal(got, err)
					}
					if native {
						if a.decoder.celt.lossDuration != units || a.plc.lost != 0 || a.decoder.celt.seed == d.decoder.celt.seed || a.decoder.finalRange != 0 {
							t.Fatal("native CELT PLC not used")
						}
					} else if a.decoder != d.decoder || a.plc.lost == 0 {
						t.Fatal("PCM pitch PLC not used")
					}
					// Native CELT uses the largest supported frame that fits.
					// Splitting at those same boundaries must be bit-exact.
					for i := 0; i < units; {
						step := 8
						for step > units-i {
							step /= 2
						}
						start := i * rate / 400 * channels
						end := (i + step) * rate / 400 * channels
						if got, err := b.Conceal(split[start:end], time.Duration(step)*2500*time.Microsecond); got != end-start || err != nil {
							t.Fatal(got, err)
						}
						i += step
					}
					if a != b || !slices.Equal(one, split) || one[n] != 123 {
						t.Fatalf("%d/%d/%d: chunk-dependent PLC", rate, channels, units)
					}
					if got, err := a.Decode(pcm[:], packet); got != PacketSamples(packet)*rate/48000*channels || err != nil || a.decoder.celt.lossDuration != 0 || a.decoder.finalRange != v.NextRng {
						t.Fatal("recovery", got, err)
					}
				}
				// Pending transition redundancy must still use PCM fallback.
				d.decoder.prevRedundancy = true
				before := d.decoder
				if _, err := d.Conceal(pcm[:], 20*time.Millisecond); err != nil || d.decoder != before || d.plc.lost == 0 {
					t.Fatal("pending transition used native CELT PLC", err)
				}
			}
		}
	}
}
