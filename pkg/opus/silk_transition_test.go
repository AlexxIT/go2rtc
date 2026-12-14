package opus

import (
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"testing"
)

// Generated with libopus 1.5.2, alternating forced modes and bandwidths
// every four frames. The native-rate SILK API has a different delay from
// libopus at 48 kHz, so only compare 48 kHz PCM and final range here.
func TestSILKTransitions(t *testing.T) {
	f, err := os.Open("testdata/silk_transitions.json.gz")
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
	if err = json.NewDecoder(z).Decode(&seqs); err != nil {
		t.Fatal(err)
	}
	transitions := map[string]int{}
	for j, seq := range seqs {
		var d Decoder
		var signal, noise float64
		for i, v := range seq {
			p, err := hex.DecodeString(v.Packet)
			if err != nil {
				t.Fatal(err)
			}
			var pcm [11520]int16
			previous := d.mode
			n, rate, ch, err := d.Decode(pcm[:], p)
			if err != nil {
				t.Fatalf("seq %d frame %d toc %x: %v", j, i, p[0], err)
			}
			if d.finalRange != v.RNG {
				t.Fatalf("seq %d frame %d toc %x: range %x != %x", j, i, p[0], d.finalRange, v.RNG)
			}
			wantRate := 48000
			if d.mode == "silk" {
				wantRate = int(parseSampleRate(p[0] >> 3))
			}
			if rate != wantRate || ch != int(parseChannels(p[0]>>2&1)) || n != int(parseFrameSize(p[0]>>3)/1000000)*rate*ch/1000 {
				t.Fatalf("seq %d frame %d: %d %d %d", j, i, n, rate, ch)
			}
			if previous != "" && previous != d.mode {
				transitions[previous+"->"+d.mode]++
			}
			if len(v.PCM) != 0 {
				if n != len(v.PCM) {
					t.Fatal("length mismatch")
				}
				var ss, nn float64
				for k, w := range v.PCM {
					x := float64(w)
					e := float64(pcm[k]) - x
					ss += x * x
					nn += e * e
				}
				signal += ss
				noise += nn
				if previous == d.mode && 10*math.Log10(ss/nn) < 20 {
					t.Logf("seq %d frame %d SNR %.2f", j, i, 10*math.Log10(ss/nn))
				}
			}
		}
		snr := 10 * math.Log10(signal/noise)
		if snr < 30 {
			t.Fatalf("seq %d SNR %.2f dB", j, snr)
		}
		t.Logf("seq %d 48 kHz SNR %.2f dB", j, snr)
	}
	for _, key := range []string{"silk->celt", "celt->silk", "silk->hybrid", "hybrid->silk"} {
		if transitions[key] == 0 {
			t.Fatalf("missing %s", key)
		}
	}
	t.Log(transitions)
}

func TestSILKTransitionPCM(t *testing.T) {
	for _, rate := range []int{8000, 12000, 16000} {
		var src [480]int16
		for i := 0; i < 240; i++ {
			src[2*i] = 1234
			src[2*i+1] = -4321
		}
		dst := make([]int16, rate/200*2)
		silkTransitionPCM(dst, src[:], rate, 2)
		for i := 0; i < len(dst); i += 2 {
			if dst[i] != 1234 || dst[i+1] != -4321 {
				t.Fatal("constant signal or channel mismatch")
			}
		}
		next := make([]int16, len(dst)/2)
		for i := range next {
			next[i] = 2000
		}
		silkTransitionFade(dst, next, rate, 2)
		if dst[0] != 1234 || dst[1] != -4321 || dst[len(next)-1] < 1900 || dst[len(next)-2] < 1900 {
			t.Fatal("fade endpoints")
		}
	}
}
