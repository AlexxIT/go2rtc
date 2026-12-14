package opus

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

// Expected corrections were calculated from the libopus packets with an
// independent bit reader and the RFC 6716 fine energy formula.
func TestCELTFineEnergyPackets(t *testing.T) {
	data, err := os.ReadFile("testdata/celt_allocation.json")
	if err != nil {
		t.Fatal(err)
	}
	var packets []struct{ Packet string }
	if err = json.Unmarshal(data, &packets); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile("testdata/celt_fine_energy.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Index, Tell, Raw int
		Delta            celtEnergy
		Rng              uint32
	}
	if err = json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors) != len(packets) || len(vectors) == 0 {
		t.Fatal("missing CELT fine energy vectors")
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
		b := decodeCELTBitAllocation(&d, f, a)

		want := energy
		for c := range want {
			for i := range want[c] {
				want[c][i] += v.Delta[c][i]
			}
		}
		decodeCELTFineEnergy(&d, f, &b, &energy)
		if energy != want || d.rng != v.Rng || d.tellFrac() != v.Tell || d.rawOffset != v.Raw || d.failed {
			t.Fatalf("vector %d: energy %v/%v, tell %d/%d, raw %d/%d", v.Index, energy, want, d.tellFrac(), v.Tell, d.rawOffset, v.Raw)
		}
	}
}

func TestCELTFineEnergySymbols(t *testing.T) {
	f := celtFrame{start: 17, end: 18, channels: 1}
	var a celtBitAllocation
	for n := 0; n <= celtMaxFineBits; n++ {
		a.fine[17] = n
		for q := 0; q < 1<<n; q++ {
			d := newRangeDecoder([]byte{0, byte(q)})
			var energy celtEnergy
			energy[0][17] = -1000
			decodeCELTFineEnergy(&d, f, &a, &energy)
			want := int32(-1000)
			if n != 0 {
				want += int32((float64(q)+0.5)/float64(int(1)<<n)*1024 - 512)
			}
			if energy[0][17] != want || d.rawOffset != n || d.tell() != 1+n || d.failed {
				t.Fatalf("n=%d q=%d: energy %d/%d, raw %d", n, q, energy[0][17], want, d.rawOffset)
			}
		}
	}
}

func TestFinalizeCELTEnergyStereo(t *testing.T) {
	f := celtFrame{lm: 3, start: 17, end: 21, channels: 2}
	var a celtBitAllocation
	a.fine[17], a.fine[18], a.fine[19] = 1, 8, 2
	a.finePriority[17] = true
	original := a

	// Priority zero bands 19 and 20 precede priority one band 17.
	// Band 18 is already at maximum precision; an odd remaining bit cannot
	// refine a stereo band. Simulate bits already consumed by PVQ.
	for remaining := 0; remaining <= 7; remaining++ {
		prefix := 7 - remaining
		d := newRangeDecoder([]byte{byte(0x16 << prefix)})
		d.rawBits(prefix)
		var energy, want celtEnergy
		if remaining >= 2 {
			want[0][19], want[1][19] = -64, 64
		}
		if remaining >= 4 {
			want[0][20], want[1][20] = 256, -256
		}
		if remaining >= 6 {
			want[0][17], want[1][17] = 128, -128
		}
		finalizeCELTEnergy(&d, f, &a, &energy)
		used := min(remaining/2, 3) * 2
		if energy != want || a != original || d.rawOffset != prefix+used || d.tell() != 8-remaining+used || d.failed {
			t.Fatalf("remaining %d: energy %v/%v, raw %d", remaining, energy, want, d.rawOffset)
		}
	}
}

func TestFinalizeCELTEnergyMono(t *testing.T) {
	f := celtFrame{start: 2, end: 5, channels: 1}
	var a celtBitAllocation
	a.fine[2] = 7
	a.finePriority[2] = true
	d := newRangeDecoder([]byte{0x05})
	var energy, want celtEnergy
	want[0][3], want[0][4], want[0][2] = 256, -256, 2
	finalizeCELTEnergy(&d, f, &a, &energy)
	if energy != want || d.rawOffset != 3 || d.tell() != 4 {
		t.Fatalf("energy %v/%v, raw %d", energy, want, d.rawOffset)
	}

	// No extra refinement when the frame has no available bits.
	d = newRangeDecoder(nil)
	finalizeCELTEnergy(&d, f, &a, &energy)
	if energy != want || d.rawOffset != 0 || d.failed {
		t.Fatal("empty frame consumed extra bits")
	}
}

func FuzzCELTFineEnergy(f *testing.F) {
	f.Add(byte(0xfc), []byte{0, 1, 2, 3, 4, 5, 6, 7}, uint16(3))
	f.Add(byte(0x74), []byte{255}, uint16(0))
	f.Add(byte(0x80), make([]byte, 1275), uint16(10000))
	f.Fuzz(func(t *testing.T, toc byte, data []byte, pvqBits uint16) {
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
		b := decodeCELTBitAllocation(&d, frame, a)

		before := d.tell()
		original := energy
		decodeCELTFineEnergy(&d, frame, &b, &energy)
		used := 0
		for i := frame.start; i < frame.end; i++ {
			used += b.fine[i] * frame.channels
		}
		if d.tell() != before+used || d.failed {
			t.Fatal("incorrect fine energy bit consumption")
		}

		// Simulate the bit budget after spectral decoding, which is not yet
		// implemented. The final pass must never exceed the remaining budget.
		left := max(0, len(data)*8-d.tell())
		for n := min(int(pvqBits), left); n > 0; {
			k := min(n, 32)
			d.rawBits(k)
			n -= k
		}
		before = d.tell()
		finalizeCELTEnergy(&d, frame, &b, &energy)
		if d.tell() > max(before, len(data)*8) || d.failed || (d.tell()-before)%frame.channels != 0 {
			t.Fatal("incorrect final energy bit consumption")
		}
		for c := range energy {
			for i := range energy[c] {
				delta := energy[c][i] - original[c][i]
				if delta < -512 || delta > 512 || ((i < frame.start || i >= frame.end || c >= frame.channels) && delta != 0) {
					t.Fatalf("channel %d band %d: unexpected energy correction %d", c, i, delta)
				}
			}
		}
	})
}
