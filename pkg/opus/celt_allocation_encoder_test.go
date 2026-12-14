package opus

import (
	"math/rand"
	"testing"
)

// Exercise the signalling after a variable-length coarse energy prefix,
// including implicit decisions when there is no room for more symbols.
func TestCELTAllocationEncoding(t *testing.T) {
	r := rand.New(rand.NewSource(46))
	for config := 12; config < 32; config++ {
		for channels := 1; channels <= 2; channels++ {
			f, _ := celtFrameFromTOC(byte(config<<3 | (channels-1)<<2))
			for _, transient := range []bool{false, true} {
				if transient && f.lm == 0 {
					continue
				}
				for _, size := range []int{1, 2, 3, 4, 5, 8, 12, 20, 40, 80, 160, 320, 1275} {
					for trial := 0; trial < 8; trial++ {
						var flags [celtBandCount]bool
						requested := celtAllocation{spread: trial % 4, trim: r.Intn(11)}
						for i := f.start; i < f.end; i++ {
							flags[i] = r.Intn(2) != 0
							if r.Intn(4) == 0 {
								requested.boosts[i] = 1 + r.Intn(200)
							}
						}
						coded := f.start + 1 + r.Intn(f.end-f.start)
						intensity := f.start + r.Intn(f.end-f.start+1)
						prefix := r.Intn(size * 8)
						checkCELTAllocationEncoding(t, f, transient, size, prefix, flags, trial&1 != 0, requested, coded, intensity, trial&2 != 0)
					}
				}
			}
		}
	}
}

func checkCELTAllocationEncoding(t *testing.T, f celtFrame, transient bool, size, prefix int, flags [celtBandCount]bool, selectTF bool, requested celtAllocation, coded, intensity int, dual bool) (celtAllocation, celtBitAllocation) {
	t.Helper()
	data := make([]byte, size)
	e := newRangeEncoder(data)
	for i := 0; i < prefix; i++ {
		e.encodeBit(i&1 != 0, 1)
	}

	tf := encodeCELTTimeFrequency(&e, f, transient, flags, selectTF)
	tfRange, tfTell := e.rng, e.tellFrac()
	a := encodeCELTAllocation(&e, f, transient, requested)
	aRange, aTell := e.rng, e.tellFrac()
	b := encodeCELTBitAllocation(&e, f, a, coded, intensity, dual)
	endRange, endTell := e.rng, e.tellFrac()
	if err := e.finish(); err != nil {
		t.Fatalf("frame %+v, size %d, prefix %d: %v (tell %d)", f, size, prefix, err, endTell)
	}

	d := newRangeDecoder(data)
	for i := 0; i < prefix; i++ {
		if d.decodeBit(1) != (i&1 != 0) {
			t.Fatal("prefix changed")
		}
	}
	if got := decodeCELTTimeFrequency(&d, f, transient); got != tf || d.rng != tfRange || d.tellFrac() != tfTell {
		t.Fatalf("frame %+v, size %d, prefix %d: TF mismatch %v/%v", f, size, prefix, got, tf)
	}
	if got := decodeCELTAllocation(&d, f, transient); got != a || d.rng != aRange || d.tellFrac() != aTell {
		t.Fatalf("frame %+v, size %d, prefix %d: allocation mismatch %+v/%+v", f, size, prefix, got, a)
	}
	if got := decodeCELTBitAllocation(&d, f, a); got != b || d.rng != endRange || d.tellFrac() != endTell || d.failed {
		t.Fatalf("frame %+v, size %d, prefix %d: bit allocation mismatch %+v/%+v", f, size, prefix, got, b)
	}
	checkCELTBitAllocation(t, f, a, b)
	return a, b
}

func TestCELTAllocationEncodingChoices(t *testing.T) {
	f := celtFrame{lm: 3, start: 0, end: 21, channels: 2}
	var flags [celtBandCount]bool
	for i := range flags {
		flags[i] = i%2 != 0
	}
	requested := celtAllocation{spread: celtSpreadLight, trim: 8}
	requested.boosts[2] = 48
	a, b := checkCELTAllocationEncoding(t, f, true, 320, 0, flags, true, requested, 18, 12, true)
	if a.spread != requested.spread || a.trim != requested.trim || a.boosts[2] != 48 || !a.antiCollapse || b.codedBands != 18 || b.intensity != 12 || !b.dualStereo {
		t.Fatalf("unexpected allocation: %+v / %+v", a, b)
	}

	// The last boosted band cannot be skipped. An intensity boundary must
	// also fit within the actual coded bands, even when requested higher.
	requested.boosts[19] = 80
	a, b = checkCELTAllocationEncoding(t, f, false, 320, 0, flags, false, requested, 2, 21, false)
	if a.boosts[19] == 0 || b.codedBands != 20 || b.intensity != 20 || b.dualStereo {
		t.Fatalf("unexpected constrained allocation: %+v / %+v", a, b)
	}

	// With an exhausted budget the syntax uses defaults and forced skips.
	a, b = checkCELTAllocationEncoding(t, f, true, 1, 7, flags, true, requested, 21, 21, true)
	if a.spread != celtSpreadNormal || a.trim != 5 || a.antiCollapse || b.codedBands != f.start+1 || b.dualStereo {
		t.Fatalf("unexpected defaults: %+v / %+v", a, b)
	}
}

func TestCELTTimeFrequencyEncodingChoices(t *testing.T) {
	f := celtFrame{lm: 3, start: 0, end: 21, channels: 1}
	var flags [celtBandCount]bool
	for i := range flags {
		flags[i] = i%2 != 0
	}
	for _, selectTF := range []bool{false, true} {
		e := newRangeEncoder(make([]byte, 64))
		tf := encodeCELTTimeFrequency(&e, f, true, flags, selectTF)
		for i, v := range tf {
			want := 3
			if selectTF {
				want = 1
			}
			if flags[i] {
				want = 0
				if selectTF {
					want = -1
				}
			}
			if v != want {
				t.Fatalf("band %d: TF %d, want %d", i, v, want)
			}
		}
	}
	e := newRangeEncoder(make([]byte, 1))
	e.rawBits(0, 7)
	tf := encodeCELTTimeFrequency(&e, f, true, flags, true)
	for i, v := range tf {
		if v != 3 {
			t.Fatalf("band %d: implicit TF %d, want 3", i, v)
		}
	}
}

func FuzzCELTAllocationEncoding(f *testing.F) {
	f.Add(byte(0xfc), uint16(80), uint16(100), []byte{1, 2, 3, 4})
	f.Add(byte(0x74), uint16(1), uint16(7), []byte{255})
	f.Fuzz(func(t *testing.T, toc byte, length, consumed uint16, choices []byte) {
		frame, ok := celtFrameFromTOC(toc)
		if !ok || len(choices) == 0 {
			return
		}
		size := int(length%1275) + 1
		var flags [celtBandCount]bool
		requested := celtAllocation{spread: int(choices[0] % 4), trim: int(choices[0] % 11)}
		for i := frame.start; i < frame.end; i++ {
			v := choices[i%len(choices)]
			flags[i] = v&1 != 0
			if v&2 != 0 {
				requested.boosts[i] = int(v)
			}
		}
		v := int(choices[0])
		coded := frame.start + 1 + v%(frame.end-frame.start)
		intensity := frame.start + v%(frame.end-frame.start+1)
		checkCELTAllocationEncoding(t, frame, frame.lm > 0 && v&4 != 0, size, int(consumed)%(size*8), flags, v&8 != 0, requested, coded, intensity, v&16 != 0)
	})
}
