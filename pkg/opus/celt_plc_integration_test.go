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
	vectors := append(readFECVectors(t, "celt_plc"), readFECVectors(t, "celt_pitch_plc")...)
	for i, v := range vectors {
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
			s := &d.decoder.celt
			units := len(v.Fec) / f.channels / 120
			if d.plc.lost != 0 || s.lossDuration != units || d.decoder.finalRange != 0 || s.filter.history == before.decoder.celt.filter.history || s.mdct == before.decoder.celt.mdct {
				t.Fatal("native CELT history did not advance")
			}
			// The first ten fixtures use noise PLC; the rest start with
			// pitch PLC, switching to spectral noise for prolonged loss.
			if i >= 10 && units <= 40 {
				if s.plcPitch == 0 || s.seed != before.decoder.celt.seed || s.energy != before.decoder.celt.energy {
					t.Fatal("pitch PLC changed the entropy or energy state")
				}
			} else if s.plcPitch != 0 || s.seed == before.decoder.celt.seed {
				t.Fatal("noise PLC did not advance its random seed")
			}
			if s.filter.old != before.decoder.celt.filter.old || s.filter.current != before.decoder.celt.filter.current || s.prev1 != before.decoder.celt.prev1 || s.prev2 != before.decoder.celt.prev2 {
				t.Fatal("PLC changed pitch filter parameters or log energy history")
			}

			// libopus may select a different pitch or PLC mode. Check
			// regression bounds, not decoder conformance or perceptual quality.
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
			fecFloor, nextFloor := -4.0, -1.0
			if i >= 10 {
				// Broad per-vector bounds include the difficult long-loss
				// cases rather than hiding them in an average.
				fecFloor = []float64{30, 10, 55, 55, 55, 6, 3, 60, 0, 3, 0}[i-10]
				nextFloor = []float64{40, 15, 60, 55, 55, 5, 0, 60, -2, 0, -26}[i-10]
			}
			check(pcm[:n], v.Fec, fecFloor)
			n, err = d.Decode(pcm[:], packet)
			if err != nil || n != len(v.After) || d.decoder.finalRange != v.NextRng || d.decoder.celt.lossDuration != 0 || d.plc.lost != 0 {
				t.Fatal("recovery", n, err)
			}
			check(pcm[:n], v.After, nextFloor)
		})
	}
}

func TestCELTPLCFormats(t *testing.T) {
	vectors := readFECVectors(t, "celt_plc")
	vectors = append(vectors[:8], vectors[10:]...)
	vectors = append(vectors, readFECVectors(t, "celt_pitch_plc")[0:2]...)
	for _, v := range vectors {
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
				pitch := d.decoder.celt.findPLCPitch()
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
					if a.decoder.celt.lossDuration != units || a.plc.lost != 0 || a.decoder.finalRange != 0 {
						t.Fatal("native CELT PLC not used")
					}
					if pitch != 0 && units <= 40 {
						if a.decoder.celt.plcPitch != pitch || a.decoder.celt.seed != d.decoder.celt.seed {
							t.Fatal("native pitch PLC not used")
						}
					} else if a.decoder.celt.plcPitch != 0 || a.decoder.celt.seed == d.decoder.celt.seed {
						t.Fatal("native noise PLC not used")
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

func TestCELTPitchOutputFormat(t *testing.T) {
	v := readFECVectors(t, "celt_pitch_plc")[0]
	a, _ := NewDecoder(48000, 2)
	b, _ := NewDecoder(8000, 1)
	var pcm [11520]int16
	for _, p := range v.Packets {
		packet := fecPacket(t, p)
		for _, d := range []*FixedDecoder{a, b} {
			if _, err := d.Decode(pcm[:], packet); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := 0; i < 6; i++ {
		for _, d := range []*FixedDecoder{a, b} {
			if _, err := d.Conceal(pcm[:], 20*time.Millisecond); err != nil {
				t.Fatal(err)
			}
		}
		if a.decoder != b.decoder || a.decoder.celt.lossDuration != (i+1)*8 {
			t.Fatal("output format affected CELT prediction")
		}
		if (a.decoder.celt.plcPitch != 0) != (i < 5) {
			t.Fatal("wrong pitch/noise transition", i)
		}
	}
}

func BenchmarkCELTPitchPLC(b *testing.B) {
	for _, channels := range []int{1, 2} {
		b.Run(fmt.Sprint(channels), func(b *testing.B) {
			var state FixedDecoder
			state.rate, state.channels = 48000, channels
			state.decoder.mode = "celt"
			s := &state.decoder.celt
			s.channels, s.end = channels, 21
			for i := range s.filter.history[0] {
				x := float32(5000 * math.Sin(2*math.Pi*float64(i)/240))
				s.filter.history[0][i], s.filter.history[1][i] = x, -x
			}
			var pcm [1920]int16
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				d := state
				if _, err := d.Conceal(pcm[:], 20*time.Millisecond); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
