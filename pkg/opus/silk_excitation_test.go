package opus

import (
	"encoding/hex"
	"testing"
	"time"
)

// The packets from TestSILKParameters were decoded with libopus 1.5.2.
// Expected final ranges come from OPUS_GET_FINAL_RANGE (4031), not our decoder.
func TestSILKExcitationPackets(t *testing.T) {
	tests := []struct {
		packet string
		rng    uint32
	}{
		{"000be5f3b1c0", 0x4d471f00},
		{"0008a68f48", 0x6a3e464},
		{"08836d87a2f09ef7195b45de544292b4c53daf99e97e013f1e393fbec0", 0x5eba4800},
		{"08a02a512f4c8f8c27305b1b85dac1e8", 0x764bbea},
		{"2885721c6232b1b609e45f5662e21567f5353ec0", 0x29c3ed70},
		{"289839e3985e89db38e9e2437912ab1d0e83e77d91fc016fd0", 0xa0a8dca},
		{"4082b6667df3a14f298a9c515caf21509deea910", 0xad46884},
		{"409ec32d203adf910410a958ed9b7d057bb94280", 0xf4eece},
		{"48828936de9ce6594e942b0adf72e916087ca684ada6c3db9f6e0a825ebcdf5e8e55b4cae53965ebf861d70ab485110f26e4080612e0bf5bf78cbbf73300688e2b7966b76b30203260", 0x15d2fa8},
		{"489c93925705c23ba0a5b722995bf00775ce41c5c48e73b1b749b3250892bc6118", 0x4fc3f70},
		{"48852b74eee1acea8fc5751bc1d3ade0ae87583e476fab813649012d8cfcea4a45884fe67e80", 0x5f736fcc},
		{"4897f1207f30d77ee10d2f55815c2331a030bcd1ad12a42153da87853d910553e3a9175c026efa6c1884", 0x52a18e7},
	}
	for _, tt := range tests {
		p, err := hex.DecodeString(tt.packet)
		if err != nil {
			t.Fatal(err)
		}
		d := newRangeDecoder(p[1:])
		h := decodeSILKHeader(&d, 1, 1)
		signal, offset := decodeSILKFrameType(&d, h.vad[0] != 0)
		rate := int(parseSampleRate(p[0] >> 3))
		subframes := int(parseFrameSize(p[0]>>3) / (5 * time.Millisecond))
		decodeSILKGains(&d, signal, subframes, false, 0)
		decodeSILKLSF(&d, signal, rate == 16000, subframes)
		if signal == silkVoiced {
			decodeSILKLTP(&d, rate, subframes, false, true, 0)
		}
		var dst [320]int32
		decodeSILKExcitation(&d, dst[:rate/200*subframes], signal, offset)
		if d.rng != tt.rng || d.tell() > (len(p)-1)*8 {
			t.Errorf("packet %s: range %#x, want %#x; tell %d", tt.packet, d.rng, tt.rng, d.tell())
		}
	}
}

