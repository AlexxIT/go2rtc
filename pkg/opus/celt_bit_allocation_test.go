package opus

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

// Expected allocations were calculated separately from the libopus rate.c
// algorithm, using the packets and independent range reader from the TF tests.
func TestCELTBitAllocationPackets(t *testing.T) {
	data, err := os.ReadFile("testdata/celt_allocation.json")
	if err != nil {
		t.Fatal(err)
	}
	var packets []struct{ Packet string }
	if err = json.Unmarshal(data, &packets); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile("testdata/celt_bit_allocation.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Index, Coded, Intensity, Balance, Tell, Raw int
		Pulses, Fine                                [celtBandCount]int
		Priority                                    [celtBandCount]bool
		Dual                                        bool
		Rng                                         uint32
	}
	if err = json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors) != len(packets) || len(vectors) == 0 {
		t.Fatal("missing CELT allocation vectors")
	}
	for _, v := range vectors {
		packet, err := hex.DecodeString(packets[v.Index].Packet)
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
		decodeCELTTimeFrequency(&d, f, h.transient)
		a := decodeCELTAllocation(&d, f, h.transient)

		got := decodeCELTBitAllocation(&d, f, a)
		want := celtBitAllocation{pulses: v.Pulses, fine: v.Fine, finePriority: v.Priority, codedBands: v.Coded, intensity: v.Intensity, dualStereo: v.Dual, balance: v.Balance}
		if got != want || d.rng != v.Rng || d.tellFrac() != v.Tell || d.rawOffset != v.Raw {
			t.Fatalf("vector %d: allocation %+v/%+v, range %x/%x, tell %d/%d", v.Index, got, want, d.rng, v.Rng, d.tellFrac(), v.Tell)
		}
		checkCELTBitAllocation(t, f, a, got)
	}
}

func checkCELTBitAllocation(t *testing.T, f celtFrame, a celtAllocation, got celtBitAllocation) {
	t.Helper()
	if got.codedBands <= f.start || got.codedBands > f.end || got.balance < 0 || got.intensity > got.codedBands || (got.dualStereo && got.intensity <= f.start) {
		t.Fatalf("invalid allocation: %+v", got)
	}
	used := got.balance
	for i := 0; i < celtBandCount; i++ {
		p, e := got.pulses[i], got.fine[i]
		if p < 0 || p > a.caps[i] || e < 0 || e > celtMaxFineBits || (i >= got.codedBands && p != 0) {
			t.Fatalf("band %d: invalid PVQ/fine budget %d/%d (cap %d)", i, p, e, a.caps[i])
		}
		if (i < f.start || i >= f.end) && (p != 0 || e != 0 || got.finePriority[i]) {
			t.Fatalf("band %d: inactive band allocated", i)
		}
		if a.boosts[i] > 0 && i >= got.codedBands {
			t.Fatalf("band %d: boosted band skipped", i)
		}
		used += p + e*f.channels*celtBit
	}
	if used > max(0, a.bits) {
		t.Fatalf("allocated %d of %d fractional bits", used, a.bits)
	}
}

func TestCELTBitAllocationEmpty(t *testing.T) {
	for config := 12; config < 32; config++ {
		for ch := 0; ch < 2; ch++ {
			f, _ := celtFrameFromTOC(byte(config<<3 | ch<<2))
			d := newRangeDecoder(nil)
			got := decodeCELTBitAllocation(&d, f, celtAllocation{bits: -1})
			if got.codedBands != f.start+1 || got.intensity != 0 || got.dualStereo || got.balance != 0 || got.fine != ([celtBandCount]int{}) || got.pulses != ([celtBandCount]int{}) || d.tell() != 1 {
				t.Fatalf("config %d, ch %d: %+v", config, ch, got)
			}
		}
	}
}

func FuzzCELTBitAllocation(f *testing.F) {
	f.Add(byte(0xfc), []byte{0, 1, 2, 3, 4, 5, 6, 7})
	f.Add(byte(0x74), []byte{255}) // hybrid band layout
	f.Add(byte(0x80), make([]byte, 1275))
	f.Fuzz(func(t *testing.T, toc byte, data []byte) {
		frame, ok := celtFrameFromTOC(toc)
		if !ok || len(data) > 1275 {
			return
		}
		d := newRangeDecoder(data)
		h := decodeCELTHeader(&d, frame)
		var energy celtEnergy
		decodeCELTCoarseEnergy(&d, frame, h.intra, &energy)
		decodeCELTTimeFrequency(&d, frame, h.transient)
		a := decodeCELTAllocation(&d, frame, h.transient)
		before := d.tellFrac()
		got := decodeCELTBitAllocation(&d, frame, a)
		if d.tellFrac() < before {
			t.Fatal("range decoder went backwards")
		}
		checkCELTBitAllocation(t, frame, a, got)
	})
}

func TestCELTBitAllocationExcess(t *testing.T) {
	// At very high bitrates the allocator must cap PVQ and fine energy,
	// passing any excess on to the following bands and finally to balance.
	for _, toc := range []byte{0x80, 0x84, 0x70, 0x74, 0xf8, 0xfc} {
		f, _ := celtFrameFromTOC(toc)
		d := newRangeDecoder(make([]byte, 1275))
		a := decodeCELTAllocation(&d, f, false)
		got := decodeCELTBitAllocation(&d, f, a)
		checkCELTBitAllocation(t, f, a, got)
		if got.balance <= 0 {
			t.Fatalf("TOC %02x: expected excess budget, got %+v", toc, got)
		}
	}
}
