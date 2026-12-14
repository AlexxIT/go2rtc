package opus

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func TestCELTFrameFromTOC(t *testing.T) {
	for config := 0; config < 32; config++ {
		for channels := 1; channels <= 2; channels++ {
			f, ok := celtFrameFromTOC(byte(config<<3 | (channels-1)<<2))
			if config < 12 {
				if ok {
					t.Fatalf("SILK config %d accepted", config)
				}
				continue
			}
			wantStart, wantEnd, wantLM := 0, 0, config%4
			if config < 16 {
				wantStart, wantEnd, wantLM = 17, 19+2*((config-12)/2), 2+config%2
			} else {
				wantEnd = []int{13, 17, 19, 21}[(config-16)/4]
			}
			if !ok || f != (celtFrame{wantLM, wantStart, wantEnd, channels}) || f.samples() != 120<<wantLM {
				t.Fatalf("config %d, channels %d: %+v", config, channels, f)
			}
		}
	}
}

// The payloads were encoded with libopus 1.5.2 in restricted-low-delay
// mode. Intermediate energies and range state were computed independently
// from the payload bits using the reference probability distributions.
// Nonzero history is deliberately injected for inter-prediction tests;
// it is not the final energy history of the preceding libopus packet.
func TestCELTCoarseEnergyPackets(t *testing.T) {
	data, err := os.ReadFile("testdata/celt_coarse.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Packet  string
		Header  [6]int
		Energy  celtEnergy
		Rng     uint32
		Tell    int
		Raw     int
		History bool
	}
	if err = json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors) != 16 {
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
		want := celtHeader{v.Header[0] != 0, v.Header[1] != 0, v.Header[2] != 0, v.Header[3], v.Header[4], v.Header[5]}
		if h != want {
			t.Fatalf("vector %d header %+v, want %+v", i, h, want)
		}
		var energy celtEnergy
		if v.History {
			for b := range energy[0] {
				energy[0][b] = int32(b*811%12000 - 8000)
				energy[1][b] = int32(b*1319%16000 - 10000)
			}
		}
		decodeCELTCoarseEnergy(&d, f, h.intra, &energy)
		if energy != v.Energy || d.rng != v.Rng || d.tell() != v.Tell || d.rawOffset != v.Raw {
			t.Fatalf("vector %d energy %v want %v; range %x/%x tell %d/%d raw %d/%d", i, energy, v.Energy, d.rng, v.Rng, d.tell(), v.Tell, d.rawOffset, v.Raw)
		}
	}
}

func TestCELTHeaderPostfilter(t *testing.T) {
	var buf [16]byte
	e := newRangeEncoder(buf[:])
	e.encodeBit(false, 15) // not silence
	e.encodeBit(true, 1)   // postfilter
	e.encodeUint(2, 6)
	e.rawBits(13, 6)
	e.rawBits(6, 3)
	e.encodeICDF(2, []uint8{2, 1, 0}, 2)
	e.encodeBit(true, 3) // transient
	e.encodeBit(true, 3) // intra
	if err := e.finish(); err != nil {
		t.Fatal(err)
	}
	d := newRangeDecoder(buf[:])
	want := celtHeader{transient: true, intra: true, pitch: 76, gain: 7, tapset: 2}
	if h := decodeCELTHeader(&d, celtFrame{lm: 3, end: 21, channels: 1}); h != want || d.rng != e.rng || d.tell() != e.tell() {
		t.Fatalf("header %+v, want %+v", h, want)
	}
}

func TestCELTHeaderHybrid(t *testing.T) {
	var buf [16]byte
	e := newRangeEncoder(buf[:])
	e.encodeBit(true, 1)  // pretend SILK consumed this symbol
	e.encodeBit(true, 3)  // transient
	e.encodeBit(false, 3) // inter
	if err := e.finish(); err != nil {
		t.Fatal(err)
	}
	d := newRangeDecoder(buf[:])
	if !d.decodeBit(1) {
		t.Fatal("prefix")
	}
	f, _ := celtFrameFromTOC(15 << 3)
	if h := decodeCELTHeader(&d, f); h != (celtHeader{transient: true}) || d.rng != e.rng || d.tell() != e.tell() {
		t.Fatalf("hybrid header %+v", h)
	}
}

