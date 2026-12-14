package opus

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

// The packets were encoded with libopus in restricted-low-delay mode.
// Expected intermediate state was computed by an independent range decoder.
func TestCELTAllocationPackets(t *testing.T) {
	data, err := os.ReadFile("testdata/celt_allocation.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Packet                        string
		TF, Caps, Boosts              [celtBandCount]int
		TFRng                         uint32 `json:"tf_rng"`
		TFTell                        int    `json:"tf_tell"`
		Spread, Trim, Bits, Tell, Raw int
		Anti                          bool
		Rng                           uint32
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors) < 16 {
		t.Fatal("missing CELT test vectors")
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
		var energy celtEnergy
		decodeCELTCoarseEnergy(&d, f, h.intra, &energy)

		tf := decodeCELTTimeFrequency(&d, f, h.transient)
		if tf != v.TF || d.rng != v.TFRng || d.tellFrac() != v.TFTell {
			t.Fatalf("vector %d: TF %v/%v, range %x/%x, tell %d/%d", i, tf, v.TF, d.rng, v.TFRng, d.tellFrac(), v.TFTell)
		}

		a := decodeCELTAllocation(&d, f, h.transient)
		want := celtAllocation{caps: v.Caps, boosts: v.Boosts, spread: v.Spread, trim: v.Trim, bits: v.Bits, antiCollapse: v.Anti}
		if a != want || d.rng != v.Rng || d.tellFrac() != v.Tell || d.rawOffset != v.Raw {
			t.Fatalf("vector %d: allocation %+v/%+v, range %x/%x, tell %d/%d", i, a, want, d.rng, v.Rng, d.tellFrac(), v.Tell)
		}
	}
}

func TestCELTAllocationNoBits(t *testing.T) {
	for lm := 0; lm < 4; lm++ {
		for _, transient := range []bool{false, true} {
			f := celtFrame{lm: lm, start: 17, end: 21, channels: 2}
			d := newRangeDecoder([]byte{0})
			d.totalBits += 8 - d.tell()
			before := d
			tf := decodeCELTTimeFrequency(&d, f, transient)
			want := 0
			if transient {
				want = lm
			}
			for i := f.start; i < f.end; i++ {
				if tf[i] != want {
					t.Fatalf("LM %d: TF %v", lm, tf)
				}
			}
			a := decodeCELTAllocation(&d, f, transient)
			if a.spread != celtSpreadNormal || a.trim != 5 || a.boosts != ([celtBandCount]int{}) || a.antiCollapse || d.rng != before.rng || d.totalBits != before.totalBits {
				t.Fatalf("LM %d: allocation %+v", lm, a)
			}
		}
	}
}

func FuzzCELTAllocation(f *testing.F) {
	f.Add(byte(0xfc), []byte{0, 1, 2, 3, 4, 5, 6, 7})
	f.Add(byte(0x74), []byte{255}) // hybrid band layout
	f.Fuzz(func(t *testing.T, toc byte, data []byte) {
		frame, ok := celtFrameFromTOC(toc)
		if !ok || len(data) > 1275 {
			return
		}
		d := newRangeDecoder(data)
		h := decodeCELTHeader(&d, frame)
		var energy celtEnergy
		decodeCELTCoarseEnergy(&d, frame, h.intra, &energy)
		before := d.tellFrac()
		tf := decodeCELTTimeFrequency(&d, frame, h.transient)
		a := decodeCELTAllocation(&d, frame, h.transient)
		if d.tellFrac() < before || a.spread < 0 || a.spread > 3 || a.trim < 0 || a.trim > 10 {
			t.Fatal("invalid allocation")
		}
		for i := 0; i < celtBandCount; i++ {
			if tf[i] < -3 || tf[i] > 3 || a.boosts[i] < 0 {
				t.Fatal("invalid band")
			}
			if (i < frame.start || i >= frame.end) && (tf[i] != 0 || a.boosts[i] != 0 || a.caps[i] != 0) {
				t.Fatal("inactive band modified")
			}
		}
	})
}
