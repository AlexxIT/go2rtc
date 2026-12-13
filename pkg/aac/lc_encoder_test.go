package aac

import (
	"math"
	"slices"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/bits"
)

func TestLCMDCT(t *testing.T) {
	for _, n := range []int{128, 1024} {
		tr := lcNewTransform(n)
		src, dst := make([]float32, 2*n), make([]float32, n)
		for i := range src {
			src[i] = float32(math.Sin(float64(i)*.27) + math.Cos(float64(i)*.091))
		}
		tr.forward(dst, src, make([]complex64, n/2))
		for k, v := range dst {
			var want float64
			for i, x := range src {
				want += 2 * float64(x) * math.Cos(math.Pi/float64(n)*(float64(i)+.5+float64(n)/2)*(float64(k)+.5))
			}
			if math.Abs(float64(v)-want) > 0.001 {
				t.Fatalf("N=%d k=%d: %g != %g", n, k, v, want)
			}
		}
	}
}

// Verify time-domain alias cancellation without quantization. Window changes
// are especially important because every frame overlaps its predecessor.
func TestLCAnalysisSynthesis(t *testing.T) {
	e, _ := NewEncoder(48000, 1, 64000)
	d, _ := NewDecoder(e.Config())
	src, prev := make([]int16, AUTime), make([]int16, AUTime)
	out := make([]int16, AUTime)
	for frame, seq := range []int{lcLong, lcStart, lcShort, lcShort, lcStop, lcLong} {
		for k := range src {
			src[k] = int16(12000 * math.Sin(float64(frame*AUTime+k)*.193))
		}
		e.seq = seq
		e.analyze(&e.ch[0], src, 1)
		d.ch[0].spec = e.ch[0].spec
		d.ch[0].info.seq = seq
		d.synth(&d.ch[0], out, 0)
		for k, v := range out {
			if absDiff := math.Abs(float64(int(v) - int(prev[k]))); absDiff > 1 {
				t.Fatalf("frame %d sample %d: %d != %d", frame, k, v, prev[k])
			}
		}
		copy(prev, src)
	}
}

func TestLCEncoder(t *testing.T) {
	for _, hz := range sampleRates[:13] {
		for ch := 1; ch <= 2; ch++ {
			rate := min(64000*ch, int(hz)*4*ch)
			e, err := NewEncoder(hz, ch, rate)
			if err != nil {
				t.Fatal(err)
			}
			d, err := NewDecoder(e.Config())
			if err != nil {
				t.Fatal(err)
			}
			src, prev := make([]int16, AUTime*ch), make([]int16, AUTime*ch)
			var au []byte
			var pcm []int16
			var power, noise float64
			totalBits := 0
			for frame := 0; frame < 12; frame++ {
				for k := 0; k < AUTime; k++ {
					for c := 0; c < ch; c++ {
						src[k*ch+c] = int16(10000 * math.Sin(2*math.Pi*float64(440+220*c)*float64(frame*AUTime+k)/float64(hz)))
					}
				}
				au, err = e.Encode(au[:0], src)
				if err != nil {
					t.Fatal(err)
				}
				totalBits += len(au) * 8
				if int64(totalBits)*int64(hz) > int64(rate)*AUTime*int64(frame+1) {
					t.Fatalf("bitrate %d/%d: %d bytes", hz, ch, len(au))
				}
				pcm, err = d.Decode(pcm[:0], au)
				if err != nil || len(pcm) != len(src) {
					t.Fatalf("%d/%d frame %d: %v", hz, ch, frame, err)
				}
				if frame > 0 {
					for k, v := range pcm {
						x, delta := float64(prev[k]), float64(int(v)-int(prev[k]))
						power += x * x
						noise += delta * delta
					}
				}
				copy(prev, src)
			}
			snr := 10 * math.Log10(power/noise)
			t.Logf("%d Hz/%d ch: %.2f dB", hz, ch, snr)
			if snr < 20 {
				t.Fatalf("low tone SNR: %.2f dB", snr)
			}
			e.Reset()
			a, err := e.Encode(nil, src)
			if err != nil {
				t.Fatal(err)
			}
			e.Reset()
			b, err := e.Encode(nil, src)
			if err != nil || !slices.Equal(a, b) {
				t.Fatal("reset")
			}
			if _, err = e.Encode(nil, src[:len(src)-1]); err == nil {
				t.Fatal("accepted incomplete PCM frame")
			}
		}
	}
}

