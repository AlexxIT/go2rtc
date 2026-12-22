package aec

import (
	"encoding/binary"
	"math"
	"math/cmplx"
	"os"
	"testing"
)

// testdata: microphone and speaker reference as a Reolink Video Doorbell PoE reports them during
// two-way talk, 16 kHz mono s16le, recorded at a real front door: a tone, then a TTS sentence played
// twice through the doorbell's speaker.

func readPCM(t *testing.T, name string) []int16 {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]int16, len(b)/2/Block*Block)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return out
}

func level(x []int16) float64 {
	var s float64
	for _, v := range x {
		s += float64(v) * float64(v)
	}
	return 10 * math.Log10(s/float64(len(x))+1e-9)
}

func run(t *testing.T, mic, ref []int16) []int16 {
	t.Helper()
	out := make([]int16, len(mic))
	if err := New(0).Process(mic, ref, out); err != nil {
		t.Fatal(err)
	}
	return out
}

func sec(s float64) int { return int(s * 16000) }

func TestFFTRoundTrip(t *testing.T) {
	f := newFFT(8)
	x := []complex128{1, 2, 3, 4, 5, 6, 7, 8}
	y := append([]complex128(nil), x...)
	f.transform(y, false)
	if math.Abs(real(y[0])-36) > 1e-9 {
		t.Fatalf("DC bin = %v, want 36", y[0])
	}
	f.transform(y, true)
	for i := range x {
		if cmplx.Abs(y[i]-x[i]) > 1e-9 {
			t.Fatalf("round trip %d = %v, want %v", i, y[i], x[i])
		}
	}
}

// echoReduction reports, for the segments given, how much quieter the output is than the
// microphone (the output lags by Block samples).
func echoReduction(mic, out []int16, from, to int) float64 {
	return level(mic[from:to]) - level(out[from+Block:to+Block])
}

func TestEchoReduction(t *testing.T) {
	mic, ref := readPCM(t, "testdata/soft-mic.raw"), readPCM(t, "testdata/soft-ref.raw")
	out := run(t, mic, ref)
	// far-end speech only, the second time the sentence plays
	from, to := sec(7.5), sec(10.5)
	reduction := echoReduction(mic, out, from, to)
	t.Logf("echo %.1f dB lower, residual %.1f dB against a room at %.1f dB", reduction,
		level(out[from+Block:to+Block]), level(out[sec(0.2):sec(1.0)]))
	// measured 20.1 dB; a speaker this small distorts, which limits the linear filter to about
	// 10 dB, and coherence suppression does the rest
	if reduction < 19 {
		t.Errorf("echo only %.1f dB lower, want >= 19", reduction)
	}
}

// Speech at the camera during the talk (double talk) must come through. The visitor is the TTS
// sentence played backwards (speech-like, unrelated to the reference) at the level of the echo.
func TestNearEndSpeechSurvives(t *testing.T) {
	mic, ref := readPCM(t, "testdata/soft-mic.raw"), readPCM(t, "testdata/soft-ref.raw")
	from, to := sec(7.5), sec(10.5)
	visitor := make([]int16, len(mic))
	scale := math.Pow(10, (level(mic[from:to])-level(mic[sec(4.5):sec(7.5)]))/20)
	for i := from; i < to; i++ {
		visitor[i] = int16(float64(mic[sec(4.5)+(to-1-i)]) * scale)
	}
	withVisitor := make([]int16, len(mic))
	for i := range mic {
		withVisitor[i] = int16(max(-32768, min(32767, int(mic[i])+int(visitor[i]))))
	}
	outEcho := run(t, mic, ref)
	outBoth := run(t, withVisitor, ref)
	// what the visitor adds to the output, against the visitor itself
	diff := make([]int16, to-from)
	for i := range diff {
		diff[i] = outBoth[from+Block+i] - outEcho[from+Block+i]
	}
	// only the part of the difference that is shaped like the visitor counts: its projection
	var dv, vv float64
	for i := range diff {
		v := float64(visitor[from+i])
		dv += float64(diff[i]) * v
		vv += v * v
	}
	kept := 10 * math.Log10(dv*dv/(vv*vv)+1e-12)
	t.Logf("visitor kept at %.1f dB of its own level (coherent part)", kept)
	// measured -3.8 dB
	if kept < -4.5 {
		t.Errorf("visitor's speech suppressed to %.1f dB, want >= -4.5", kept)
	}
}

func TestSilenceStaysSilence(t *testing.T) {
	mic := make([]int16, 32*Block)
	out := run(t, mic, make([]int16, len(mic)))
	for i, v := range out {
		if v != 0 {
			t.Fatalf("output %d = %d for silent input", i, v)
		}
	}
}

