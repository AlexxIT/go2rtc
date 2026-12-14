package opus

import (
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"testing"
)

// Sequential 48 kHz PCM references generated with libopus 1.5.2 in
// restricted-low-delay mode, using tones, noise and silence. The decoder
// is retained between packets, including changes in frame duration.
func TestCELTPostfilterPackets(t *testing.T) {
	file, err := os.Open("testdata/celt_postfilter.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	r, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var sequences [][]struct {
		Packet string
		PCM    []int16
		Rng    uint32
	}
	if err := json.NewDecoder(r).Decode(&sequences); err != nil {
		t.Fatal(err)
	}
	active, transitions := 0, 0
	for i, seq := range sequences {
		var mdct celtMDCTState
		var filter celtPostfilterState
		var energy, prev1, prev2 celtEnergy
		for c := range prev1 {
			for j := range prev1[c] {
				prev1[c][j], prev2[c][j] = -28<<10, -28<<10
			}
		}
		var seed uint32
		var signal, noise float64
		for j, v := range seq {
			packet, err := hex.DecodeString(v.Packet)
			if err != nil {
				t.Fatal(err)
			}
			f, ok := celtFrameFromTOC(packet[0])
			if !ok || len(v.PCM) != f.samples()*f.channels {
				t.Fatal("invalid vector")
			}
			d := newRangeDecoder(packet[1:])
			h := decodeCELTHeader(&d, f)
			if h.gain != 0 {
				active++
			}
			if filter.current != (celtPitchFilter{h.pitch, h.gain, h.tapset}) {
				transitions++
			}
			if f.channels == 1 {
				for k := range energy[0] {
					energy[0][k] = max(energy[0][k], energy[1][k])
				}
			}
			var spectrum celtSpectrum
			decodeCELTSpectrum(&d, f, h, &energy, &prev1, &prev2, seed, &spectrum)
			if d.rng != v.Rng || d.failed || d.tell() > len(d.data)*8 {
				t.Fatalf("sequence %d frame %d: range %x != %x", i, j, d.rng, v.Rng)
			}
			seed = d.rng
			var pcm [2][960]float32
			var dst [1920]int16
			mdct.synthesize(f, h, &spectrum, &energy, &pcm)
			filter.process(f, h, &pcm, dst[:len(v.PCM)])
			var sig, err2 float64
			for k, x := range v.PCM {
				a, b := float64(x), float64(dst[k])
				sig += a * a
				err2 += (a - b) * (a - b)
			}
			signal += sig
			noise += err2
			t.Logf("sequence %d frame %d lm=%d pitch=%d gain=%d tapset=%d SNR %.2f", i, j, f.lm, h.pitch, h.gain, h.tapset, 10*math.Log10(sig/err2))
			if f.channels == 1 {
				energy[1] = energy[0]
			}
			if !h.transient {
				prev2, prev1 = prev1, energy
			} else {
				for c := range prev1 {
					for k := range prev1[c] {
						prev1[c][k] = min(prev1[c][k], energy[c][k])
					}
				}
			}
			for c := range energy {
				for k := range energy[c] {
					if k < f.start || k >= f.end {
						energy[c][k] = 0
						prev1[c][k], prev2[c][k] = -28<<10, -28<<10
					}
				}
			}
		}
		snr := 10 * math.Log10(signal/noise)
		t.Logf("sequence %d SNR %.2f dB", i, snr)
		if math.IsNaN(snr) || snr < 60 {
			t.Errorf("sequence %d SNR %.2f dB", i, snr)
		}
	}
	if active == 0 || transitions == 0 {
		t.Fatal("missing active pitch filter or transition")
	}
	t.Logf("active pitch frames %d, parameter changes %d", active, transitions)
}

func TestCELTCombFilter(t *testing.T) {
	// An impulse tests the five taps, including the maximum delay.
	for tap, gains := range celtTapGains {
		for _, pitch := range []int{15, 1022} {
			var x [celtPitchHistory + 960]float32
			start := celtPitchHistory
			center := start + 2
			x[center-pitch] = 100
			p := celtPitchFilter{pitch, 8, tap}
			celtCombFilter(x[:], start, start+5, p, p)
			for i := 0; i < 5; i++ {
				want := 75 * gains[int(math.Abs(float64(i-2)))]
				if math.Abs(float64(x[start+i]-want)) > 1e-5 {
					t.Fatalf("tap %d pitch %d sample %d: %g != %g", tap, pitch, i, x[start+i], want)
				}
			}
		}
	}
}

func TestCELTDeemphasisClipping(t *testing.T) {
	var s celtPostfilterState
	var pcm [2][960]float32
	var dst [240]int16
	f := celtFrame{channels: 2}
	pcm[0][119], pcm[1][119] = 40000, -40000
	s.process(f, celtHeader{}, &pcm, dst[:])
	if dst[238] != 32767 || dst[239] != -32768 || s.memory != [2]float32{34000, -34000} {
		t.Fatalf("clipped PCM or filter memory: %v %v", dst[238:], s.memory)
	}
	pcm = [2][960]float32{}
	s.process(f, celtHeader{}, &pcm, dst[:])
	if dst[0] != 32767 || dst[1] != -32768 || dst[2] != 28900 || dst[3] != -28900 {
		t.Fatalf("de-emphasis history: %v", dst[:4])
	}
}

func FuzzCELTPostfilter(f *testing.F) {
	f.Add(uint16(1022), byte(8), byte(2), byte(3), int16(32767))
	f.Add(uint16(15), byte(1), byte(0), byte(0), int16(-32768))
	f.Fuzz(func(t *testing.T, pitch uint16, gain, tap, lm byte, sample int16) {
		var s celtPostfilterState
		var pcm [2][960]float32
		var dst [1920]int16
		frame := celtFrame{lm: int(lm % 4), channels: 2}
		h := celtHeader{pitch: 15 + int(pitch%1008), gain: int(gain % 9), tapset: int(tap % 3)}
		for i := 0; i < frame.samples(); i++ {
			pcm[0][i], pcm[1][i] = float32(sample), -float32(sample)
		}
		for _, header := range []celtHeader{h, h, {}, {}} {
			s.process(frame, header, &pcm, dst[:])
			for _, m := range s.memory {
				if math.IsNaN(float64(m)) || math.IsInf(float64(m), 0) {
					t.Fatal("non-finite memory")
				}
			}
		}
	})
}

func BenchmarkCELTPostfilter(b *testing.B) {
	var s celtPostfilterState
	var pcm [2][960]float32
	var dst [1920]int16
	f := celtFrame{lm: 3, channels: 2}
	h := celtHeader{pitch: 240, gain: 7, tapset: 0}
	for i := range pcm[0] {
		pcm[0][i], pcm[1][i] = 100, -100
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		s.process(f, h, &pcm, dst[:])
	}
}
