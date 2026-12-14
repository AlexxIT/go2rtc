package opus

import (
	"math"
	"math/rand"
	"testing"
)

func TestCELTPitchHeader(t *testing.T) {
	f, _ := celtFrameFromTOC(0xf8)
	for pitch := 15; pitch <= 1022; pitch++ {
		for gain := 1; gain <= 8; gain++ {
			var buf [40]byte
			e := newRangeEncoder(buf[:])
			p := celtPitchFilter{pitch: pitch, gain: gain, tapset: pitch % 3}
			e.encodeBit(false, 15)
			encodeCELTPitch(&e, p)
			e.encodeBit(false, 3)
			e.encodeBit(false, 3)
			if err := e.finish(); err != nil {
				t.Fatal(err)
			}
			d := newRangeDecoder(buf[:])
			h := decodeCELTHeader(&d, f)
			if (celtPitchFilter{h.pitch, h.gain, h.tapset}) != p || d.rng != e.rng || d.failed {
				t.Fatalf("pitch header: %+v != %+v", h, p)
			}
		}
	}
}

func TestCELTPrefilterInverse(t *testing.T) {
	// The prefilter uses original history; the recursive postfilter must
	// invert it including the crossfade when parameters change.
	r := rand.New(rand.NewSource(51))
	var s celtPrefilterState
	s.enabled = true
	var history [2][celtPitchHistory]float32
	for frame := 0; frame < 8; frame++ {
		var x [2][960]float32
		for c := range x {
			for i := range x[c] {
				x[c][i] = float32(r.Intn(20001) - 10000)
				if frame < 5 {
					x[c][i] = float32(10000 * math.Sin(2*math.Pi*float64(frame*960+i)/240))
				}
			}
		}
		want, old := x, s.current
		next := s.filter(&x, 960, 2, 1, frame < 6)
		if frame == 3 && next.gain == 0 || frame >= 6 && next.gain != 0 {
			t.Fatalf("unexpected pitch filter: %+v", next)
		}
		for c := range x {
			var work [celtPitchHistory + 960]float32
			copy(work[:], history[c][:])
			copy(work[celtPitchHistory:], x[c][:])
			celtCombFilter(work[:], celtPitchHistory, len(work), old, next)
			copy(history[c][:], work[960:])
			for i, v := range want[c] {
				if math.Abs(float64(v-work[celtPitchHistory+i])) > .01 {
					t.Fatalf("frame %d sample %d: %g != %g", frame, i, v, work[celtPitchHistory+i])
				}
			}
		}
	}
}

func TestCELTEncoderPitch(t *testing.T) {
	for _, rate := range []int{8000, 16000, 24000, 48000} {
		for _, channels := range []int{1, 2} {
			e, err := NewCELTEncoder(rate, channels, 24000*channels)
			if err != nil {
				t.Fatal(err)
			}
			pcm := make([]int16, e.FrameSamples())
			packet := make([]byte, e.PacketSize())
			var d Decoder
			var dst [1920]int16
			r := rand.New(rand.NewSource(51))
			for frame := 0; frame < 8; frame++ {
				for i := range pcm {
					// Opposite stereo phases must not cancel the pitch detector.
					pcm[i] = int16(10000 * math.Sin(2*math.Pi*200*float64(frame*rate/50+i/channels)/float64(rate)))
					if i%channels == 1 {
						pcm[i] = -pcm[i]
					}
					if frame == 4 {
						pcm[i] = int16(r.Intn(20001) - 10000)
					} else if frame > 4 {
						pcm[i] = 0
					}
				}
				if _, err := e.Encode(packet, pcm); err != nil {
					t.Fatal(err)
				}
				f, _ := celtFrameFromTOC(packet[0])
				rd := newRangeDecoder(packet[1:])
				h := decodeCELTHeader(&rd, f)
				if frame == 3 && (h.gain == 0 || (h.pitch < 234 || h.pitch > 246)) || frame >= 4 && h.gain != 0 {
					t.Fatalf("%d Hz/%d channels frame %d: unexpected header %+v", rate, channels, frame, h)
				}
				if frame == 7 && !h.silence {
					t.Fatal("silence did not settle")
				}
				if _, _, _, err := d.Decode(dst[:], packet); err != nil || d.finalRange != e.state.seed || d.celt.energy != e.state.energy {
					t.Fatalf("decoder mismatch: %v", err)
				}
			}
			e.Reset()
			if e.state.analysis.pitch != (celtPrefilterState{enabled: true}) {
				t.Fatal("reset retained pitch history")
			}
		}
	}
}

func TestCELTPrefilterQuality(t *testing.T) {
	var src [960 * 20]int16
	for i := range src {
		a := 2 * math.Pi * 170 * float64(i) / 48000
		src[i] = int16(6000*math.Sin(a) + 3000*math.Sin(2*a) + 1800*math.Sin(3*a) + 1000*math.Sin(7*a))
	}
	for _, bitrate := range []int{24000, 48000} {
		var noise [2]float64
		for mode := range noise {
			e, _ := NewCELTEncoder(48000, 1, bitrate)
			e.state.analysis.pitch.enabled = mode != 0
			var d Decoder
			var dst [len(src)]int16
			packet := make([]byte, e.PacketSize())
			for i := 0; i < len(src); i += 960 {
				if _, err := e.Encode(packet, src[i:i+960]); err != nil {
					t.Fatal(err)
				}
				if _, _, _, err := d.Decode(dst[i:i+960], packet); err != nil {
					t.Fatal(err)
				}
			}
			for i := 120; i < len(dst); i++ {
				v := float64(dst[i]) - float64(src[i-120])
				noise[mode] += v * v
			}
		}
		if noise[1]*1.58 > noise[0] {
			t.Fatalf("%d bit/s: pitch filtering did not improve SNR by 2 dB: %g vs %g", bitrate, noise[0], noise[1])
		}
	}
}

func BenchmarkCELTEncoderPitch(b *testing.B) {
	var pcm [960]int16
	for i := range pcm {
		pcm[i] = int16(10000 * math.Sin(2*math.Pi*200*float64(i)/48000))
	}
	for _, enabled := range []bool{false, true} {
		name := "without"
		if enabled {
			name = "with"
		}
		b.Run(name, func(b *testing.B) {
			e, _ := NewCELTEncoder(48000, 1, 24000)
			e.state.analysis.pitch.enabled = enabled
			var packet [60]byte
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := e.Encode(packet[:], pcm[:]); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
