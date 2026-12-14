package opus

import (
	"slices"
	"testing"
)

func TestSILKLSFToLPC(t *testing.T) {
	// Q12 reference values calculated independently from the RFC equations
	// with full polynomial convolution and RFC 8251 overflow checks.
	tests := []struct {
		lsf  []int32
		want [16]int16
	}{
		{[]int32{1536, 4480, 7680, 10624, 13824, 16896, 20096, 23040, 26368, 29184}, [16]int16{2681, 30, 471, -120, 288, -82, 268, -184, 234, -164}},
		{[]int32{250, 253, 1836, 1839, 7363, 8117, 8121, 17356, 19672, 19675}, [16]int16{16008, -28700, 32670, -28187, 20406, -12254, 5521, -1651, 285, -22}},
		{[]int32{23556, 23559, 24161, 27444, 32291, 32294, 32298, 32301, 32304, 32307}, [16]int16{-16254, -29603, -32668, -24239, -12649, -4702, -1229, -216, -23, -1}},
		{[]int32{896, 2944, 4864, 6912, 8832, 10880, 12800, 14848, 16768, 18816, 20736, 22784, 24704, 26624, 28544, 30592}, [16]int16{2435, 167, 527, -128, 336, -104, 171, -11, 53, 30, 25, 9, 31, 0, -20, 122}},
		{[]int32{100, 103, 143, 146, 2744, 2961, 2966, 8742, 8756, 8766, 14541, 15648, 15656, 22820, 24288, 24291}, [16]int16{15981, -28887, 32696, -26715, 17462, -10019, 5448, -2879, 1412, -589, 191, -44, 6, 0, 0, 0}},
		{[]int32{15857, 15860, 18147, 24185, 24255, 24343, 24348, 27779, 32370, 32380, 32391, 32394, 32402, 32411, 32418, 32421}, [16]int16{-15587, -28290, -32672, -27024, -17073, -8570, -3501, -1179, -328, -75, -14, -2}},
	}
	for _, tt := range tests {
		got := silkLSFToLPC(tt.lsf)
		if got != tt.want || !silkLPCStable(got[:len(tt.lsf)]) {
			t.Fatalf("LSF %v: LPC = %v, want %v", tt.lsf, got, tt.want)
		}
	}
}

func TestSILKFrameLPC(t *testing.T) {
	previous := []int32{1536, 4480, 7680, 10624, 13824, 16896, 20096, 23040, 26368, 29184}
	current := []int32{250, 253, 1836, 1839, 7363, 8117, 8121, 17356, 19672, 19675}
	want := [5][16]int16{
		{2681, 30, 471, -120, 288, -82, 268, -184, 234, -164},
		{7793, -6694, 4906, -3968, 4007, -4347, 3464, -1425, 387, -202},
		{12916, -18920, 19327, -17957, 17592, -16562, 11634, -4952, 1262, -273},
		{15793, -28107, 32745, -30957, 26998, -20831, 12126, -4572, 1005, -119},
		{16008, -28700, 32670, -28187, 20406, -12254, 5521, -1651, 285, -22},
	}
	for weight := 0; weight <= 4; weight++ {
		first, second := silkFrameLPC(current, previous, weight)
		if first != want[weight] || second != want[4] {
			t.Fatalf("weight %d: LPC = %v, %v", weight, first, second)
		}
	}
	// Reset, uncoded side channel, or a change of LPC order.
	for _, prev := range [][]int32{nil, make([]int32, 16)} {
		first, second := silkFrameLPC(current, prev, 0)
		if first != want[4] || second != want[4] {
			t.Fatalf("reset: LPC = %v, %v", first, second)
		}
	}
}

func TestSILKLPCStable(t *testing.T) {
	for _, tt := range []struct {
		lpc  []int16
		want bool
	}{
		{[]int16{0, 0}, true},
		{[]int16{2048, 0}, true},
		{[]int16{4096, 0}, false},
		{[]int16{0, -4096}, false},
		{[]int16{8186, -4094}, false}, // excessive prediction gain
		{[]int16{32767, -32768}, false},
		{[]int16{32767, -32768, -4094}, false}, // intermediate overflow (RFC 8251)
	} {
		if got := silkLPCStable(tt.lpc); got != tt.want {
			t.Fatalf("LPC %v: stable = %v, want %v", tt.lpc, got, tt.want)
		}
	}
}

func TestSILKLPCVectors(t *testing.T) {
	// FNV-1a checksums from the independent full-polynomial reference.
	// Include frequencies clustered near either endpoint (bandwidth
	// expansion required), as well as widely distributed frequencies.
	for _, tt := range []struct {
		delta []int32
		want  uint32
	}{
		{silkLSFDeltaNB[:], 0x7e631613},
		{silkLSFDeltaWB[:], 0x5200c661},
	} {
		order := len(tt.delta) - 1
		free := 32768
		for _, d := range tt.delta {
			free -= int(d)
		}
		hash := uint32(2166136261)
		for j := 0; j < 2048; j++ {
			var lsf [16]int32
			for i := 0; i < order; i++ {
				var v int
				switch j % 4 {
				case 0:
					v = (j*13 + i*3) % 100
				case 1:
					v = free - (j*13+i*3)%100
				default:
					v = (j*1103 + i*4271 + j*i*173 + i*i*319) % (free + 1)
				}
				lsf[i] = int32(v)
			}
			slices.Sort(lsf[:order])
			var offset int32
			for i := 0; i < order; i++ {
				offset += tt.delta[i]
				lsf[i] += offset
			}
			lpc := silkLSFToLPC(lsf[:order])
			if !silkLPCStable(lpc[:order]) {
				t.Fatalf("order %d vector %d: unstable LPC %v", order, j, lpc)
			}
			for _, v := range lpc[:order] {
				hash = (hash ^ uint32(uint8(v))) * 16777619
				hash = (hash ^ uint32(uint8(v>>8))) * 16777619
			}
		}
		if hash != tt.want {
			t.Fatalf("order %d: checksum = %#x, want %#x", order, hash, tt.want)
		}
	}
}

func FuzzSILKLSFToLPC(f *testing.F) {
	f.Add(false, uint8(6), []byte{0, 20, 13, 6})
	f.Add(true, uint8(25), []byte{20, 0, 10})
	f.Fuzz(func(t *testing.T, wideband bool, stage1 uint8, data []byte) {
		indices := silkLSFIndices{stage1: int(stage1 & 31)}
		for i := 0; i < min(len(data), len(indices.stage2)); i++ {
			indices.stage2[i] = int8(data[i]%21) - 10
		}
		lsf := reconstructSILKLSF(indices, wideband)
		order := 10
		if wideband {
			order = 16
		}
		lpc := silkLSFToLPC(lsf[:order])
		if !silkLPCStable(lpc[:order]) {
			t.Fatalf("unstable LPC: %v", lpc)
		}
	})
}
