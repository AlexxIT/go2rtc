package opus

import (
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"slices"
	"testing"
	"time"
)

func plcTone(rate, channels, start, frames, hz int) []int16 {
	pcm := make([]int16, frames*channels)
	for i := 0; i < frames; i++ {
		x := int16(12000 * math.Sin(2*math.Pi*float64((start+i)*hz)/float64(rate)))
		pcm[i*channels] = x
		if channels == 2 {
			pcm[i*channels+1] = -x // Opposite phase must not cancel the pitch search.
		}
	}
	return pcm
}

func TestPLCPitch(t *testing.T) {
	for _, rate := range []int{8000, 12000, 16000, 24000, 48000} {
		for _, channels := range []int{1, 2} {
			for _, hz := range []int{100, 200, 400} {
				var p pcmPLC
				history := plcTone(rate, channels, 0, rate*30/1000, hz)
				p.remember(history, rate, channels)
				want := plcTone(rate, channels, len(history)/channels, rate/50, hz)
				got := make([]int16, len(want))
				p.conceal(got, rate, channels)
				if !p.voiced {
					t.Fatalf("%d Hz, %d channels, pitch %d: not voiced", rate, channels, hz)
				}

				// Relative to a silence insertion (0 dB), a periodic signal
				// should be much closer to the original missing waveform.
				var signal, noise float64
				for i, v := range want {
					x, e := float64(v), float64(v)-float64(got[i])
					signal += x * x
					noise += e * e
				}
				snr := 10 * math.Log10(signal/noise)
				if snr < 10 {
					t.Fatalf("%d Hz, %d channels, pitch %d: period %d, SNR %.2f", rate, channels, hz, p.period, snr)
				}
				t.Logf("%d Hz, %d channels, pitch %d: %.2f dB", rate, channels, hz, snr)
			}
		}
	}
}

func TestPLCConsecutiveLosses(t *testing.T) {
	for _, rate := range []int{8000, 12000, 16000, 24000, 48000} {
		for _, channels := range []int{1, 2} {
			for _, voiced := range []bool{false, true} {
				a, _ := NewDecoder(rate, channels)
				history := plcTone(rate, channels, 0, rate*30/1000, 200)
				if !voiced {
					rng := rand.New(rand.NewSource(42))
					for i := range history {
						history[i] = int16(rng.Intn(24001) - 12000)
					}
				}
				a.plc.remember(history, rate, channels)
				b := *a
				n := rate * 120 / 1000 * channels
				one, split := make([]int16, n+1), make([]int16, n+1)
				one[n], split[n] = 123, 123
				if m, err := a.Conceal(one, 120*time.Millisecond); err != nil || m != n {
					t.Fatal(m, err)
				}
				step := rate / 400 * channels
				for i := 0; i < n; i += step {
					if m, err := b.Conceal(split[i:i+step], 2500*time.Microsecond); err != nil || m != step {
						t.Fatal(m, err)
					}
				}
				if *a != b || !slices.Equal(one, split) || one[n] != 123 || a.plc.voiced != voiced {
					t.Fatalf("%d Hz, %d channels, voiced %v: chunk-dependent PLC", rate, channels, voiced)
				}
				fade := rate / 50 * channels
				if voiced {
					fade *= 3
				} else if !slices.Equal(one[:channels], history[len(history)-channels:]) {
					t.Fatal("unvoiced PLC is not continuous at the start of loss")
				}
				if !slices.Equal(one[fade:n], make([]int16, n-fade)) || a.plc.lost != fade/channels {
					t.Fatal("PLC did not fade to silence")
				}
				// Further losses stay silent, without growing the state counter.
				before := *a
				if _, err := a.Conceal(one, 120*time.Millisecond); err != nil || *a != before || !slices.Equal(one[:n], make([]int16, n)) {
					t.Fatal("long loss", err)
				}
			}
		}
	}
}

func TestPLCFormatsAndErrors(t *testing.T) {
	for _, rate := range []int{8000, 12000, 16000, 24000, 48000} {
		for _, channels := range []int{1, 2} {
			d, _ := NewDecoder(rate, channels)
			// All durations (in units of 2.5 ms) must preserve the format.
			for units := 1; units <= 48; units++ {
				n := rate / 400 * channels * units
				pcm := make([]int16, n+1)
				for i := range pcm {
					pcm[i] = 123
				}
				m, err := d.Conceal(pcm, time.Duration(units)*2500*time.Microsecond)
				if err != nil || m != n || pcm[n] != 123 || !slices.Equal(pcm[:n], make([]int16, n)) {
					t.Fatalf("cold PLC %d/%d/%d: %d %v", rate, channels, units, m, err)
				}
			}
			before := *d
			pcm := []int16{123}
			for _, duration := range []time.Duration{-time.Millisecond, 0, time.Millisecond, 3 * time.Millisecond, 121 * time.Millisecond, time.Duration(1<<63 - 1)} {
				if n, err := d.Conceal(pcm, duration); err == nil || n != 0 || *d != before || pcm[0] != 123 {
					t.Fatal("invalid duration not atomic", duration, err)
				}
			}
			if n, err := d.Conceal(pcm, 20*time.Millisecond); err != io.ErrShortBuffer || n != 0 || *d != before || pcm[0] != 123 {
				t.Fatal("short buffer not atomic", err)
			}
			d.Reset()
			fresh, _ := NewDecoder(rate, channels)
			if *d != *fresh {
				t.Fatal("reset did not clear PLC history")
			}
		}
	}
	var d FixedDecoder
	if _, err := d.Conceal(nil, 20*time.Millisecond); err == nil {
		t.Fatal("uninitialized decoder")
	}
}

