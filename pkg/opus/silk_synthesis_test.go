package opus

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"testing"
)

func TestSILKSynthesisLPC(t *testing.T) {
	var s silkSynthesis
	var excitation [80]int32
	var dst [80]int16
	var a [16]int16
	a[0] = 2048 // previous sample / 2
	gains := [4]int32{65536, 2 * 65536}

	// The clipped sample must not replace the LPC prediction history.
	excitation[39] = 40000 << 14
	s.synthesize(dst[:], excitation[:], 8000, gains, a, a, silkLTP{}, false)
	for i, want := range map[int]int16{38: 0, 39: 32767, 40: 20000, 41: 10000, 42: 5000} {
		if dst[i] != want {
			t.Errorf("sample %d: %d != %d", i, dst[i], want)
		}
	}

	// Preserve a nonzero sample across calls, even when gain changes.
	excitation = [80]int32{}
	excitation[79] = 1000 << 14
	s.synthesize(dst[:], excitation[:], 8000, gains, a, a, silkLTP{}, false)
	excitation = [80]int32{}
	s.synthesize(dst[:], excitation[:], 8000, gains, a, a, silkLTP{}, false)
	if dst[0] != 1000 || dst[1] != 500 {
		t.Fatalf("LPC history: %v", dst[:2])
	}
}

func TestSILKSynthesisSaturation(t *testing.T) {
	// LPC uses saturating Q14 arithmetic, not the int16 PCM limits.
	var a [16]int16
	a[0] = 4096
	gains := [4]int32{65536, 65536}
	for _, v := range []int32{math.MaxInt32, math.MinInt32} {
		var s silkSynthesis
		var dst [80]int16
		var excitation [80]int32
		excitation[78], excitation[79] = v, v
		s.synthesize(dst[:], excitation[:], 8000, gains, a, a, silkLTP{}, false)
		want := int16(32767)
		if v < 0 {
			want = -32768
		}
		if dst[79] != want || s.lpc[15] != v {
			t.Fatalf("saturation: PCM %d, LPC %d; want %d, %d", dst[79], s.lpc[15], want, v)
		}
	}
}

func TestSILKSynthesisLTP(t *testing.T) {
	var s silkSynthesis
	var excitation [80]int32
	var dst [80]int16
	var a [16]int16
	gains := [4]int32{65536, 65536}

	// Put a pulse one pitch period before the start of the next frame.
	excitation[64] = 1000 << 14
	s.synthesize(dst[:], excitation[:], 8000, gains, a, a, silkLTP{}, false)
	excitation = [80]int32{}
	ltp := silkLTP{lags: [4]int{16, 16}, scale: 8192}
	ltp.coeffs[0][2], ltp.coeffs[1][2] = 64, 64
	s.synthesize(dst[:], excitation[:], 8000, gains, a, a, ltp, false)
	for i, want := range map[int]int16{0: 250, 1: 0, 16: 125, 32: 63, 48: 31} {
		if dst[i] != want {
			t.Errorf("sample %d: %d != %d", i, dst[i], want)
		}
	}
}

func TestSILKSynthesisInterpolation(t *testing.T) {
	var excitation [160]int32
	var dst [160]int16
	var a [16]int16
	gains := [4]int32{65536, 65536, 65536, 65536}
	ltp := silkLTP{lags: [4]int{16, 16, 16, 16}, scale: 8192}
	ltp.coeffs[2][2] = 64
	excitation[64] = 40000 << 14

	// The second half rewhitens clipped output when LPC interpolation
	// was used, without applying the initial LTP scale a second time.
	var s silkSynthesis
	s.synthesize(dst[:], excitation[:], 8000, gains, a, a, ltp, true)
	if dst[80] != 16384 {
		t.Fatalf("interpolated LTP: %d", dst[80])
	}
	s = silkSynthesis{}
	s.synthesize(dst[:], excitation[:], 8000, gains, a, a, ltp, false)
	if dst[80] != 20000 {
		t.Fatalf("non-interpolated LTP: %d", dst[80])
	}
}