// MB 10 ms has 128 coded samples, of which only 120 are synthesized. The
// final block has zero shell pulses but ten extra bits per sample, including
// in the padding. A following symbol verifies the bitstream position.
func TestSILKExcitationPadding(t *testing.T) {
	var b [128]byte
	e := newRangeEncoder(b[:])
	e.encodeICDF(2, []uint8{192, 128, 64, 0}, 8)
	e.encodeICDF(0, silkPulseRateICDF[0][:], 8)
	for i := 0; i < 7; i++ {
		e.encodeICDF(0, silkPulseCountICDF[0][:], 8)
	}
	e.encodeICDF(17, silkPulseCountICDF[0][:], 8)
	for i := 1; i < 10; i++ {
		e.encodeICDF(17, silkPulseCountICDF[9][:], 8)
	}
	e.encodeICDF(0, silkPulseCountICDF[9][1:], 8)
	// All coefficients in this block (including padding) have LSBs.
	for i := 0; i < 16; i++ {
		for bit := 9; bit >= 0; bit-- {
			e.encodeICDF((i+1)>>bit&1, []uint8{120, 0}, 8)
		}
	}
	for i := 0; i < 16; i++ {
		e.encodeICDF(i%2, []uint8{255, 0}, 8)
	}
	e.encodeUint(6, 7)
	if err := e.finish(); err != nil {
		t.Fatal(err)
	}
	d := newRangeDecoder(b[:])
	var dst [120]int32
	decodeSILKExcitation(&d, dst[:], silkUnvoiced, 0)
	if got := d.decodeUint(7); got != 6 || d.rng != e.rng || d.tell() != e.tell() {
		t.Fatalf("following symbol %d; range %#x/%#x; tell %d/%d", got, d.rng, e.rng, d.tell(), e.tell())
	}
	// Read the pulse data separately to test signs and padding values.
	d = newRangeDecoder(b[:])
	d.decodeICDF([]uint8{192, 128, 64, 0}, 8)
	var pulses [128]int16
	decodeSILKPulses(&d, pulses[:], silkUnvoiced, 0)
	for i, p := range pulses {
		var want int16
		if i >= 112 {
			want = int16(i - 111)
			if i%2 == 0 {
				want = -want
			}
		}
		if p != want {
			t.Fatalf("pulse %d: %d != %d", i, p, want)
		}
	}
}

// A non-zero shell block distributes all 16 pulses to its first sample.
func TestSILKShell(t *testing.T) {
	var b [32]byte
	e := newRangeEncoder(b[:])
	for level := 3; level >= 0; level-- {
		e.encodeICDF(16, silkShellICDF[level][135:], 8)
	}
	if err := e.finish(); err != nil {
		t.Fatal(err)
	}
	d := newRangeDecoder(b[:])
	var pulses [16]int16
	for i := range pulses {
		pulses[i] = -1
	}
	decodeSILKShell(&d, pulses[:], 16, 3)
	if pulses != ([16]int16{16}) || d.rng != e.rng || d.tell() != e.tell() {
		t.Fatalf("pulses %v, range %#x/%#x", pulses, d.rng, e.rng)
	}
}

func FuzzSILKExcitation(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0})
	f.Add([]byte{255, 255, 255, 255})
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, n := range []int{80, 120, 160, 240, 320} {
			for signal := 0; signal <= 2; signal++ {
				for offset := 0; offset < 2; offset++ {
					d := newRangeDecoder(data)
					var dst [320]int32
					decodeSILKExcitation(&d, dst[:n], signal, offset)
					for _, v := range dst[:n] {
						if v < -(1<<29) || v >= 1<<29 {
							t.Fatalf("excitation %d", v)
						}
					}
				}
			}
		}
	})
}

// Expected values use the Q23 equations from RFC 6716 section 4.2.7.8.6,
// converted to the reference implementation's integer-pulse Q14 scale.
func TestSILKExcitationReconstruction(t *testing.T) {
	pulses := []int16{0, 1, -1, 2, -2, 0, 16, -16, 17407, -17407, 0, 0}
	tests := []struct {
		signal, offset int
		seed           uint32
		want           [12]int32
	}{
		{silkInactive, 0, 0, [12]int32{1600, -16704, -13504, -33088, 29888, -1600, -262464, 259264, 285196608, -285193408, 1600, 1600}},
		{silkUnvoiced, 1, 1, [12]int32{3840, 18944, -11264, 35328, 27648, 3840, -264704, -257024, 285198848, 285191168, 3840, -3840}},
		{silkVoiced, 0, 2, [12]int32{512, 15616, -14592, -32000, 30976, 512, 261376, -260352, 285195520, 285194496, 512, -512}},
		{silkVoiced, 1, 3, [12]int32{1600, -16704, -13504, 33088, 29888, -1600, 262464, 259264, 285196608, -285193408, -1600, -1600}},
	}
	for _, tt := range tests {
		var dst [12]int32
		reconstructSILKExcitation(dst[:], pulses, tt.signal, tt.offset, tt.seed)
		if dst != tt.want {
			t.Fatalf("signal %d offset %d: %v, want %v", tt.signal, tt.offset, dst, tt.want)
		}
	}
}