func TestPLCRecoveryFade(t *testing.T) {
	const rate = 48000
	var p pcmPLC
	history := make([]int16, rate*30/1000)
	for i := range history {
		history[i] = 10000
	}
	p.remember(history, rate, 1)
	var loss [960]int16
	p.conceal(loss[:], rate, 1)

	var pcm [960]int16
	for i := range pcm {
		pcm[i] = -10000
	}
	p.decoded(pcm[:], rate, 1)
	// The transition begins near the predicted audio and ends at the
	// actual decoded audio, without retaining pre-loss pitch history.
	if pcm[0] < 6000 || pcm[rate/400-1] != -10000 || p.valid != len(pcm) || p.lost != 0 {
		t.Fatal("unexpected recovery fade or stale history", pcm[0], pcm[rate/400-1], p.valid)
	}
	for i := rate / 400; i < len(pcm); i++ {
		if pcm[i] != -10000 {
			t.Fatal("modified PCM after recovery fade")
		}
	}
}

func TestPCMPLCRecovery(t *testing.T) {
	// Use real packets with mode/channel transitions as well as stationary
	// SILK, Hybrid and CELT. The reference skips the same packets without
	// calling Conceal: codec state must be identical after recovery.
	for _, name := range []string{"fixed_decoder", "hybrid_decoder", "channel_transitions", "celt_transitions", "silk_transitions"} {
		t.Run(name, func(t *testing.T) {
			f, err := os.Open("testdata/" + name + ".json.gz")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			z, err := gzip.NewReader(f)
			if err != nil {
				t.Fatal(err)
			}
			defer z.Close()
			var seqs [][]hybridVector
			if err := json.NewDecoder(z).Decode(&seqs); err != nil {
				t.Fatal(err)
			}
			for _, rate := range []int{8000, 12000, 16000, 24000, 48000} {
				for _, channels := range []int{1, 2} {
					for j, seq := range seqs {
						d, _ := NewDecoder(rate, channels)
						ref, _ := NewDecoder(rate, channels)
						var pcm, want [11520]int16
						for i, v := range seq {
							packet, err := hex.DecodeString(v.Packet)
							if err != nil {
								t.Fatal(err)
							}
							samples := PacketSamples(packet) * rate / 48000 * channels
							if i%4 == 1 {
								// Exercise the PCM fallback even for losses that
								// the public API can now recover with native SILK or Hybrid PLC.
								if d.decoder.mode == "silk" || d.decoder.mode == "hybrid" {
									d.plc.conceal(pcm[:samples], rate, channels)
								} else {
									duration := time.Duration(PacketSamples(packet)) * time.Second / 48000
									if n, err := d.Conceal(pcm[:], duration); err != nil || n != samples {
										t.Fatal(n, err)
									}
								}
								before, output := *d, pcm
								if _, err := d.Decode(pcm[:], packet[:1]); err == nil || *d != before || pcm != output {
									t.Fatal("failed decode consumed PLC history")
								}
								continue
							}
							n, err := d.Decode(pcm[:], packet)
							m, refErr := ref.Decode(want[:], packet)
							if err != nil || refErr != nil || n != samples || m != n || d.decoder != ref.decoder || d.history != ref.history {
								t.Fatalf("%d/%d sequence %d packet %d: %d %v / %d %v", rate, channels, j, i, n, err, m, refErr)
							}
							start := 0
							if i%4 == 2 {
								start = min(n, rate/400*channels)
							}
							if !slices.Equal(pcm[start:n], want[start:n]) || d.plc.lost != 0 {
								t.Fatal("PLC affected PCM outside recovery crossfade")
							}
						}
					}
				}
			}
		})
	}
}

func BenchmarkPLC(b *testing.B) {
	for _, channels := range []int{1, 2} {
		b.Run(fmt.Sprint(channels), func(b *testing.B) {
			d, _ := NewDecoder(48000, channels)
			d.plc.remember(plcTone(48000, channels, 0, 1440, 200), 48000, channels)
			var pcm [1920]int16
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				d.plc.lost = 0 // Force a new pitch search for every 20 ms loss.
				_, _ = d.Conceal(pcm[:], 20*time.Millisecond)
			}
		})
	}
}