func TestCELTEnergyBudget(t *testing.T) {
	// Use one band to check every low-budget fallback in isolation.
	f := celtFrame{end: 1, channels: 1}
	for _, v := range []struct{ remaining, symbol, want int }{{0, 0, -1024}, {1, 0, 0}, {1, 1, -1024}, {2, 0, 0}, {2, 1, -1024}, {2, 2, 1024}} {
		var buf [2]byte
		e := newRangeEncoder(buf[:])
		if v.remaining == 1 {
			e.encodeBit(v.symbol != 0, 1)
		} else if v.remaining == 2 {
			e.encodeICDF(v.symbol, []uint8{2, 1, 0}, 2)
		}
		if err := e.finish(); err != nil {
			t.Fatal(err)
		}
		d := newRangeDecoder(buf[:])
		d.totalBits += len(buf)*8 - d.tell() - v.remaining
		var energy celtEnergy
		decodeCELTCoarseEnergy(&d, f, true, &energy)
		if energy[0][0] != int32(v.want) || d.rng != e.rng {
			t.Fatalf("budget %+v: %v", v, energy[0][0])
		}
	}
}

func TestCELTSilence(t *testing.T) {
	var buf [8]byte
	e := newRangeEncoder(buf[:])
	e.encodeBit(true, 15)
	if err := e.finish(); err != nil {
		t.Fatal(err)
	}
	d := newRangeDecoder(buf[:])
	f := celtFrame{lm: 3, end: 21, channels: 2}
	if h := decodeCELTHeader(&d, f); h != (celtHeader{silence: true}) || d.tell() != len(buf)*8 {
		t.Fatalf("silence: %+v, tell %d", h, d.tell())
	}
	rng := d.rng
	var energy celtEnergy
	decodeCELTCoarseEnergy(&d, f, false, &energy)
	if d.rng != rng || d.tell() != len(buf)*8 {
		t.Fatal("silence consumed further bits")
	}
}

// Check the Laplace CDF with explicit intervals, including both signs and
// the far tail where each remaining symbol has a unit probability.
func TestCELTLaplace(t *testing.T) {
	for _, model := range [][2]uint32{{72 << 7, 127 << 6}, {24 << 7, 179 << 6}, {177 << 7, 11 << 6}} {
		low, width := model[0], (32768-32-model[0])*(16384-model[1])/32768
		for mag := 1; low < 32768; mag++ {
			for sign := -1; sign <= 1; sign += 2 {
				high := min(low+width+1, 32768)
				if low < high && (mag <= 12 || mag%97 == 0 || high == 32768) {
					var buf [8]byte
					e := newRangeEncoder(buf[:])
					e.encode(low, high, 32768)
					if err := e.finish(); err != nil {
						t.Fatal(err)
					}
					d := newRangeDecoder(buf[:])
					if got := decodeCELTLaplace(&d, model[0], model[1]); got != mag*sign || d.rng != e.rng {
						t.Fatalf("model %v, got %d want %d", model, got, mag*sign)
					}
				}
				low = high
			}
			width = width * 2 * model[1] / 32768
		}
	}
}

func FuzzCELTCoarseEnergy(f *testing.F) {
	f.Add([]byte{0xfc, 0x12, 0x34, 0x56})
	f.Add([]byte{0x80, 0xff, 0xff})
	f.Add([]byte{0x78})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 || len(data) > 1276 {
			return
		}
		frame, ok := celtFrameFromTOC(data[0])
		if !ok {
			return
		}
		d := newRangeDecoder(data[1:])
		h := decodeCELTHeader(&d, frame)
		var energy celtEnergy
		decodeCELTCoarseEnergy(&d, frame, h.intra, &energy)
		if d.rng <= 1<<23 || d.tell() > len(data[1:])*8+15 {
			t.Fatalf("invalid range state: %+v", d)
		}
	})
}
