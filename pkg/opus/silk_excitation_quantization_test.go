package opus

import (
	"math"
	"math/rand"
	"testing"
)

func TestSILKNearestPulse(t *testing.T) {
	for _, offset := range []int32{1600, 3840} {
		// Check the boundaries, all reconstruction levels and saturation.
		for target := int64(-2200000); target <= 2200000; target += 997 {
			p := silkNearestPulse(target, offset)
			err := target - int64(silkPulseQ14(p, offset))
			for q := int16(-127); q <= 127; q++ {
				diff := target - int64(silkPulseQ14(q, offset))
				if diff*diff < err*err {
					t.Fatalf("target %d offset %d: pulse %d is worse than %d", target, offset, p, q)
				}
			}
		}
	}
}

func TestSILKEstimateGains(t *testing.T) {
	var src [320]int16
	var state silkSynthesis
	for sub, sample := range []int16{0, 10, 100, 1000} {
		for i := sub * 80; i < (sub+1)*80; i++ {
			src[i] = sample
		}
	}
	got := silkTargetGains(estimateSILKResidualRMS(&src, &state, [16]int16{}), 1)
	want := [4]int32{silkGainQ16(0), 10 << 16, 100 << 16, 1000 << 16}
	if got != want {
		t.Fatalf("gains %v, want %v", got, want)
	}
	if got := silkTargetGains(estimateSILKResidualRMS(&src, &state, [16]int16{}), 0.5); got[2] != 200<<16 {
		t.Fatalf("gain scaling: %v", got)
	}

	// The initial residual must include the reconstructed previous frame.
	for i := range src {
		src[i] = 100
	}
	state.output[len(state.output)-1] = 100
	if got := silkTargetGains(estimateSILKResidualRMS(&src, &state, [16]int16{4096}), 1); got != ([4]int32{want[0], want[0], want[0], want[0]}) {
		t.Fatalf("prediction history ignored: %v", got)
	}
}

func TestSILKQuantizeExcitation(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	var state silkSynthesis
	for frame := 0; frame < 80; frame++ {
		var src [320]int16
		for i := range src {
			src[i] = int16(rng.Intn(65536) - 32768)
		}
		lsf := silkLPCToLSF(analyzeSILKLPC(&src))
		indices := quantizeSILKLSF(lsf)
		decoded := reconstructSILKLSF(indices, true)
		lpc := silkLSFToLPC(decoded[:])
		var gains [4]int32
		for i := range gains {
			gains[i] = silkGainQ16(rng.Intn(64))
		}
		seed, offset := uint32(frame%4), frame%2
		before := state
		pulses, pcm := quantizeSILKExcitation(&src, &state, lpc, gains, seed, offset, 0)
		if state != before {
			t.Fatal("quantization modified state")
		}
		var excitation [320]int32
		reconstructSILKExcitation(excitation[:], pulses[:], silkUnvoiced, offset, seed)
		var want [320]int16
		state.synthesize(want[:], excitation[:], 16000, gains, lpc, lpc, silkLTP{}, false)
		if pcm != want {
			t.Fatalf("frame %d: reconstructed PCM differs from synthesis", frame)
		}
	}
}

func TestSILKExcitationPacketRoundTrip(t *testing.T) {
	var decoder Decoder
	var state silkSynthesis
	var prev, previousSample int
	var power, noise float64
	var total int
	for frame := 0; frame < 20; frame++ {
		var src [320]int16
		for i := range src {
			x := float64(frame*320+i) / 16000
			src[i] = int16(8000*math.Sin(2*math.Pi*220*x) + 1800*math.Sin(2*math.Pi*731*x))
		}
		indices := quantizeSILKLSF(silkLPCToLSF(analyzeSILKLPC(&src)))
		lsf := reconstructSILKLSF(indices, true)
		lpc := silkLSFToLPC(lsf[:])
		target := silkTargetGains(estimateSILKResidualRMS(&src, &state, lpc), 0.7)
		symbols, gains, last := quantizeSILKGains(target, prev)
		seed := uint32(frame % 4)
		pulses, predicted := quantizeSILKExcitation(&src, &state, lpc, gains, seed, 0, 0)

		var packet [1276]byte
		packet[0] = 0x48
		e := newRangeEncoder(packet[1:])
		if err := encodeSILKFrame(&e, symbols, indices, int(seed), 0, &pulses); err != nil {
			t.Fatal(err)
		}
		if err := e.finish(); err != nil {
			t.Fatal(err)
		}
		var pcm [320]int16
		n, rate, channels, err := decoder.Decode(pcm[:], packet[:1+e.pos])
		if err != nil || n != 320 || rate != 16000 || channels != 1 {
			t.Fatalf("Decode: %d %d %d %v", n, rate, channels, err)
		}
		// The mono decoder retains one sample for the stereo unmixing delay.
		if int(pcm[0]) != previousSample {
			t.Fatalf("frame %d: wrong inter-frame sample", frame)
		}
		for i, v := range pcm[1:] {
			if v != predicted[i] {
				t.Fatalf("frame %d sample %d: decoded %d != predicted %d", frame, i, v, predicted[i])
			}
		}
		previousSample = int(predicted[319])
		var excitation [320]int32
		reconstructSILKExcitation(excitation[:], pulses[:], silkUnvoiced, 0, seed)
		state.synthesize(predicted[:], excitation[:], 16000, gains, lpc, lpc, silkLTP{}, false)
		prev = last
		total += 1 + e.pos
		for i, v := range predicted {
			x := float64(src[i])
			diff := x - float64(v)
			power += x * x
			noise += diff * diff
		}
	}
	snr := 10 * math.Log10(power/noise)
	t.Logf("synthetic two-tone SNR %.1f dB; average packet %.1f bytes", snr, float64(total)/20)
	if snr < 15 {
		t.Fatalf("unexpected reconstruction error %.1f dB", snr)
	}
}

func BenchmarkSILKQuantizeExcitation(b *testing.B) {
	var src [320]int16
	for i := range src {
		src[i] = int16(i*137 - 16000)
	}
	var state silkSynthesis
	gains := [4]int32{silkGainQ16(35), silkGainQ16(36), silkGainQ16(37), silkGainQ16(34)}
	lpc := [16]int16{2048, -1024, 512}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		quantizeSILKExcitation(&src, &state, lpc, gains, 0, 0, 0)
	}
}

func FuzzSILKQuantizeExcitation(f *testing.F) {
	f.Add([]byte{0, 0, 1, 0, 255, 127}, uint8(0), uint8(1))
	f.Add([]byte{0, 128, 255, 127}, uint8(3), uint8(0))
	f.Fuzz(func(t *testing.T, data []byte, seed, offset uint8) {
		var src [320]int16
		for i := 0; i < min(len(src), len(data)/2); i++ {
			src[i] = int16(uint16(data[2*i]) | uint16(data[2*i+1])<<8)
		}
		var state silkSynthesis
		lpc := [16]int16{2048, -1024, 512}
		_, gains, _ := quantizeSILKGains(silkTargetGains(estimateSILKResidualRMS(&src, &state, lpc), 0.7), 0)
		pulses, pcm := quantizeSILKExcitation(&src, &state, lpc, gains, uint32(seed%4), int(offset%2), 0)
		var excitation [320]int32
		reconstructSILKExcitation(excitation[:], pulses[:], silkUnvoiced, int(offset%2), uint32(seed%4))
		var want [320]int16
		state.synthesize(want[:], excitation[:], 16000, gains, lpc, lpc, silkLTP{}, false)
		if pcm != want {
			t.Fatal("reconstruction differs from synthesis")
		}
	})
}
