package opus

import (
	"math"
	"testing"
)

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

func TestCELTConcealDecay(t *testing.T) {
	f := celtFrame{lm: 2, start: 17, end: 19, channels: 2}
	var s celtDecoder
	var pcm [960]int16
	for c := range s.energy {
		s.background[c][17] = -2048
		s.background[c][18] = -4096
	}
	// The first missing frame decays faster than subsequent losses, and
	// the background envelope bounds the decay.
	for i, want := range []int32{-1536, -2048, -2560, -3072} {
		clear(pcm[:])
		s.concealNoise(f, pcm[:], pcm[:])
		for c := range s.energy {
			if s.energy[c][17] != max(-2048, want) || s.energy[c][18] != want {
				t.Fatal("wrong spectral energy decay", i, s.energy[c])
			}
		}
		if s.lossDuration != (i+1)*4 {
			t.Fatal("wrong loss duration", s.lossDuration)
		}
	}
	s.lossDuration = 9998
	s.concealNoise(f, pcm[:], pcm[:])
	s.concealNoise(f, pcm[:], pcm[:])
	if s.lossDuration != 10000 {
		t.Fatal("loss duration did not saturate", s.lossDuration)
	}
}

func TestCELTNoisePostfilter(t *testing.T) {
	f := celtFrame{lm: 0, end: 21, channels: 1}
	var s celtPostfilterState
	s.old = celtPitchFilter{pitch: 60, gain: 4, tapset: 0}
	s.current = celtPitchFilter{pitch: 80, gain: 5, tapset: 1}
	for i := range s.history[0] {
		s.history[0][i] = 1000
	}
	before := s
	var pcm [2][960]float32
	var out [120]int16
	s.processNoise(f, &pcm, out[:])
	if out != [120]int16{} || s.old != before.old || s.current != before.current {
		t.Fatal("noise PLC applied or changed pitch filter")
	}
	for i, x := range s.history[0] {
		if i < celtDecodeHistory-120 && x != 1000 || i >= celtDecodeHistory-120 && x != 0 {
			t.Fatal("noise PLC did not shift history", i, x)
		}
	}
}

func TestCELTPitchAntiphase(t *testing.T) {
	// The common waveform cancels exactly, but the per-channel pitch
	// detector must still recognize the periodic excitation.
	const period = 240
	var s celtDecoder
	s.channels, s.end = 2, 21
	for i := range s.filter.history[0] {
		x := float32(3000 * math.Sin(2*math.Pi*float64(i)/period))
		s.filter.history[0][i], s.filter.history[1][i] = x, -x
	}
	s.plcPitch = s.findPLCPitch()
	if s.plcPitch == 0 || s.plcPitch%period > 2 && s.plcPitch%period < period-2 {
		t.Fatal("wrong pitch", s.plcPitch)
	}
	var pcm [1920]int16
	f := celtFrame{lm: 3, end: 21, channels: 2}
	s.concealPitch(f, pcm[:])
	var energy int64
	for i := 0; i < len(pcm); i += 2 {
		if int(pcm[i])+int(pcm[i+1]) != 0 {
			t.Fatal("antiphase channels lost their symmetry")
		}
		energy += int64(pcm[i]) * int64(pcm[i])
	}
	if energy == 0 || s.lossDuration != 8 || s.mdct.tail[0] == [60]float32{} {
		t.Fatal("pitch PLC did not synthesize a continuation")
	}
	for i, v := range s.mdct.tail[0] {
		if v != -s.mdct.tail[1][i] {
			t.Fatal("asymmetric overlap")
		}
	}
}

func TestCELTPitchSilence(t *testing.T) {
	var s celtDecoder
	s.channels = 2
	if s.findPLCPitch() != 0 {
		t.Fatal("silence has no pitch")
	}
}
