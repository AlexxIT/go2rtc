package opus

import (
	"encoding/hex"
	"testing"
	"time"
)

// Voiced packets from TestSILKParameters (libopus 1.5.2). The LTP indices
// and final range were calculated separately using the RFC PDFs and the
// range decoder state after LSF decoding.
func TestSILKLTPPackets(t *testing.T) {
	tests := []struct {
		packet  string
		primary int
		want    silkLTP
		rng     uint32
		tell    int
	}{
		{"08a02a512f4c8f8c27305b1b85dac1e8", 36, silkLTP{
			lags:   [4]int{36, 36, 36, 36},
			coeffs: [4][5]int8{{9, -21, 84, 72, -18}, {9, -21, 84, 72, -18}, {9, -21, 84, 72, -18}, {9, -21, 84, 72, -18}},
			scale:  15565,
		}, 0x6a55900, 70},
		{"409ec32d203adf910410a958ed9b7d057bb94280", 73, silkLTP{
			lags:   [4]int{73, 73},
			coeffs: [4][5]int8{{-11, 42, 88, 4, 1}, {-16, 70, 83, -21, 11}},
			scale:  15565,
		}, 0x31e5880, 47},
		{"489c93925705c23ba0a5b722995bf00775ce41c5c48e73b1b749b3250892bc6118", 73, silkLTP{
			lags:   [4]int{73, 73, 73, 73},
			coeffs: [4][5]int8{{-11, 42, 88, 4, 1}, {-16, 70, 83, -21, 11}, {-16, 70, 83, -21, 11}, {-16, 70, 83, -21, 11}},
			scale:  15565,
		}, 0x28bb100, 63},
	}
	for _, tt := range tests {
		p, err := hex.DecodeString(tt.packet)
		if err != nil {
			t.Fatal(err)
		}
		d := newRangeDecoder(p[1:])
		h := decodeSILKHeader(&d, 1, 1)
		signal, _ := decodeSILKFrameType(&d, h.vad[0] != 0)
		if signal != silkVoiced {
			t.Fatal("expected voiced frame")
		}
		subframes := int(parseFrameSize(p[0]>>3) / (5 * time.Millisecond))
		rate := int(parseSampleRate(p[0] >> 3))
		decodeSILKGains(&d, signal, subframes, false, 0)
		decodeSILKLSF(&d, signal, rate == 16000, subframes)
		got, primary := decodeSILKLTP(&d, rate, subframes, false, true, 0)
		if got != tt.want || primary != tt.primary || d.rng != tt.rng || d.tell() != tt.tell {
			t.Fatalf("packet %s: got %+v, primary %d, range %#x, tell %d", tt.packet, got, primary, d.rng, d.tell())
		}
	}
}

func TestSILKLTPCoding(t *testing.T) {
	tests := []struct {
		name                                                         string
		rate, subframes                                              int
		relative, readScale                                          bool
		previous, delta, hi, lo, contour, periodicity, filter, scale int
		primary                                                      int
		lags                                                         [4]int
		coeffs                                                       [5]int8
		factor                                                       int32
	}{
		{"NB 10ms", 8000, 2, false, true, 0, 0, 0, 0, 1, 0, 7, 2, 16, [4]int{17, 16}, [5]int8{16, 14, 38, -3, 33}, 8192},
		{"NB 20ms", 8000, 4, false, false, 0, 0, 0, 0, 2, 1, 4, 0, 16, [4]int{16, 16, 17, 18}, [5]int8{6, -11, 74, 53, -9}, 15565},
		{"MB 10ms", 12000, 2, false, true, 0, 0, 31, 5, 11, 2, 31, 1, 215, [4]int{212, 216}, [5]int8{2, 0, 9, 10, 88}, 12288},
		{"MB 20ms", 12000, 4, true, false, 200, 0, 3, 5, 15, 1, 7, 0, 47, [4]int{44, 46, 48, 50}, [5]int8{26, 39, 59, 3, -8}, 15565},
		{"WB 10ms", 16000, 2, true, false, 32, 1, 0, 0, 11, 0, 0, 0, 24, [4]int{32, 32}, [5]int8{4, 6, 24, 7, 5}, 15565},
		{"WB 20ms", 16000, 4, true, false, 287, 20, 0, 0, 33, 2, 29, 0, 298, [4]int{288, 288, 288, 288}, [5]int8{-13, 44, 122, 4, -24}, 15565},
		{"WB next relative", 16000, 4, true, false, 298, 1, 0, 0, 33, 2, 0, 0, 290, [4]int{281, 287, 288, 288}, [5]int8{-6, 27, 61, 39, 5}, 15565},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var b [64]byte
			e := newRangeEncoder(b[:])
			if tt.relative {
				e.encodeICDF(tt.delta, silkPitchDeltaICDF[:], 8)
			}
			if !tt.relative || tt.delta == 0 {
				e.encodeICDF(tt.hi, silkPitchLagICDF[:], 8)
				e.encodeICDF(tt.lo, silkPitchLowICDF[(tt.rate-8000)/4000], 8)
			}
			c := 0
			if tt.subframes == 4 {
				c++
			}
			if tt.rate != 8000 {
				c += 2
			}
			e.encodeICDF(tt.contour, silkPitchContourICDF[c], 8)
			e.encodeICDF(tt.periodicity, []uint8{179, 99, 0}, 8)
			for i := 0; i < tt.subframes; i++ {
				e.encodeICDF(tt.filter, silkLTPICDF[tt.periodicity], 8)
			}
			if tt.readScale {
				e.encodeICDF(tt.scale, []uint8{128, 64, 0}, 8)
			}
			// The next symbol is the excitation seed, even when scaling is absent.
			e.encodeICDF(3, []uint8{192, 128, 64, 0}, 8)
			if err := e.finish(); err != nil {
				t.Fatal(err)
			}
			d := newRangeDecoder(b[:])
			got, primary := decodeSILKLTP(&d, tt.rate, tt.subframes, tt.relative, tt.readScale, tt.previous)
			want := silkLTP{lags: tt.lags, scale: tt.factor}
			for i := 0; i < tt.subframes; i++ {
				want.coeffs[i] = tt.coeffs
			}
			if got != want || primary != tt.primary {
				t.Fatalf("got %+v lag %d; want %+v lag %d", got, primary, want, tt.primary)
			}
			if seed := d.decodeICDF([]uint8{192, 128, 64, 0}, 8); seed != 3 || d.rng != e.rng || d.tell() != e.tell() {
				t.Fatalf("seed %d, range %#x/%#x, tell %d/%d", seed, d.rng, e.rng, d.tell(), e.tell())
			}
		})
	}
}

func FuzzSILKLTP(f *testing.F) {
	f.Add([]byte{0})
	f.Add([]byte{255, 255, 255, 255})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, rate := range []int{8000, 12000, 16000} {
			for _, n := range []int{2, 4} {
				d := newRangeDecoder(data)
				_, primary := decodeSILKLTP(&d, rate, n, false, true, 0)
				for i := 0; i < 2; i++ {
					ltp, lag := decodeSILKLTP(&d, rate, n, true, false, primary)
					if lag < rate/500-8*(i+1) || lag > rate*18/1000-1+11*(i+1) {
						t.Fatalf("primary lag %d", lag)
					}
					for _, v := range ltp.lags[:n] {
						if v < rate/500 || v > rate*18/1000 {
							t.Fatalf("pitch lag %d", v)
						}
					}
					primary = lag
				}
			}
		}
	})
}
