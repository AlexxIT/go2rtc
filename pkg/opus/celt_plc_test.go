package opus

import "testing"

func TestCELTRecoverEnergy(t *testing.T) {
	// Use whole log2 units so the prediction can be checked exactly.
	// The mono PLC updates only the first channel; the second retains
	// the energy before loss, which must be merged before extrapolation.
	for _, tc := range []struct {
		name                  string
		energy, other, p1, p2 int32
		want                  int32
	}{
		{"falling", -5, -4, -2, 0, -8},
		{"rising", 2, 3, 0, -2, -2},
		{"floor", -25, -24, -2, 0, -20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := celtFrame{lm: 2, start: 17, end: 21, channels: 1}
			s := celtDecoder{lossDuration: 4}
			s.energy[0][17], s.energy[1][17] = tc.energy<<10, tc.other<<10
			s.prev1[0][17], s.prev2[0][17] = tc.p1<<10, tc.p2<<10
			s.energy[0][16] = 123
			before1, before2 := s.prev1, s.prev2
			s.recoverEnergy(f)
			if s.energy[0][17] != tc.want<<10 || s.energy[1][17] != s.energy[0][17] {
				t.Fatalf("energy = %v, want %d", s.energy[0][17], tc.want<<10)
			}
			if s.prev1 != before1 || s.prev2 != before2 || s.energy[0][16] != 123 {
				t.Fatal("energy recovery modified unrelated history")
			}
		})
	}
}