func TestLCEncoderAllocations(t *testing.T) {
	e, _ := NewEncoder(16000, 1, 32000)
	src := make([]int16, AUTime)
	dst := make([]byte, 0, 768)
	for k := range src {
		src[k] = int16(10000 * math.Sin(float64(k)*.17))
	}
	if n := testing.AllocsPerRun(30, func() {
		var err error
		dst, err = e.Encode(dst[:0], src)
		if err != nil {
			panic(err)
		}
	}); n != 0 {
		t.Fatalf("allocations: %g", n)
	}
}

func BenchmarkLCEncode(b *testing.B) {
	e, _ := NewEncoder(16000, 1, 32000)
	src := make([]int16, AUTime)
	dst := make([]byte, 0, 768)
	for k := range src {
		src[k] = int16(10000*math.Sin(float64(k)*.17) + 3000*math.Sin(float64(k)*.31))
	}
	b.ReportAllocs()
	for b.Loop() {
		var err error
		dst, err = e.Encode(dst[:0], src)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func TestLCEncoderTransient(t *testing.T) {
	e, _ := NewEncoder(16000, 1, 32000)
	d, _ := NewDecoder(e.Config())
	src := make([]int16, AUTime)
	var dst []byte
	var pcm []int16
	for frame, seq := range []int{lcLong, lcStart, lcShort, lcStop, lcLong} {
		clear(src)
		if frame == 1 {
			src[512] = 30000
		}
		var err error
		dst, err = e.Encode(dst[:0], src)
		if err != nil || e.seq != seq {
			t.Fatalf("frame %d: seq=%d, err=%v", frame, e.seq, err)
		}
		pcm, err = d.Decode(pcm[:0], dst)
		if err != nil || d.ch[0].info.seq != seq {
			t.Fatalf("decode frame %d: %v", frame, err)
		}
		if frame == 2 && pcm[512] < 10000 {
			t.Fatalf("transient amplitude: %d", pcm[512])
		}
	}
}

func TestLCEncoderBudget(t *testing.T) {
	// The smallest budget still has to accommodate both channel headers.
	e, _ := NewEncoder(96000, 2, 8000)
	d, _ := NewDecoder(e.Config())
	src := make([]int16, AUTime*2)
	var dst []byte
	var pcm []int16
	var state uint32 = 123
	total := 0
	for frame := 0; frame < 20; frame++ {
		for i := range src {
			state = state*1664525 + 1013904223
			src[i] = int16(state >> 16)
		}
		var err error
		dst, err = e.Encode(dst[:0], src)
		if err != nil {
			t.Fatal(err)
		}
		total += len(dst) * 8
		if total*96000 > 8000*AUTime*(frame+1) {
			t.Fatal("bitrate exceeded")
		}
		pcm, err = d.Decode(pcm[:0], dst)
		if err != nil || len(pcm) != len(src) {
			t.Fatalf("frame %d: %v", frame, err)
		}
	}
}

func TestLCSpectralEncoding(t *testing.T) {
	var c lcEncodeChannel
	for book := 1; book <= 11; book++ {
		radix, shift, dim := lcBookParams(book)
		for symbol := range lcCodebooks[book] {
			v := symbol
			for j := dim - 1; j >= 0; j-- {
				x := v%radix - shift
				v /= radix
				if shift == 0 && j%2 != 0 {
					x = -x
				}
				c.quant[j] = int16(x)
			}
			w := bits.NewWriter(nil)
			n := c.bandBits([]int{0, dim}, 1, 0, book, w)
			if n != c.bandBits([]int{0, dim}, 1, 0, book, nil) || len(w.Bytes()) != (n+7)/8 {
				t.Fatalf("book %d symbol %d: inconsistent bit count", book, symbol)
			}
			var got [4]int16
			if err := lcSpectral(bits.NewReader(w.Bytes()), book, got[:dim]); err != nil || !slices.Equal(got[:dim], c.quant[:dim]) {
				t.Fatalf("book %d symbol %d: %v, %v", book, symbol, got, err)
			}
		}
	}
	// The maximum permitted escape magnitudes must round-trip with both signs.
	for _, pair := range [][2]int16{{16, -16}, {8191, -8191}, {-127, 256}} {
		copy(c.quant[:], pair[:])
		w := bits.NewWriter(nil)
		c.bandBits([]int{0, 2}, 1, 0, 11, w)
		var got [2]int16
		if err := lcSpectral(bits.NewReader(w.Bytes()), 11, got[:]); err != nil || got != pair {
			t.Fatalf("escape %v: %v, %v", pair, got, err)
		}
	}
}

func TestLCEncoderConfig(t *testing.T) {
	for _, p := range [][3]int{{0, 1, 32000}, {12345, 1, 32000}, {16000, 0, 32000}, {16000, 3, 32000}, {16000, 1, 0}, {8000, 1, 48001}} {
		if _, err := NewEncoder(uint32(p[0]), p[1], p[2]); err == nil {
			t.Fatalf("accepted %v", p)
		}
	}
	e, _ := NewEncoder(16000, 1, 32000)
	d, _ := NewDecoder(e.Config())
	src := make([]int16, e.FrameSize())
	prefix := []byte{1, 2, 3}
	b, err := e.Encode(slices.Clone(prefix), src)
	if err != nil || !slices.Equal(b[:3], prefix) {
		t.Fatal("append", err)
	}
	pcm, err := d.Decode(nil, b[3:])
	if err != nil || len(pcm) != AUTime {
		t.Fatal("silence", err)
	}
	for _, v := range pcm {
		if v != 0 {
			t.Fatal("nonzero silence")
		}
	}
}

func FuzzLCEncode(f *testing.F) {
	f.Add([]byte{0, 0, 255, 127}, byte(4), false)
	f.Add([]byte{0, 128, 255, 127, 0, 0}, byte(8), true)
	f.Fuzz(func(t *testing.T, data []byte, rate byte, stereo bool) {
		if len(data) < 2 {
			return
		}
		channels := 1
		if stereo {
			channels = 2
		}
		hz := sampleRates[rate%13]
		e, err := NewEncoder(hz, channels, min(32000*channels, int(hz)*4*channels))
		if err != nil {
			t.Fatal(err)
		}
		d, err := NewDecoder(e.Config())
		if err != nil {
			t.Fatal(err)
		}
		src := make([]int16, AUTime*channels)
		for i := range src {
			j := (i * 2) % (len(data) &^ 1)
			src[i] = int16(uint16(data[j]) | uint16(data[j+1])<<8)
		}
		var au []byte
		var pcm []int16
		for range 3 {
			au, err = e.Encode(au[:0], src)
			if err != nil {
				t.Fatal(err)
			}
			pcm, err = d.Decode(pcm[:0], au)
			if err != nil || len(pcm) != len(src) {
				t.Fatalf("decode: %v", err)
			}
		}
	})
}

func TestLCBookCosts(t *testing.T) {
	tables := lcBookCosts()
	var c lcEncodeChannel
	for book := 1; book <= 11; book += 2 {
		radix, shift, dim := lcBookParams(book)
		for symbol := range lcCodebooks[book] {
			v := symbol
			for j := dim - 1; j >= 0; j-- {
				x := v%radix - shift
				v /= radix
				if book == 11 && x == 16 {
					x = 8191
				}
				if shift == 0 && j%2 != 0 {
					x = -x
				}
				c.quant[j] = int16(x)
			}
			bands := []int{0, dim}
			n, alt := c.bandCost(bands, 1, 0, book, tables[book/2])
			if want := c.bandBits(bands, 1, 0, book, nil); n != want {
				t.Fatalf("book %d symbol %d: %d != %d", book, symbol, n, want)
			}
			if book != 11 {
				if want := c.bandBits(bands, 1, 0, book+1, nil); alt != want {
					t.Fatalf("book %d symbol %d: %d != %d", book+1, symbol, alt, want)
				}
			}
		}
	}
	// Verify that even the largest escape costs cannot carry into the upper half.
	for i := range c.quant {
		c.quant[i] = -8191
	}
	bands := []int{0, AUTime}
	n, _ := c.bandCost(bands, 1, 0, 11, tables[5])
	if want := c.bandBits(bands, 1, 0, 11, nil); n != want {
		t.Fatalf("full frame: %d != %d", n, want)
	}
}

func TestLCBitBudget(t *testing.T) {
	for _, hz := range sampleRates[:13] {
		for _, ch := range []int{1, 2} {
			for _, bitrate := range []int{8000, int(hz) * 6 * ch} {
				e, err := NewEncoder(hz, ch, bitrate)
				if err != nil {
					t.Fatal(err)
				}
				var total int64
				for frame := 1; frame <= 10000; frame++ {
					total += int64(e.nextBudget())
					want := int64(bitrate) * AUTime * int64(frame) / int64(hz) &^ 7
					if total != want {
						t.Fatalf("%d Hz/%d ch/%d bps: frame %d: %d != %d", hz, ch, bitrate, frame, total, want)
					}
				}
			}
		}
	}
}

// A deterministic speech-like signal with voiced harmonics, fricative-like
// noise bursts and pauses. This is a regression test, not a listening test.
func TestLCEncoderSpeechLike(t *testing.T) {
	const rate, bitrate = 16000, 32000
	e, _ := NewEncoder(rate, 1, bitrate)
	d, _ := NewDecoder(e.Config())
	src, prev := make([]int16, AUTime), make([]int16, AUTime)
	var state uint32 = 123
	var au []byte
	var pcm []int16
	var signal, noise float64
	for frame := 0; frame < 32; frame++ {
		for k := range src {
			i := frame*AUTime + k
			x := float64(i) / rate
			state = state*1664525 + 1013904223
			n := float64(int16(state >> 16))
			v := 0.03 * n // background noise
			switch (i / (rate / 8)) % 5 {
			case 0, 1, 2:
				env := math.Sin(math.Pi * float64(i%(rate/8)) / (rate / 8))
				v += env * (6500*math.Sin(2*math.Pi*160*x) + 4000*math.Sin(2*math.Pi*640*x) + 2500*math.Sin(2*math.Pi*1280*x) + 900*math.Sin(2*math.Pi*2560*x))
			case 3:
				v += .09 * n
			}
			src[k] = int16(v)
		}
		var err error
		au, err = e.Encode(au[:0], src)
		if err != nil {
			t.Fatal(err)
		}
		pcm, err = d.Decode(pcm[:0], au)
		if err != nil {
			t.Fatal(err)
		}
		if frame > 0 {
			for i, v := range prev {
				x, delta := float64(v), float64(int(v)-int(pcm[i]))
				signal += x * x
				noise += delta * delta
			}
		}
		copy(prev, src)
	}
	snr := 10 * math.Log10(signal/noise)
	t.Logf("speech-like SNR %.2f dB", snr)
	if snr < 12 {
		t.Fatalf("speech-like SNR %.2f dB", snr)
	}
}

func BenchmarkLCEncodeNoise(b *testing.B) {
	e, _ := NewEncoder(16000, 1, 32000)
	src := make([]int16, AUTime)
	var state uint32 = 123
	for i := range src {
		state = state*1664525 + 1013904223
		src[i] = int16(state >> 16)
	}
	dst := make([]byte, 0, 768)
	b.ReportAllocs()
	for b.Loop() {
		var err error
		dst, err = e.Encode(dst[:0], src)
		if err != nil {
			b.Fatal(err)
		}
	}
}

// A band that quantizes to zero must not emit stale coefficients from an
// earlier iteration. The precomputed peak must select the same codebook as
// inspecting every quantized coefficient, including at the rounding boundary.
func TestLCQuantizePeak(t *testing.T) {
	var c lcEncodeChannel
	bands := []int{0, 4}
	c.base[0] = 100
	c.pow[0], c.pow[1], c.pow[2], c.pow[3] = .499, .5, 1, 2
	c.spec[1] = -1
	c.peak[0] = 2
	for offset := -100; offset <= 155; offset++ {
		c.quantize(bands, 1, offset)
		factor := lcQuantFactors()[100+offset]
		peak := int(min(float32(8191), c.peak[0]*factor+.5))
		if peak == 0 {
			if c.maxSFB != 0 || c.books[0] != 0 || c.cost[0] != 0 {
				t.Fatalf("offset %d: nonzero band", offset)
			}
			continue
		}
		for k := range 4 {
			want := int16(min(float32(8191), c.pow[k]*factor+.5))
			if c.spec[k] < 0 {
				want = -want
			}
			if c.quant[k] != want {
				t.Fatalf("offset %d: coefficient %d: %d != %d", offset, k, c.quant[k], want)
			}
		}
		if book := int(c.books[0]); book == 0 || int(c.cost[0]) != c.bandBits(bands, 1, 0, book, nil) {
			t.Fatalf("offset %d: invalid band cost", offset)
		}
	}
}
