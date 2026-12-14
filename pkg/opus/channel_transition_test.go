package opus

import (
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"testing"
)

// libopus 1.5.2, stereo output, forced stream channel count alternating
// every four frames. The native channel API downmixes the reference when
// the packet is mono. Its synthesis history is not identical to libopus's
// fixed stereo history across a subsequent expansion to stereo.
func TestDecoderChannelTransitions(t *testing.T) {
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
	if err = json.NewDecoder(z).Decode(&seqs); err != nil {
		t.Fatal(err)
	}
	changes := map[string][2]int{}
	for j, seq := range seqs {
		var d Decoder
		var signal, noise float64
		previous := 0
		for i, v := range seq {
			p, err := hex.DecodeString(v.Packet)
			if err != nil {
				t.Fatal(err)
			}
			var pcm [11520]int16
			n, rate, ch, err := d.Decode(pcm[:], p)
			if err != nil {
				t.Fatalf("seq %d frame %d toc %x: %v", j, i, p[0], err)
			}
			if d.finalRange != v.RNG {
				t.Fatalf("seq %d frame %d: range %x != %x", j, i, d.finalRange, v.RNG)
			}
			wantRate := 48000
			if d.mode == "silk" {
				wantRate = int(parseSampleRate(p[0] >> 3))
			}
			if rate != wantRate || ch != int(parseChannels(p[0]>>2&1)) || n != int(parseFrameSize(p[0]>>3)/1000000)*rate*ch/1000 {
				t.Fatalf("seq %d frame %d: %d %d %d", j, i, n, rate, ch)
			}
			if previous != 0 && ch != previous {
				count := changes[d.mode]
				count[ch-1]++
				changes[d.mode] = count
			}
			previous = ch
			if len(v.PCM) == 0 {
				continue
			}
			if n/ch*2 != len(v.PCM) {
				t.Fatal("reference length mismatch")
			}
			for k, x := range pcm[:n] {
				want := float64(v.PCM[k])
				if ch == 1 {
					want = .5 * (float64(v.PCM[2*k]) + float64(v.PCM[2*k+1]))
				}
				e := float64(x) - want
				signal += want * want
				noise += e * e
			}
		}
		if signal > 0 {
			snr := 10 * math.Log10(signal/noise)
			t.Logf("sequence %d SNR %.2f dB", j, snr)
			if snr < 20 {
				t.Fatalf("sequence %d SNR %.2f dB", j, snr)
			}
		}
	}
	for _, mode := range []string{"celt", "hybrid", "silk"} {
		if c := changes[mode]; c[0] == 0 || c[1] == 0 {
			t.Fatalf("missing channel transitions in %s: %v", mode, c)
		}
	}
	t.Log(changes)
}

func TestDecoderChannelTransitionError(t *testing.T) {
	var mono, stereo []byte
	for _, p := range celtDecoderTestPackets(t) {
		if len(p) > 10 {
			switch p[0] {
			case 0xf8:
				mono = p
			case 0xfc:
				stereo = p
			}
		}
	}
	if mono == nil || stereo == nil {
		t.Fatal("missing CELT packets")
	}
	var d Decoder
	var dst [11520]int16
	if _, _, _, err := d.Decode(dst[:], mono); err != nil {
		t.Fatal(err)
	}
	before, pcm := d, dst
	if _, _, _, err := d.Decode(dst[:960], stereo); err == nil || d != before || dst != pcm {
		t.Fatal("short stereo output changed state")
	}
	// A valid stereo frame followed by a corrupt entropy-coded frame.
	size := len(stereo) - 1
	p := []byte{stereo[0] | 2}
	if size < 252 {
		p = append(p, byte(size))
	} else {
		lo := 252 + size%4
		p = append(p, byte(lo), byte((size-lo)/4))
	}
	p = append(p, stereo[1:]...)
	bad, err := hex.DecodeString("d34ddbf643ceba5053d5f5d986aa404c5048b1a2382cc5b45c1012536e18f44cf564b034bd4cb4be5a988bdba0e95061af7e08e0a30093a4d74118f5e8ce6c870af73da13cc243d52dd0df5490bf44178d6d0481feec09eb8d390daa7ea7f1cf44ddab")
	if err != nil {
		t.Fatal(err)
	}
	p = append(p, bad...)
	if _, _, _, err := d.Decode(dst[:], p); err == nil || d != before || dst != pcm {
		t.Fatal("corrupt stereo packet changed state")
	}
}
