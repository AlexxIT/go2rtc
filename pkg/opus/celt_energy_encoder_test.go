package opus

import (
	"math/rand"
	"testing"
)

func TestCELTLaplaceEncoding(t *testing.T) {
	for _, lm := range celtEnergyModel {
		for _, model := range lm {
			for _, band := range model {
				zero, decay := uint32(band[0])<<7, uint32(band[1])<<6
				check := func(delta, want int, low, high uint32) {
					var buf, ref [8]byte
					e := newRangeEncoder(buf[:])
					if got := encodeCELTLaplace(&e, delta, zero, decay); got != want {
						t.Fatalf("model %v, delta %d: got %d want %d", band, delta, got, want)
					}
					r := newRangeEncoder(ref[:])
					r.encode(low, high, 32768)
					if e.rng != r.rng || e.tellFrac() != r.tellFrac() {
						t.Fatal("Laplace range mismatch")
					}
					if err := e.finish(); err != nil {
						t.Fatal(err)
					}
					if err := r.finish(); err != nil || buf != ref {
						t.Fatalf("model %v, delta %d: got %x want %x", band, delta, buf, ref)
					}
					d := newRangeDecoder(buf[:])
					if got := decodeCELTLaplace(&d, zero, decay); got != want || d.rng != e.rng {
						t.Fatalf("Laplace round-trip %d: got %d want %d", delta, got, want)
					}
				}

				check(0, 0, 0, zero)
				// Enumerate the CDF independently of the encoder's tail shortcut.
				low, width := zero, (32768-32-zero)*(16384-decay)/32768
				for mag := 1; low < 32768; mag++ {
					for sign := -1; sign <= 1; sign += 2 {
						high := min(low+width+1, 32768)
						if mag <= 20 || mag%997 == 0 || high >= 32767 {
							check(sign*mag, sign*mag, low, high)
						}
						if high >= 32767 {
							check(sign*1000000, sign*mag, low, high)
						}
						low = high
					}
					width = width * 2 * decay / 32768
				}
			}
		}
	}
}

func TestCELTCoarseEnergyEncoding(t *testing.T) {
	random := rand.New(rand.NewSource(42))
	for config := 12; config < 32; config++ {
		for channels := 1; channels <= 2; channels++ {
			f, _ := celtFrameFromTOC(byte(config<<3 | (channels-1)<<2))
			for _, size := range []int{1, 2, 3, 4, 8, 16, 32, 64, 128, 256} {
				var history celtEnergy
				for frame := 0; frame < 4; frame++ {
					var target celtEnergy
					for c := range target {
						for i := range target[c] {
							target[c][i] = int32(random.Intn(28000) - 18000)
						}
					}
					buf := make([]byte, size)
					e := newRangeEncoder(buf)
					// Write the flags that the real decoder expects. A hybrid
					// frame would have SILK symbols before these flags; here
					// only the CELT energy stage is being exercised.
					e.encodeBit(false, 15)
					if f.start == 0 && e.tell()+16 <= size*8 {
						e.encodeBit(false, 1)
					}
					if f.lm > 0 && e.tell()+3 <= size*8 {
						e.encodeBit(false, 3)
					}
					intra := frame%2 == 0 && e.tell()+3 <= size*8
					if e.tell()+3 <= size*8 {
						e.encodeBit(intra, 3)
					}
					decoded := history
					residual := encodeCELTCoarseEnergy(&e, f, intra, &target, &history)
					if e.tell() > size*8 {
						t.Fatalf("config %d, %d bytes: budget exceeded", config, size)
					}
					if err := e.finish(); err != nil {
						t.Fatalf("config %d, %d bytes: %v", config, size, err)
					}
					d := newRangeDecoder(buf)
					h := decodeCELTHeader(&d, f)
					if h.intra != intra || h.silence {
						t.Fatal("header mismatch")
					}
					decodeCELTCoarseEnergy(&d, f, h.intra, &decoded)
					if decoded != history || d.rng != e.rng || d.tellFrac() != e.tellFrac() || d.failed {
						t.Fatalf("config %d, %d channels, %d bytes, frame %d: coarse energy mismatch", config, channels, size, frame)
					}
					for c := 0; c < channels; c++ {
						for i := f.start; i < f.end; i++ {
							if decoded[c][i]+residual[c][i] != target[c][i] {
								t.Fatal("residual mismatch")
							}
						}
					}
					if channels == 1 {
						history[1] = history[0]
					}
				}
			}
		}
	}
}

