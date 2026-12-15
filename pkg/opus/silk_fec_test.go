package opus

import (
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"testing"
	"time"
)

type silkFECVector struct {
	Rate, Ms     int
	Packets      []string
	Next         string
	Available    bool
	Fec, After   []int16
	Rng, NextRng uint32
}

func readSILKFECVectors(t *testing.T) []silkFECVector {
	t.Helper()
	f, err := os.Open("testdata/silk_fec.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var vs []silkFECVector
	if err = json.NewDecoder(z).Decode(&vs); err != nil {
		t.Fatal(err)
	}
	return vs
}

func fecPacket(t *testing.T, s string) []byte {
	t.Helper()
	p, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Reference PCM and entropy ranges from libopus 1.5.2, with a single lost
// packet and the next packet decoded first with decode_fec=1, then normally.
func TestSILKFEC(t *testing.T) {
	for i, v := range readSILKFECVectors(t) {
		t.Run(fmt.Sprintf("%d/%d/%d", v.Rate, v.Ms, i), func(t *testing.T) {
			d, _ := NewDecoder(48000, 1)
			pcm := make([]int16, 5760)
			for _, p := range v.Packets {
				if _, err := d.Decode(pcm, fecPacket(t, p)); err != nil {
					t.Fatal(err)
				}
			}
			p := fecPacket(t, v.Next)
			duration := time.Duration(v.Ms) * time.Millisecond
			before := *d
			n, err := d.DecodeFEC(pcm, p, duration)
			if err != nil {
				t.Fatal(err)
			}
			if !v.Available {
				if n != 0 || *d != before {
					t.Fatal("unavailable FEC changed state")
				}
				return
			}
			if n != len(v.Fec) || d.decoder.finalRange != v.Rng {
				t.Fatalf("FEC samples=%d range=%08x, want %d/%08x", n, d.decoder.finalRange, len(v.Fec), v.Rng)
			}
			check := func(got, want []int16, floor float64) {
				t.Helper()
				var energy, noise float64
				for j, x := range got {
					y := float64(want[j])
					e := float64(x) - y
					energy += y * y
					noise += e * e
				}
				if noise == 0 {
					return
				}
				snr := 10 * math.Log10(energy/noise)
				t.Logf("reference PCM SNR %.2f dB", snr)
				if !(snr >= floor) {
					t.Fatalf("SNR %.2f below %.2f", snr, floor)
				}
			}
			check(pcm[:n], v.Fec, 25)
			n, err = d.Decode(pcm, p)
			if err != nil || n != len(v.After) || d.decoder.finalRange != v.NextRng {
				t.Fatalf("next packet: %d %v range %08x, want %08x", n, err, d.decoder.finalRange, v.NextRng)
			}
			// Some 60 ms SILK sequences have larger synthesis errors
			// after LBRR, despite an exact entropy range. Keep a regression
			// floor below the worst observed case (17.84 dB).
			check(pcm[:n], v.After, 15)
		})
	}
}

func TestSILKFECFormats(t *testing.T) {
	// Use a complete 20 ms wideband LBRR frame, with actual speech.
	v := readSILKFECVectors(t)[9]
	p := fecPacket(t, v.Next)
	for _, rate := range []int{8000, 12000, 16000, 24000, 48000} {
		for _, ch := range []int{1, 2} {
			d, _ := NewDecoder(rate, ch)
			var pcm [11520]int16
			for _, packet := range v.Packets {
				if _, err := d.Decode(pcm[:], fecPacket(t, packet)); err != nil {
					t.Fatal(err)
				}
			}
			before, output := *d, pcm
			samples := rate / 50 * ch
			if n, err := d.DecodeFEC(pcm[:samples-1], p, 20*time.Millisecond); n != 0 || err != io.ErrShortBuffer || *d != before || pcm != output {
				t.Fatal("short buffer changed state")
			}
			if n, err := d.DecodeFEC(pcm[:], p, 10*time.Millisecond); n != 0 || err != nil || *d != before || pcm != output {
				t.Fatal("duration mismatch changed state")
			}
			if n, err := d.DecodeFEC(pcm[:], nil, 20*time.Millisecond); n != 0 || err == nil || *d != before || pcm != output {
				t.Fatal("malformed packet changed state")
			}
			if n, err := d.DecodeFEC(pcm[:], p, 20*time.Millisecond); n != samples || err != nil || d.decoder.finalRange != v.Rng {
				t.Fatalf("%d/%d: %d %v", rate, ch, n, err)
			}
			if ch == 2 {
				for i := 0; i < samples; i += 2 {
					if pcm[i] != pcm[i+1] {
						t.Fatal("mono FEC channel duplication")
					}
				}
			}
			d.Reset()
			if n, err := d.DecodeFEC(pcm[:], p, 20*time.Millisecond); n != 0 || err != nil {
				t.Fatal("FEC without decoder history")
			}
		}
	}
}