// On a purely linear echo (the reference through a known response, 81 ms delay as on the
// doorbell) the adaptive filter alone must get well past what the real, distorting speaker allows.
func TestLinearFilterConvergesOnLinearEcho(t *testing.T) {
	ref := readPCM(t, "testdata/soft-ref.raw")
	const delay = 1289
	ir := make([]float64, 400)
	for k := range ir {
		ir[k] = 0.22 * math.Exp(-float64(k)/60) * math.Cos(float64(k)*0.7)
	}
	mic := make([]int16, len(ref))
	for i := range ref {
		var s float64
		for k, h := range ir {
			if j := i - delay - k; j >= 0 {
				s += h * float64(ref[j])
			}
		}
		mic[i] = int16(s + 30*math.Sin(float64(i)*1.3))
	}
	c := New(0)
	e := make([]int16, len(mic))
	var d, x, ee [Block]float64
	for off := 0; off < len(mic); off += Block {
		for i := 0; i < Block; i++ {
			d[i], x[i] = float64(mic[off+i]), float64(ref[off+i])
		}
		c.cancel(&d, &x, &ee)
		for i := 0; i < Block; i++ {
			e[off+i] = int16(ee[i])
		}
	}
	// the second time the sentence plays
	from, to := sec(9.5), sec(10.5)
	if got := level(mic[from:to]) - level(e[from:to]); got < 15 {
		t.Fatalf("linear filter on a linear echo: %.1f dB, want >= 15", got)
	}
	c.estimateDelay()
	// the suppressor needs it to within a few milliseconds
	if c.delay < delay-8 || c.delay > delay+8 {
		t.Fatalf("delay read from the filter = %d, want %d", c.delay, delay)
	}
}

func TestFFTMatchesDFT(t *testing.T) {
	const size = 512
	f := newFFT(size)
	x := make([]complex128, size)
	for i := range x {
		x[i] = complex(math.Sin(float64(i)*0.37)+0.3*math.Cos(float64(i)*1.9), 0)
	}
	y := append([]complex128(nil), x...)
	f.transform(y, false)
	for _, k := range []int{0, 1, 17, 255, 256, 400} {
		var want complex128
		for i, v := range x {
			want += v * cmplx.Exp(complex(0, -2*math.Pi*float64(k*i)/size))
		}
		if cmplx.Abs(y[k]-want) > 1e-6 {
			t.Fatalf("bin %d = %v, DFT %v", k, y[k], want)
		}
	}
}

// With no reference (nothing played) the output is the input delayed by one block, unchanged.
func TestZeroReferencePassesInput(t *testing.T) {
	mic := readPCM(t, "testdata/soft-mic.raw")[:sec(3)/Block*Block]
	out := run(t, mic, make([]int16, len(mic)))
	for i := Block; i < len(out); i++ {
		if out[i] != mic[i-Block] {
			t.Fatalf("sample %d = %d, want the input %d samples earlier (%d)", i, out[i], Block, mic[i-Block])
		}
	}
}

// linearEcho is the reference through a short response with an 81 ms delay.
func linearEcho(ref []int16) []float64 {
	const delay = 1289
	var ir [200]float64
	for k := range ir {
		ir[k] = 0.22 * math.Exp(-float64(k)/40) * math.Cos(float64(k)*0.7)
	}
	echo := make([]float64, len(ref))
	for i := range ref {
		for k, h := range ir {
			if j := i - delay - k; j >= 0 {
				echo[i] += h * float64(ref[j])
			}
		}
	}
	return echo
}

// When the echo gets much quieter (the volume turned down, or the speaker muted while the
// reference runs on), the canceller must recover instead of adding echo.
func TestRecoversWhenEchoGetsQuieter(t *testing.T) {
	soft := readPCM(t, "testdata/soft-ref.raw")
	ref := append(append([]int16(nil), soft...), soft...) // the recording twice, 26 s
	half := len(soft)
	echo := linearEcho(ref)
	for _, g := range []float64{0.25, 0} {
		mic := make([]int16, len(ref))
		for i, v := range echo {
			if i >= half {
				v *= g
			}
			mic[i] = int16(v + 30*math.Sin(float64(i)*1.3))
		}
		out := run(t, mic, ref)
		// the second copy's speech, from 3 s after the step
		from, to := half+sec(7.5), half+sec(10.5)
		if got := level(out[from+Block:to+Block]) - level(mic[from:to]); got > 0 {
			t.Errorf("gain step to %.2f: output %.1f dB louder than the microphone, want quieter", g, got)
		}
	}
}

// A talk that starts on speech, without a tone to train on: with the delay hint the first two
// seconds are cleaned already.
func TestColdStartOnSpeech(t *testing.T) {
	mic, ref := readPCM(t, "testdata/soft-mic.raw"), readPCM(t, "testdata/soft-ref.raw")
	start := sec(4.0) / Block * Block // after the tone
	mic, ref = mic[start:], ref[start:]
	for _, hint := range []int{0, 1289} {
		out := make([]int16, len(mic))
		if err := New(hint).Process(mic, ref, out); err != nil {
			t.Fatal(err)
		}
		from, to := sec(0.5), sec(2.5)
		got := level(mic[from:to]) - level(out[from+Block:to+Block])
		t.Logf("cold start, hint %d: first speech %.1f dB lower", hint, got)
		// measured 18.1 dB with the hint, 5.9 dB without
		if want := map[bool]float64{true: 10, false: 3}[hint > 0]; got < want {
			t.Errorf("cold start, hint %d: only %.1f dB in the first seconds, want >= %.0f", hint, got, want)
		}
	}
}

// One second of 16 kHz audio per iteration.
func BenchmarkProcess(b *testing.B) {
	mic := make([]int16, 16000/Block*Block)
	ref := make([]int16, len(mic))
	for i := range mic {
		ref[i] = int16(3000 * math.Sin(float64(i)*0.05))
		mic[i] = ref[i] / 3
	}
	out := make([]int16, len(mic))
	c := New(0)
	b.ReportAllocs()
	for b.Loop() {
		if err := c.Process(mic, ref, out); err != nil {
			b.Fatal(err)
		}
	}
}
