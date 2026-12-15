package opus

import (
	"fmt"
	"io"
	"math"
	"slices"
	"testing"
	"time"
)

func TestHybridPLCReference(t *testing.T) {
	for i, v := range readFECVectors(t, "hybrid_plc") {
		packet := fecPacket(t, v.Next)
		channels := int(parseChannels(packet[0] >> 2 & 1))
		t.Run(fmt.Sprintf("%d/%d/%d", packet[0]>>3, channels, i), func(t *testing.T) {
			d, _ := NewDecoder(48000, channels)
			var pcm [11520]int16
			for _, p := range v.Packets {
				if _, err := d.Decode(pcm[:], fecPacket(t, p)); err != nil {
					t.Fatal(err)
				}
			}
			check := func(got, want []int16, minSNR float64) {
				t.Helper()
				if len(got) != len(want) {
					t.Fatal("wrong PCM length")
				}
				var energy, noise float64
				for i, x := range want {
					y := float64(x) - float64(got[i])
					energy += float64(x) * float64(x)
					noise += y * y
				}
				if noise != 0 && !(10*math.Log10(energy/noise) >= minSNR) {
					t.Fatalf("reference PCM SNR %.2f dB (want %.0f)", 10*math.Log10(energy/noise), minSNR)
				}
			}
			n, err := d.Conceal(pcm[:], time.Duration(v.Ms)*time.Millisecond)
			if err != nil || d.decoder.finalRange != 0 || d.decoder.silk.channels[0].plc.lost != 1 || d.decoder.celt.lossDuration != v.Ms*2/5 {
				t.Fatal("native Hybrid PLC not used", err)
			}
			// The first eight fixtures cover each bandwidth/duration/channel pair.
			// The remaining four include low-SNR and recovery regression cases.
			minLoss, minNext := 30.0, 10.0
			if i >= 8 {
				minLoss, minNext = 5, 5
			}
			check(pcm[:n], v.Fec, minLoss)
			n, err = d.Decode(pcm[:], packet)
			if err != nil || d.decoder.finalRange != v.NextRng || d.decoder.silk.channels[0].plc.lost != 0 || d.decoder.celt.lossDuration != 0 {
				t.Fatal("recovery", err)
			}
			check(pcm[:n], v.After, minNext)
		})
	}
}

func TestHybridPLCFormats(t *testing.T) {
	for _, v := range readFECVectors(t, "hybrid_plc")[:8] {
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
				for ms := 10; ms <= 120; ms += 10 {
					a, b := *d, *d
					n := rate * ms / 1000 * channels
					one, split := make([]int16, n+1), make([]int16, n+1)
					one[n], split[n] = 123, 123
					duration := time.Duration(ms) * time.Millisecond
					if got, err := a.Conceal(one[:n-1], duration); got != 0 || err != io.ErrShortBuffer || a != *d || !slices.Equal(one, split) {
						t.Fatal("short buffer changed state", err)
					}
					if got, err := a.Conceal(one, duration); got != n || err != nil {
						t.Fatal(got, err)
					}
					if a.decoder.celt.lossDuration != ms*2/5 || a.decoder.celt.seed == d.decoder.celt.seed || a.decoder.silk.channels[0].plc.lost != (ms+19)/20 || a.decoder.resampler == d.decoder.resampler || a.plc.lost != 0 {
						t.Fatal("native Hybrid history did not advance")
					}
					step := rate / 50 * channels
					for i := 0; i < n; i += step {
						m := min(step, n-i)
						if got, err := b.Conceal(split[i:i+m], time.Duration(m/channels)*time.Second/time.Duration(rate)); got != m || err != nil {
							t.Fatal(got, err)
						}
					}
					if a != b || !slices.Equal(one, split) || one[n] != 123 {
						t.Fatalf("%d/%d/%d: chunk-dependent PLC", rate, channels, ms)
					}
					if got, err := a.Decode(pcm[:], packet); got != PacketSamples(packet)*rate/48000*channels || err != nil || a.decoder.celt.lossDuration != 0 {
						t.Fatal("recovery", got, err)
					}
				}
				// Once PCM fallback starts, keep it until a received packet advances
				// both layers again. Pending transition redundancy also uses fallback.
				before := d.decoder
				for _, duration := range []time.Duration{2500 * time.Microsecond, 20 * time.Millisecond} {
					if _, err := d.Conceal(pcm[:], duration); err != nil || d.decoder != before || d.plc.lost == 0 {
						t.Fatal("expected PCM fallback", err)
					}
				}
				if _, err := d.Decode(pcm[:], packet); err != nil {
					t.Fatal(err)
				}
				if _, err := d.Conceal(pcm[:], 20*time.Millisecond); err != nil || d.decoder.celt.lossDuration != 8 {
					t.Fatal("native PLC did not resume", err)
				}
				d.decoder.prevRedundancy = true
				before = d.decoder
				if _, err := d.Conceal(pcm[:], 20*time.Millisecond); err != nil || d.decoder != before || d.plc.lost == 0 {
					t.Fatal("pending transition used native PLC", err)
				}
			}
		}
	}
}
