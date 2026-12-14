package opus

import (
	"math"
	"math/rand"
	"testing"
)

func TestCELTFineEnergyEncoding(t *testing.T) {
	f := celtFrame{start: 17, end: 18, channels: 1}
	var a celtBitAllocation
	for n := 0; n <= celtMaxFineBits; n++ {
		a.fine[17] = n
		// Exercise every Q10 value within and beyond the coarse interval.
		for x := int32(-1024); x <= 1024; x++ {
			var buf [2]byte
			e := newRangeEncoder(buf[:])
			var energy, residual, decoded celtEnergy
			energy[0][17], residual[0][17] = -1000, x
			decoded = energy
			encodeCELTFineEnergy(&e, f, &a, &energy, &residual)
			if err := e.finish(); err != nil {
				t.Fatal(err)
			}

			// Independent calculation using the centers of uniform cells.
			var correction int32
			if n != 0 {
				levels := float64(int(1) << n)
				q := min(max(math.Floor((float64(x)/1024+0.5)*levels), 0), levels-1)
				correction = int32((q+0.5)/levels*1024 - 512)
				if got := int(buf[1]) & (1<<n - 1); got != int(q) {
					t.Fatalf("n=%d x=%d: raw symbol %d/%d", n, x, got, int(q))
				}
			}
			if energy[0][17] != -1000+correction || residual[0][17] != x-correction {
				t.Fatalf("n=%d x=%d: energy %d residual %d", n, x, energy[0][17], residual[0][17])
			}
			d := newRangeDecoder(buf[:])
			decodeCELTFineEnergy(&d, f, &a, &decoded)
			if energy != decoded || e.tell() != 1+n || d.tellFrac() != e.tellFrac() || d.rng != e.rng || d.failed {
				t.Fatalf("n=%d x=%d: round-trip mismatch", n, x)
			}
		}
	}
}

func TestFinalizeCELTEnergyEncoding(t *testing.T) {
	for channels := 1; channels <= 2; channels++ {
		f := celtFrame{start: 17, end: 21, channels: channels}
		var a celtBitAllocation
		a.fine[17], a.fine[18], a.fine[19] = 1, 8, 7
		a.finePriority[17] = true
		original := a
		for remaining := 0; remaining <= 7; remaining++ {
			var buf [2]byte
			e := newRangeEncoder(buf[:])
			prefix := len(buf)*8 - e.tell() - remaining
			e.rawBits(0, prefix)
			var energy, residual, decoded, want celtEnergy
			for c := 0; c < channels; c++ {
				residual[c][19] = -1 + int32(c)
				residual[c][20] = 1 - int32(2*c)
				residual[c][17] = 0
				if remaining >= channels {
					want[c][19] = int32(2*c-1) * 2
				}
				if remaining >= 2*channels {
					want[c][20] = int32(1-2*c) * 256
				}
				if remaining >= 3*channels {
					want[c][17] = 128
				}
			}
			initial := residual
			finalizeCELTEnergyEncoding(&e, f, &a, &energy, &residual)
			if err := e.finish(); err != nil {
				t.Fatal(err)
			}
			d := newRangeDecoder(buf[:])
			d.rawBits(prefix)
			finalizeCELTEnergy(&d, f, &a, &decoded)
			used := min(remaining/channels, 3) * channels
			if energy != want || decoded != energy || a != original || e.tell() != len(buf)*8-remaining+used || d.tellFrac() != e.tellFrac() || d.rng != e.rng || d.failed {
				t.Fatalf("channels=%d remaining=%d: final energy mismatch", channels, remaining)
			}
			for c := range energy {
				for i := range energy[c] {
					if residual[c][i]+energy[c][i] != initial[c][i] {
						t.Fatal("residual mismatch")
					}
				}
			}
		}
	}
}

