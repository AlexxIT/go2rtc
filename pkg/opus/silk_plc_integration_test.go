package opus

import (
	"fmt"
	"io"
	"math"
	"slices"
	"testing"
	"time"
)

// Libopus PLC (null packet) and the next normally decoded packet. The
// reference vectors cover all SILK rates, channels and packet durations.
func TestSILKPLCReference(t *testing.T) {
	for _, v := range readFECVectors(t, "silk_plc") {
		packet := fecPacket(t, v.Next)
		channels := int(parseChannels(packet[0] >> 2 & 1))
		t.Run(fmt.Sprintf("%d/%d/%d", v.Rate, channels, v.Ms), func(t *testing.T) {
			d, _ := NewDecoder(48000, channels)
			var pcm [11520]int16
			for _, p := range v.Packets {
				if _, err := d.Decode(pcm[:], fecPacket(t, p)); err != nil {
					t.Fatal(err)
				}
			}
			check := func(got, want []int16) {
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
				if noise != 0 && !(10*math.Log10(energy/noise) >= 20) {
					t.Fatalf("reference PCM SNR %.2f dB", 10*math.Log10(energy/noise))
				}
			}
			n, err := d.Conceal(pcm[:], time.Duration(v.Ms)*time.Millisecond)
			if err != nil || d.decoder.finalRange != 0 || d.decoder.silk.channels[0].plc.lost == 0 {
				t.Fatal("native PLC not used", err)
			}
			check(pcm[:n], v.Fec)
			n, err = d.Decode(pcm[:], packet)
			if err != nil || d.decoder.finalRange != v.NextRng || d.decoder.silk.channels[0].plc.lost != 0 {
				t.Fatal("recovery", err)
			}
			check(pcm[:n], v.After)
		})
	}
}

func TestSILKPLCFormats(t *testing.T) {
	vectors := readFECVectors(t, "silk_plc")
	// Use one packet history for each native rate/channel pair.
	for _, v := range []silkFECVector{vectors[1], vectors[5], vectors[9], vectors[13], vectors[17], vectors[21]} {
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
					step := rate / 50 * channels
					one, split := make([]int16, n+1), make([]int16, n+1)
					one[n], split[n] = 123, 123
					before := a
					if m, err := a.Conceal(one[:n-1], time.Duration(ms)*time.Millisecond); m != 0 || err != io.ErrShortBuffer || a != before || !slices.Equal(one, split) {
						t.Fatal("short buffer changed state", err)
					}
					if m, err := a.Conceal(one, time.Duration(ms)*time.Millisecond); m != n || err != nil {
						t.Fatal(m, err)
					}
					if a.decoder.silk.channels[0].plc.lost != (ms+19)/20 || a.decoder.resampler == before.decoder.resampler && a.decoder.silk.rate != 8000 {
						t.Fatal("SILK history did not advance")
					}
					for i := 0; i < n; i += step {
						m := min(step, n-i)
						if k, err := b.Conceal(split[i:i+m], time.Duration(m/channels)*time.Second/time.Duration(rate)); k != m || err != nil {
							t.Fatal(k, err)
						}
					}
					if a != b || !slices.Equal(one, split) || one[n] != 123 {
						t.Fatalf("%d/%d/%d: chunk-dependent PLC", rate, channels, ms)
					}
					if m, err := a.Decode(pcm[:], packet); m != PacketSamples(packet)*rate/48000*channels || err != nil {
						t.Fatal(m, err)
					}
				}
				// A non-SILK duration uses PCM PLC. Later calls in the same
				// gap must not advance stale native prediction history.
				before := d.decoder
				for _, duration := range []time.Duration{2500 * time.Microsecond, 20 * time.Millisecond} {
					if _, err := d.Conceal(pcm[:], duration); err != nil || d.decoder != before || d.plc.lost == 0 {
						t.Fatal("expected PCM fallback", err)
					}
				}
				if _, err := d.Decode(pcm[:], packet); err != nil {
					t.Fatal(err)
				}
				if _, err := d.Conceal(pcm[:], 20*time.Millisecond); err != nil || d.decoder.silk.channels[0].plc.lost != 1 {
					t.Fatal("native PLC did not resume", err)
				}
			}
		}
	}
}

func TestSILKPLCLongLoss(t *testing.T) {
	for _, v := range readFECVectors(t, "silk_plc") {
		packet := fecPacket(t, v.Next)
		channels := int(parseChannels(packet[0] >> 2 & 1))
		d, _ := NewDecoder(48000, channels)
		var pcm [11520]int16
		for _, p := range v.Packets {
			if _, err := d.Decode(pcm[:], fecPacket(t, p)); err != nil {
				t.Fatal(err)
			}
		}
		// Isolate excitation attenuation; CNG has its own long-loss test.
		for c := range d.decoder.silk.channels {
			d.decoder.silk.channels[c].cng = silkCNG{}
		}
		for i := 0; i < 20; i++ {
			if n, err := d.Conceal(pcm[:], 120*time.Millisecond); n != 5760*channels || err != nil {
				t.Fatal(n, err)
			}
		}
		// Fixed-point rounding can leave a low-level residual after decay.
		for _, x := range pcm[:5760*channels] {
			if x < -32 || x > 32 {
				t.Fatal("persistent energy after long loss", x)
			}
		}
		if _, err := d.Decode(pcm[:], packet); err != nil {
			t.Fatal(err)
		}
	}
}
