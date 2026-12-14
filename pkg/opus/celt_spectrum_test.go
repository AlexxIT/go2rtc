package opus

import (
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"testing"
)

// Expected final ranges come from OPUS_GET_FINAL_RANGE after decoding each
// packet with libopus 1.5.2, not from a second port of the CELT algorithm.
func TestCELTSpectrumPackets(t *testing.T) {
	data, err := os.ReadFile("testdata/celt_spectrum.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Packet string
		Rng    uint32
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors) != 119 {
		t.Fatalf("expected 119 packets, got %d", len(vectors))
	}
	for i, v := range vectors {
		packet, err := hex.DecodeString(v.Packet)
		if err != nil {
			t.Fatal(err)
		}
		f, ok := celtFrameFromTOC(packet[0])
		if !ok {
			t.Fatal("invalid CELT TOC")
		}
		d := newRangeDecoder(packet[1:])
		h := decodeCELTHeader(&d, f)
		var energy, prev1, prev2 celtEnergy
		var out celtSpectrum
		decodeCELTSpectrum(&d, f, h, &energy, &prev1, &prev2, 0, &out)
		if d.rng != v.Rng || d.failed || d.tell() > len(d.data)*8 {
			t.Errorf("vector %d (TOC %02x, %d bytes, %+v): range %08x/%08x, failed %t, tell %d/%d", i, packet[0], len(packet), h, d.rng, v.Rng, d.failed, d.tell(), len(d.data)*8)
		}
		checkCELTSpectrum(t, f, &out)
		if (out == (celtSpectrum{})) != h.silence {
			t.Fatalf("vector %d: unexpected empty spectrum or silence", i)
		}
	}
}

func checkCELTSpectrum(t *testing.T, f celtFrame, out *celtSpectrum) {
	t.Helper()
	for c := 0; c < f.channels; c++ {
		for i := 0; i < celtBandCount; i++ {
			var sum float64
			for _, v := range out.coefficients[c][celtBands[i]<<f.lm : celtBands[i+1]<<f.lm] {
				sum += float64(v) * float64(v)
			}
			if math.IsNaN(sum) || math.IsInf(sum, 0) || sum > 1.01 || ((i < f.start || i >= f.end) && sum != 0) {
				t.Fatalf("channel %d band %d: energy %g", c, i, sum)
			}
		}
	}
}

func TestCELTAntiCollapse(t *testing.T) {
	f := celtFrame{lm: 2, start: 17, end: 18, channels: 1}
	var out celtSpectrum
	var energy, prev1, prev2 celtEnergy
	var a celtBitAllocation
	start, end := celtBands[f.start]<<f.lm, celtBands[f.end]<<f.lm
	x := out.coefficients[0][start:end]
	x[0] = 1
	out.collapse[0][f.start] = 1
	a.pulses[f.start] = 64
	// Mono uses the larger of the two historical channel energies.
	prev1[1][f.start], prev2[1][f.start] = 1024, 1024
	before := out
	celtAntiCollapse(f, &out, &energy, &prev1, &prev2, &a, 123)
	for k := 1; k < 4; k++ {
		for j := k; j < len(x); j += 4 {
			if x[j] == 0 {
				t.Fatal("collapsed block not filled")
			}
		}
	}
	for j := 4; j < len(x); j += 4 {
		if x[j] != 0 {
			t.Fatal("existing block was filled")
		}
	}
	if x[0] <= 0 || x[0] >= 1 {
		t.Fatal("existing coefficient was not renormalized")
	}
	var sum float64
	for _, v := range x {
		sum += float64(v) * float64(v)
	}
	if math.Abs(sum-1) > 1e-6 {
		t.Fatalf("energy %g", sum)
	}
	celtAntiCollapse(f, &before, &energy, &prev1, &prev2, &a, 123)
	if before != out {
		t.Fatal("non-deterministic noise")
	}
}

func FuzzCELTSpectrum(f *testing.F) {
	f.Add(byte(0xfc), []byte{0, 1, 2, 3, 4, 5, 6, 7})
	f.Add(byte(0x74), []byte{12, 14, 33, 99, 50, 60, 200}) // hybrid band layout
	f.Add(byte(0xf8), []byte{255, 254})                    // silence
	f.Fuzz(func(t *testing.T, toc byte, data []byte) {
		frame, ok := celtFrameFromTOC(toc)
		if !ok || len(data) > 1275 {
			return
		}
		d := newRangeDecoder(data)
		h := decodeCELTHeader(&d, frame)
		var energy, prev1, prev2 celtEnergy
		var out celtSpectrum
		decodeCELTSpectrum(&d, frame, h, &energy, &prev1, &prev2, 42, &out)
		// Damaged packets may be rejected by the range decoder. The
		// spectral operations must nevertheless remain finite and bounded.
		checkCELTSpectrum(t, frame, &out)
	})
}