// Synthetic tones encoded by libopus 1.5.2 (mono, SILK-only, 18 kbit/s,
// no FEC or DTX). Each sequence uses a fresh encoder and decoder. PCM is
// the public decoder's signed 16-bit little-endian output at the SILK rate.
// That output includes stereo-unmixing/resampler delay; synthesis does not.
// Test consecutive frames, rather than resetting prediction history for each.
func TestSILKSynthesisLibopus(t *testing.T) {
	var vectors []struct {
		Rate    int
		MS      int
		Delay   int
		Packets []string
		PCM     []byte // JSON base64
	}
	b, err := os.ReadFile("testdata/silk_synthesis.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(b, &vectors); err != nil {
		t.Fatal(err)
	}
	for _, v := range vectors {
		t.Run(fmt.Sprintf("%d/%dms", v.Rate, v.MS), func(t *testing.T) {
			var s silkSynthesis
			var previous [16]int32
			var prevLSF []int32
			var gainIndex int
			var got []int16
			order := 10
			if v.Rate == 16000 {
				order = 16
			}
			for _, str := range v.Packets {
				p, err := hex.DecodeString(str)
				if err != nil {
					t.Fatal(err)
				}
				d := newRangeDecoder(p[1:])
				h := decodeSILKHeader(&d, 1, 1)
				if h.lbrr[0] != 0 {
					t.Fatal("unexpected LBRR")
				}
				signal, offset := decodeSILKFrameType(&d, h.vad[0] != 0)
				subframes := v.MS / 5
				gains, next := decodeSILKGains(&d, signal, subframes, false, gainIndex)
				gainIndex = next
				indices := decodeSILKLSF(&d, signal, order == 16, subframes)
				lsf := reconstructSILKLSF(indices, order == 16)
				a, b := silkFrameLPC(lsf[:order], prevLSF, indices.interp)
				var ltp silkLTP
				if signal == silkVoiced {
					ltp, _ = decodeSILKLTP(&d, v.Rate, subframes, false, true, 0)
				}
				var excitation [320]int32
				var dst [320]int16
				n := v.Rate * v.MS / 1000
				decodeSILKExcitation(&d, excitation[:n], signal, offset)
				s.synthesize(dst[:n], excitation[:n], v.Rate, gains, a, b, ltp, prevLSF != nil && indices.interp < 4)
				previous = lsf
				prevLSF = previous[:order]
				got = append(got, dst[:n]...)
			}

			if len(got)*2 != len(v.PCM) || len(got) <= v.Delay {
				t.Fatal("invalid vector length")
			}
			var noise, power float64
			for i, sample := range got[:len(got)-v.Delay] {
				ref := float64(int16(binary.LittleEndian.Uint16(v.PCM[2*(i+v.Delay):])))
				diff := float64(sample) - ref
				noise += diff * diff
				power += ref * ref
			}
			// Reconstruction is not bit-exact (RFC 6716, section 4.2.7.9).
			// Require at least 30 dB signal-to-error ratio for each sequence.
			snr := 10 * math.Log10(power/noise)
			t.Logf("signal-to-error ratio: %.1f dB", snr)
			if !(snr >= 30) {
				t.Fatalf("signal-to-error ratio too low: %.1f dB", snr)
			}
		})
	}
}

func BenchmarkSILKSynthesis(b *testing.B) {
	var s silkSynthesis
	var dst [320]int16
	var excitation [320]int32
	for i := range excitation {
		excitation[i] = int32(i%7-3) << 14
	}
	gains := [4]int32{1 << 20, 1 << 21, 1 << 20, 1 << 19}
	lsf := reconstructSILKLSF(silkLSFIndices{stage1: 10}, true)
	a := silkLSFToLPC(lsf[:])
	ltp := silkLTP{lags: [4]int{288, 288, 288, 288}, scale: 15565}
	for i := range ltp.coeffs {
		ltp.coeffs[i] = [5]int8{4, 6, 24, 7, 5}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.synthesize(dst[:], excitation[:], 16000, gains, a, a, ltp, false)
	}
}

func FuzzSILKSynthesis(f *testing.F) {
	f.Add([]byte{0, 0, 0, 0}, uint8(0))
	f.Add([]byte{255, 255, 255, 255}, uint8(5))
	f.Add([]byte{0x82, 0x89, 0x36, 0xde, 0x9c, 0xe6, 0x59}, uint8(4))
	f.Fuzz(func(t *testing.T, data []byte, config uint8) {
		if len(data) > 1275 {
			return
		}
		rate := 8000 + 4000*int(config%3)
		subframes := 2 + 2*int(config/3%2)
		order := 10
		if rate == 16000 {
			order = 16
		}
		var s silkSynthesis
		var previous [16]int32
		var prevLSF []int32
		var gainIndex int
		for i := 0; i < 2; i++ {
			d := newRangeDecoder(data)
			signal, offset := decodeSILKFrameType(&d, i != 0)
			gains, next := decodeSILKGains(&d, signal, subframes, false, gainIndex)
			gainIndex = next
			indices := decodeSILKLSF(&d, signal, order == 16, subframes)
			lsf := reconstructSILKLSF(indices, order == 16)
			a, b := silkFrameLPC(lsf[:order], prevLSF, indices.interp)
			var ltp silkLTP
			if signal == silkVoiced {
				ltp, _ = decodeSILKLTP(&d, rate, subframes, false, true, 0)
			}
			var excitation [320]int32
			var dst [320]int16
			n := rate / 200 * subframes
			decodeSILKExcitation(&d, excitation[:n], signal, offset)
			s.synthesize(dst[:n], excitation[:n], rate, gains, a, b, ltp, prevLSF != nil && indices.interp < 4)
			previous = lsf
			prevLSF = previous[:order]
		}
	})
}