func TestCELTCoarseEnergySmallBudget(t *testing.T) {
	f := celtFrame{lm: 0, end: 1, channels: 1}
	for remaining := 0; remaining <= 16; remaining++ {
		for _, delta := range []int32{-3, -1, 0, 1, 3} {
			var buf [4]byte
			e := newRangeEncoder(buf[:])
			prefix := len(buf)*8 - e.tell() - remaining
			e.rawBits(0, prefix)
			var target, energy, decoded celtEnergy
			target[0][0] = delta << 10
			encodeCELTCoarseEnergy(&e, f, true, &target, &energy)
			if err := e.finish(); err != nil {
				t.Fatalf("remaining %d, delta %d: %v", remaining, delta, err)
			}
			d := newRangeDecoder(buf[:])
			d.rawBits(prefix)
			decodeCELTCoarseEnergy(&d, f, true, &decoded)
			want := delta
			switch {
			case remaining == 0:
				want = -1
			case remaining == 1:
				want = min(max(delta, -1), 0)
			case remaining < 15:
				want = min(max(delta, -1), 1)
			}
			if energy[0][0] != want<<10 || decoded != energy || d.rng != e.rng || d.tellFrac() != e.tellFrac() {
				t.Fatalf("remaining %d, delta %d: got %d want %d", remaining, delta, energy[0][0], want<<10)
			}
		}
	}
}

func TestCELTCoarseEnergyQuantization(t *testing.T) {
	f := celtFrame{lm: 3, end: celtBandCount, channels: 2}
	for _, intra := range []bool{true, false} {
		var target, energy celtEnergy
		for c := range target {
			for i := range target[c] {
				target[c][i] = int32(i*317 - c*233 - 1500)
				energy[c][i] = target[c][i] - 400
			}
		}
		var buf [256]byte
		e := newRangeEncoder(buf[:])
		residual := encodeCELTCoarseEnergy(&e, f, intra, &target, &energy)
		for c := range residual {
			for i, v := range residual[c] {
				if v < -512 || v > 512 {
					t.Fatalf("intra %v, channel %d band %d: residual %d", intra, c, i, v)
				}
			}
		}
	}
}

func FuzzCELTCoarseEnergyEncoding(f *testing.F) {
	f.Add(byte(0xfc), byte(128), true, []byte{0, 0, 0xff, 0x7f, 0, 0x80})
	f.Add(byte(0x80), byte(1), false, []byte{0x55, 0xaa})
	f.Fuzz(func(t *testing.T, toc, size byte, intra bool, data []byte) {
		frame, ok := celtFrameFromTOC(toc)
		if !ok || len(data) < 2 {
			return
		}
		var target, energy celtEnergy
		for c := range target {
			for i := range target[c] {
				j := (c*celtBandCount + i) * 4 % len(data)
				target[c][i] = int32(int16(uint16(data[j]) | uint16(data[(j+1)%len(data)])<<8))
				energy[c][i] = int32(int16(uint16(data[(j+2)%len(data)]) | uint16(data[(j+3)%len(data)])<<8))
			}
		}
		decoded := energy
		buf := make([]byte, int(size)+1)
		e := newRangeEncoder(buf)
		encodeCELTCoarseEnergy(&e, frame, intra, &target, &energy)
		if e.tell() > len(buf)*8 {
			t.Fatal("budget exceeded")
		}
		if err := e.finish(); err != nil {
			t.Fatal(err)
		}
		d := newRangeDecoder(buf)
		decodeCELTCoarseEnergy(&d, frame, intra, &decoded)
		if decoded != energy || d.rng != e.rng || d.tellFrac() != e.tellFrac() || d.failed {
			t.Fatal("coarse energy mismatch")
		}
	})
}