func TestCELTEnergyEncodingRoundTrip(t *testing.T) {
	random := rand.New(rand.NewSource(43))
	for config := 12; config < 32; config++ {
		for channels := 1; channels <= 2; channels++ {
			f, _ := celtFrameFromTOC(byte(config<<3 | (channels-1)<<2))
			var energy, decoded celtEnergy
			for frame := 0; frame < 10; frame++ {
				var target celtEnergy
				var a celtBitAllocation
				for i := f.start; i < f.end; i++ {
					a.fine[i] = random.Intn(celtMaxFineBits + 1)
					a.finePriority[i] = random.Intn(2) != 0
					for c := 0; c < channels; c++ {
						target[c][i] = int32(random.Intn(12000) - 6000)
					}
				}
				var buf [256]byte
				e := newRangeEncoder(buf[:])
				intra := frame%3 == 0
				residual := encodeCELTCoarseEnergy(&e, f, intra, &target, &energy)
				encodeCELTFineEnergy(&e, f, &a, &energy, &residual)
				// Simulate the range-coded PVQ stage and its use of the budget.
				for i := 0; i < 8; i++ {
					e.encodeUint(uint32(i), 19)
				}
				left := random.Intn(2*celtBandCount + 1)
				padding := len(buf)*8 - e.tell() - left
				for n := padding; n > 0; n -= min(n, 32) {
					e.rawBits(0, min(n, 32))
				}
				finalizeCELTEnergyEncoding(&e, f, &a, &energy, &residual)
				if err := e.finish(); err != nil {
					t.Fatal(err)
				}
				d := newRangeDecoder(buf[:])
				decodeCELTCoarseEnergy(&d, f, intra, &decoded)
				decodeCELTFineEnergy(&d, f, &a, &decoded)
				for i := 0; i < 8; i++ {
					if d.decodeUint(19) != uint32(i) {
						t.Fatal("PVQ symbol mismatch")
					}
				}
				for n := padding; n > 0; n -= min(n, 32) {
					d.rawBits(min(n, 32))
				}
				finalizeCELTEnergy(&d, f, &a, &decoded)
				if decoded != energy || d.rng != e.rng || d.tellFrac() != e.tellFrac() || d.failed {
					t.Fatalf("config=%d channels=%d frame=%d: round-trip mismatch", config, channels, frame)
				}
				for c := 0; c < channels; c++ {
					for i := f.start; i < f.end; i++ {
						if energy[c][i]+residual[c][i] != target[c][i] {
							t.Fatal("residual mismatch")
						}
					}
				}
			}
		}
	}
}

func FuzzCELTFineEnergyEncoding(f *testing.F) {
	f.Add(byte(0xfc), byte(5), []byte{0, 1, 2, 3, 4, 5, 6, 7})
	f.Add(byte(0x70), byte(0), []byte{255, 128, 0})
	f.Fuzz(func(t *testing.T, toc, left byte, data []byte) {
		frame, ok := celtFrameFromTOC(toc)
		if !ok || len(data) == 0 {
			return
		}
		var a celtBitAllocation
		var energy, residual, decoded celtEnergy
		for i := frame.start; i < frame.end; i++ {
			a.fine[i] = int(data[i%len(data)]) % (celtMaxFineBits + 1)
			a.finePriority[i] = data[(i+1)%len(data)]&1 != 0
			for c := 0; c < frame.channels; c++ {
				residual[c][i] = int32(int8(data[(2*i+c)%len(data)])) * 16
			}
		}
		original := residual
		var buf [64]byte
		e := newRangeEncoder(buf[:])
		encodeCELTFineEnergy(&e, frame, &a, &energy, &residual)
		padding := max(0, len(buf)*8-e.tell()-int(left))
		for n := padding; n > 0; n -= min(n, 32) {
			e.rawBits(0, min(n, 32))
		}
		finalizeCELTEnergyEncoding(&e, frame, &a, &energy, &residual)
		if e.tell() > len(buf)*8 {
			t.Fatal("budget exceeded")
		}
		if err := e.finish(); err != nil {
			t.Fatal(err)
		}
		d := newRangeDecoder(buf[:])
		decodeCELTFineEnergy(&d, frame, &a, &decoded)
		for n := padding; n > 0; n -= min(n, 32) {
			d.rawBits(min(n, 32))
		}
		finalizeCELTEnergy(&d, frame, &a, &decoded)
		if decoded != energy || d.tellFrac() != e.tellFrac() || d.failed {
			t.Fatal("energy mismatch")
		}
		for c := range energy {
			for i := range energy[c] {
				if energy[c][i]+residual[c][i] != original[c][i] {
					t.Fatal("residual mismatch")
				}
			}
		}
	})
}
