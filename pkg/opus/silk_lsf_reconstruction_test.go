package opus

import "testing"

func TestReconstructSILKLSF(t *testing.T) {
	// Expected Q15 values calculated independently using the reference
	// libopus Q9 weight tables instead of the RFC square root formula.
	tests := []struct {
		name     string
		wideband bool
		stage1   int
		stage2   [16]int8
		want     [16]int32
	}{
		{"NB zero residual", false, 0, [16]int8{}, [16]int32{1536, 4480, 7680, 10624, 13824, 16896, 20096, 23040, 26368, 29184}},
		{"NB local correction", false, 0, [16]int8{-10, -3, 4, -10, -3, 4, -10, -3, 4, -10}, [16]int32{250, 253, 1836, 1839, 7363, 8117, 8121, 17356, 19672, 19675}},
		{"NB fallback", false, 6, [16]int8{-4, 3, 10, -4, 3, 10, -4, 3, 10, -4}, [16]int32{1621, 10789, 11112, 11115, 22646, 22649, 22653, 28217, 28220, 28223}},
		{"NB saturation", false, 31, [16]int8{10, 10, 10, 10, 10, 10, 10, 10, 10, 10}, [16]int32{23556, 23559, 24161, 27444, 32291, 32294, 32298, 32301, 32304, 32307}},
		{"WB zero residual", true, 0, [16]int8{}, [16]int32{896, 2944, 4864, 6912, 8832, 10880, 12800, 14848, 16768, 18816, 20736, 22784, 24704, 26624, 28544, 30592}},
		{"WB local correction", true, 0, [16]int8{-10, -3, 4, -10, -3, 4, -10, -3, 4, -10, -3, 4, -10, -3, 4, -10}, [16]int32{100, 103, 143, 146, 2744, 2961, 2966, 8742, 8756, 8766, 14541, 15648, 15656, 22820, 24288, 24291}},
		{"WB fallback", true, 25, [16]int8{-6, 1, 8, -6, 1, 8, -6, 1, 8, -6, 1, 8, -6, 1, 8, -6}, [16]int32{100, 5188, 7282, 7285, 13169, 13240, 13245, 19059, 19521, 19531, 25263, 25266, 25274, 29367, 29374, 29377}},
		{"WB saturation", true, 31, [16]int8{10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10}, [16]int32{15857, 15860, 18147, 24185, 24255, 24343, 24348, 27779, 32370, 32380, 32391, 32394, 32402, 32411, 32418, 32421}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			indices := silkLSFIndices{stage1: tt.stage1, stage2: tt.stage2}
			got := reconstructSILKLSF(indices, tt.wideband)
			if got != tt.want {
				t.Fatalf("LSF = %v, want %v", got, tt.want)
			}
			checkSILKLSFSpacing(t, got, tt.wideband)
		})
	}
}

func TestReconstructSILKLSFCodebooks(t *testing.T) {
	// FNV-1a checksums of 2048 independently calculated vectors per band,
	// in coefficient order, low byte first. Covers every stage-1 entry
	// and the full range of stage-2 indices.
	for _, wideband := range []bool{false, true} {
		order, want := 10, uint32(0x0b491fb5)
		if wideband {
			order, want = 16, 0x5f66fa4c
		}
		hash := uint32(2166136261)
		for j := 0; j < 32; j++ {
			for k := 0; k < 64; k++ {
				indices := silkLSFIndices{stage1: j}
				for i := 0; i < order; i++ {
					indices.stage2[i] = int8((j*13+k*17+i*7+i*k*3)%21 - 10)
				}
				lsf := reconstructSILKLSF(indices, wideband)
				checkSILKLSFSpacing(t, lsf, wideband)
				for _, v := range lsf[:order] {
					hash = (hash ^ uint32(v&255)) * 16777619
					hash = (hash ^ uint32(v>>8)) * 16777619
				}
			}
		}
		if hash != want {
			t.Fatalf("WB=%v: checksum = %#x, want %#x", wideband, hash, want)
		}
	}
}

func checkSILKLSFSpacing(t *testing.T, lsf [16]int32, wideband bool) {
	t.Helper()
	delta := silkLSFDeltaNB[:]
	if wideband {
		delta = silkLSFDeltaWB[:]
	}
	order := len(delta) - 1
	previous := int32(0)
	for i, v := range lsf[:order] {
		if v-previous < delta[i] {
			t.Fatalf("WB=%v: invalid spacing at %d: %v", wideband, i, lsf)
		}
		previous = v
	}
	if 32768-previous < delta[order] {
		t.Fatalf("WB=%v: invalid upper boundary: %v", wideband, lsf)
	}
	for _, v := range lsf[order:] {
		if v != 0 {
			t.Fatalf("unused coefficient is not zero: %v", lsf)
		}
	}
}

func FuzzReconstructSILKLSF(f *testing.F) {
	f.Add(false, uint8(6), []byte{0, 20, 13, 6})
	f.Add(true, uint8(25), []byte{20, 0, 10})
	f.Fuzz(func(t *testing.T, wideband bool, stage1 uint8, data []byte) {
		indices := silkLSFIndices{stage1: int(stage1 & 31)}
		for i := 0; i < min(len(data), len(indices.stage2)); i++ {
			indices.stage2[i] = int8(data[i]%21) - 10
		}
		checkSILKLSFSpacing(t, reconstructSILKLSF(indices, wideband), wideband)
	})
}
