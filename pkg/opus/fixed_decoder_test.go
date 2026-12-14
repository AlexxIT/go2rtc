package opus

import (
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"testing"
	"time"
)

// Existing SILK packets at 8, 12 and 16 kHz, decoded at 48 kHz with
// libopus 1.5.2. Includes both channel layouts and a 60 ms SILK frame.
func TestFixedDecoderLibopus(t *testing.T) {
	f, err := os.Open("testdata/fixed_decoder.json.gz")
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
	for i, seq := range seqs {
		p, err := hex.DecodeString(seq[0].Packet)
		if err != nil {
			t.Fatal(err)
		}
		ch := int(parseChannels(p[0] >> 2 & 1))
		d, err := NewDecoder(48000, ch)
		if err != nil {
			t.Fatal(err)
		}
		var signal, noise float64
		for _, v := range seq {
			p, err := hex.DecodeString(v.Packet)
			if err != nil {
				t.Fatal(err)
			}
			pcm := make([]int16, len(v.PCM))
			n, err := d.Decode(pcm, p)
			if err != nil || n != len(pcm) || d.decoder.finalRange != v.RNG {
				t.Fatalf("sequence %d: %d %v range %x != %x", i, n, err, d.decoder.finalRange, v.RNG)
			}
			for j, x := range pcm {
				w := float64(v.PCM[j])
				e := float64(x) - w
				signal += w * w
				noise += e * e
			}
		}
		snr := 10 * math.Log10(signal/noise)
		t.Logf("sequence %d %d Hz %d ch: %.2f dB", i, parseSampleRate(p[0]>>3), ch, snr)
		if !(snr >= 25) {
			t.Fatal("PCM mismatch")
		}
	}
}

func TestFixedDecoderFormats(t *testing.T) {
	f, err := os.Open("testdata/channel_transitions.json.gz")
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
		for _, ch := range []int{1, 2} {
			t.Run(fmt.Sprintf("%d/%d", rate, ch), func(t *testing.T) {
				for _, seq := range seqs {
					d, err := NewDecoder(rate, ch)
					if err != nil {
						t.Fatal(err)
					}
					for _, v := range seq {
						p, err := hex.DecodeString(v.Packet)
						if err != nil {
							t.Fatal(err)
						}
						var pcm [11520]int16
						frames, err := splitFrames(p)
						if err != nil {
							t.Fatal(err)
						}
						want := int(parseFrameSize(p[0]>>3)*time.Duration(rate)/1e9) * len(frames) * ch
						n, err := d.Decode(pcm[:], p)
						if err != nil || n != want || d.decoder.finalRange != v.RNG {
							t.Fatalf("toc %02x: %d/%d %v range %x != %x", p[0], n, want, err, d.decoder.finalRange, v.RNG)
						}
					}
				}
			})
		}
	}
}

func TestFixedDecoderPacketAndErrors(t *testing.T) {
	p, err := hex.DecodeString(hybridVectors(t)[0][0].Packet)
	if err != nil {
		t.Fatal(err)
	}
	for _, rate := range []int{8000, 12000, 16000, 24000, 48000} {
		d, _ := NewDecoder(rate, 2)
		ref, _ := NewDecoder(rate, 2)
		packet := []byte{p[0] | 3, 12}
		var want, got [11520]int16
		samples := rate / 100 * 2
		for i := 0; i < 12; i++ {
			packet = append(packet, p[1:]...)
			n, err := ref.Decode(want[i*samples:], p)
			if err != nil || n != samples {
				t.Fatal(n, err)
			}
		}
		n, err := d.Decode(got[:], packet)
		if err != nil || n != samples*12 || got != want || *d != *ref {
			t.Fatalf("%d: %d %v", rate, n, err)
		}
		before, pcm := *d, got
		if _, err := d.Decode(got[:samples-1], p); err != io.ErrShortBuffer || *d != before || got != pcm {
			t.Fatal("short buffer", err)
		}
		if _, err := d.Decode(got[:], p[:1]); err == nil || *d != before || got != pcm {
			t.Fatal("invalid packet", err)
		}
		d.Reset()
		fresh, _ := NewDecoder(rate, 2)
		if *d != *fresh {
			t.Fatal("reset")
		}
	}
	for _, p := range [][2]int{{0, 1}, {44100, 1}, {48000, 0}, {48000, 3}} {
		if _, err := NewDecoder(p[0], p[1]); err == nil {
			t.Fatal(p)
		}
	}
	var d FixedDecoder
	if _, err := d.Decode(nil, p); err == nil {
		t.Fatal("zero value")
	}
}

func TestSILKResamplerRates(t *testing.T) {
	for _, rate := range []int{8000, 12000, 16000} {
		var a, b silkResampler48
		src := make([]int16, rate/50)
		for i := range src {
			src[i] = int16(10000 * math.Sin(float64(i)*.05))
		}
		var one, two [960]int16
		a.processRate(one[:], src, 1, rate)
		b.processRate(two[:480], src[:len(src)/2], 1, rate)
		b.processRate(two[480:], src[len(src)/2:], 1, rate)
		if !slices.Equal(one[:], two[:]) || a != b {
			t.Fatalf("%d Hz: frame boundary", rate)
		}
	}
}

func TestFixedDecoderFIR(t *testing.T) {
	for _, ratio := range []int{2, 3, 4, 6} {
		coeffs := fixedDecoderFIR[ratio]
		// Evaluate the magnitude response at DC, in the passband and
		// above the new Nyquist frequency (which would otherwise alias).
		for _, tc := range []struct{ freq, low, high float64 }{
			{0, .999999, 1.000001},
			{.2 / float64(ratio), .98, 1.02},
			{.7 / float64(ratio), 0, .02},
		} {
			var re, im float64
			for i, coef := range coeffs {
				a := 2 * math.Pi * float64(i) * tc.freq
				re += coef * math.Cos(a)
				im += coef * math.Sin(a)
			}
			if gain := math.Hypot(re, im); gain < tc.low || gain > tc.high {
				t.Fatalf("ratio %d frequency %g: gain %g", ratio, tc.freq, gain)
			}
		}
	}
}
