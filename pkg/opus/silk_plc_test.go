package opus

import (
	"slices"
	"testing"
)

func TestSILKExcitationPLC(t *testing.T) {
	for _, rate := range []int{8000, 12000, 16000} {
		for _, subframes := range []int{2, 4} {
			for _, signal := range []int{silkUnvoiced, silkVoiced} {
				var s silkChannel
				s.valid, s.signal = true, signal
				n := rate / 200 * subframes
				var pcm [320]int16
				var exc [320]int32
				for i := range exc[:n] {
					exc[i] = int32(i%13-6) << 14
				}
				gain := int32(32 << 16)
				gains := [4]int32{gain, gain, gain, gain}
				a := [16]int16{1024}
				var ltp silkLTP
				if signal == silkVoiced {
					ltp.scale = 15565
					for i := range ltp.lags[:subframes] {
						ltp.lags[i] = rate / 100
						ltp.coeffs[i][2] = 100
					}
				}
				s.synthesis.synthesize(pcm[:n], exc[:n], rate, gains, a, a, ltp, false)
				s.plc.decoded(pcm[:n], exc[:n], rate, signal, gains, a, ltp)
				before := s
				var concealed [320]int16
				s.concealFEC(concealed[:n], rate)
				if s.plc.lost != 1 || s.plc.energy == 0 || s.plc.random >= before.plc.random || s.plc.pitch < before.plc.pitch || s.synthesis == before.synthesis {
					t.Fatalf("%d Hz, %d subframes, signal %d: prediction history not advanced", rate, subframes, signal)
				}
				// Cloned histories generate exactly the same lost frame.
				before.concealFEC(pcm[:n], rate)
				if s != before || !slices.Equal(pcm[:n], concealed[:n]) {
					t.Fatal("non-deterministic concealment")
				}
				// Consecutive losses attenuate the excitation and pitch.
				for i := 0; i < 10; i++ {
					s.concealFEC(pcm[:n], rate)
				}
				if s.plc.lost != 11 || s.plc.random >= before.plc.random || signal == silkVoiced && s.plc.harmonic >= before.plc.harmonic {
					t.Fatal("loss attenuation did not advance")
				}
				s.plc.decoded(pcm[:n], exc[:n], rate, signal, gains, a, ltp)
				if s.plc.lost != 0 || s.plc.lpc != a {
					t.Fatal("good frame did not reset loss state")
				}
			}
		}
	}
}
