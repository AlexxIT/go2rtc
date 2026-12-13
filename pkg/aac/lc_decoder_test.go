package aac

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"slices"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/bits"
)

// Use the shared bit writer to construct raw data blocks.
type lcTestWriter struct{ bits.Writer }

func (w *lcTestWriter) put(v, n int) { w.WriteBits(uint32(v), byte(n)) }
func (w *lcTestWriter) huff(book, symbol int) {
	v := lcCodebooks[book][symbol]
	w.put(int(v&0x7ffff), int(v>>19))
}
func lcTestConfig(rate, channels int) []byte {
	return []byte{byte(TypeAACLC<<3 | rate>>1), byte(rate<<7 | channels<<3)}
}
func (w *lcTestWriter) info(seq, shape, bands int) {
	w.put(0, 1)
	w.put(seq, 2)
	w.put(shape, 1)
	if seq == lcShort {
		w.put(bands, 4)
		w.put(127, 7)
	} else {
		w.put(bands, 6)
		w.put(0, 1)
	}
}

// A single band with one nonzero spectral coefficient per window, or PNS/IS.
func (w *lcTestWriter) channel(seq, shape, book int, common, pulse, tns bool) {
	w.put(160, 8)
	if !common {
		w.info(seq, shape, 1)
	}
	w.put(book, 4)
	n := 5
	windows := 1
	if seq == lcShort {
		n = 3
		windows = 8
	}
	w.put(1, n)
	if book == lcNoise {
		w.put(256, 9)
	} else if book != 0 {
		w.huff(0, 60)
	}
	if pulse {
		w.put(1, 1)
		w.put(0, 2)
		w.put(0, 6)
		w.put(0, 5)
		w.put(3, 4)
	} else {
		w.put(0, 1)
	}
	if tns {
		w.put(1, 1)
		for i := 0; i < windows; i++ {
			if seq == lcShort {
				w.put(1, 1)
				w.put(0, 1)
				w.put(14, 4)
				w.put(1, 3)
			} else {
				w.put(1, 2)
				w.put(0, 1)
				w.put(49, 6)
				w.put(1, 5)
			}
			w.put(0, 1)
			w.put(0, 1)
			w.put(1, 3)
		}
	} else {
		w.put(0, 1)
	}
	w.put(0, 1) // gain control
	if book == 1 {
		for i := 0; i < windows; i++ {
			w.huff(1, 67)
		}
	}
}
func lcTestMono(seq, shape, book int, pulse, tns bool) []byte {
	var w lcTestWriter
	w.put(0, 3)
	w.put(0, 4)
	w.channel(seq, shape, book, false, pulse, tns)
	w.put(7, 3)
	return w.Bytes()
}
func lcTestStereo(seq, shape, left, right, mask int) []byte {
	var w lcTestWriter
	w.put(1, 3)
	w.put(0, 4)
	w.put(1, 1)
	w.info(seq, shape, 1)
	w.put(mask, 2)
	if mask == 1 {
		w.put(1, 1)
	}
	w.channel(seq, shape, left, true, false, false)
	w.channel(seq, shape, right, true, false, false)
	w.put(7, 3)
	return w.Bytes()
}

func TestLCHuffmanTables(t *testing.T) {
	// FNV over the normative words extracted from JAAD revision 157.
	want := []uint32{0x2ec955ed, 0xd2e5c40b, 0x3d46d21b, 0x10634e6d, 0x3fd5ad34, 0x7f3ee8dd, 0x13924804, 0x952e1187, 0x20bb2bab, 0xe27e3b41, 0x2f5e954b, 0xc637df69}
	tables := lcHuffmanTables()
	for book, words := range lcCodebooks {
		hash := uint32(2166136261)
		kraft := 0
		for sym, v := range words {
			hash = (hash ^ v) * 16777619
			kraft += 1 << (19 - (v >> 19))
			var w lcTestWriter
			w.huff(book, sym)
			got, err := tables[book].read(bits.NewReader(w.Bytes()))
			if err != nil || got != sym {
				t.Fatalf("book %d symbol %d: %d %v", book, sym, got, err)
			}
		}
		if hash != want[book] || kraft != 1<<19 {
			t.Fatalf("book %d: hash %x, Kraft %d", book, hash, kraft)
		}
	}
}

func TestLCConfig(t *testing.T) {
	for i := 0; i < 13; i++ {
		for ch := 1; ch <= 2; ch++ {
			d, err := NewDecoder(lcTestConfig(i, ch))
			if err != nil || d.SampleRate() != sampleRates[i] || d.Channels() != ch {
				t.Fatalf("rate %d ch %d: %v", i, ch, err)
			}
		}
	}
	for _, conf := range [][]byte{nil, {0x12}, {0x12, 0x14}, {0x12, 0x12}, {0x12, 0x00}, {0x2a, 0x10}, {0x17, 0x10}, {0x12, 0x10, 0x56, 0xe5, 0x80}} {
		if _, err := NewDecoder(conf); err == nil {
			t.Fatalf("accepted %x", conf)
		}
	}
	// A normal LC ASC with an explicit standard frequency.
	var w lcTestWriter
	w.put(2, 5)
	w.put(15, 4)
	w.put(16000, 24)
	w.put(1, 4)
	w.put(0, 3)
	d, err := NewDecoder(w.Bytes())
	if err != nil || d.SampleRate() != 16000 {
		t.Fatalf("explicit frequency: %v", err)
	}
}

func TestLCIMDCT(t *testing.T) {
	for _, n := range []int{128, 1024} {
		tr := lcNewTransform(n)
		src := make([]float32, n)
		dst := make([]float32, 2*n)
		scratch := make([]complex64, n/2)
		for i := range src {
			src[i] = float32(math.Sin(float64(i)*.27) + math.Cos(float64(i)*.091))
		}
		tr.inverse(dst, src, scratch)
		for i, x := range dst {
			var want float64
			for k, v := range src {
				want += float64(v) * math.Cos(math.Pi/float64(n)*(float64(i)+.5+float64(n)/2)*(float64(k)+.5))
			}
			want /= float64(n)
			if math.Abs(float64(x)-want) > 2e-6 {
				t.Fatalf("N=%d i=%d: %g != %g", n, i, x, want)
			}
		}
	}
}

func TestLCDecoderState(t *testing.T) {
	d, _ := NewDecoder(lcTestConfig(4, 1))
	other, _ := NewDecoder(lcTestConfig(4, 1))
	au := lcTestMono(lcLong, 1, 1, true, true)
	a, err := d.Decode(nil, au)
	if err != nil {
		t.Fatal(err)
	}
	b, err := other.Decode(nil, au)
	if err != nil || !slices.Equal(a, b) {
		t.Fatal("first frame")
	}
	for i := 0; i < len(au); i++ {
		if out, err := d.Decode(a, au[:i]); err == nil || len(out) != len(a) || !slices.Equal(out, a) {
			t.Fatalf("truncated AU %d", i)
		}
	}
	a, err = d.Decode(nil, au)
	if err != nil {
		t.Fatal(err)
	}
	b, err = other.Decode(nil, au)
	if err != nil || !slices.Equal(a, b) {
		t.Fatal("bad input modified history")
	}
	d.Reset()
	other.Reset()
	a, _ = d.Decode(nil, au)
	b, _ = other.Decode(nil, au)
	if !slices.Equal(a, b) {
		t.Fatal("reset")
	}
	if allocs := testing.AllocsPerRun(100, func() {
		var e error
		a, e = d.Decode(a[:0], au)
		if e != nil {
			panic(e)
		}
	}); allocs != 0 {
		t.Fatalf("allocations per frame: %g", allocs)
	}
}

func TestLCPNS(t *testing.T) {
	// PNS is deterministic per decoder, and common M/S noise is correlated.
	a, _ := NewDecoder(lcTestConfig(4, 2))
	b, _ := NewDecoder(lcTestConfig(4, 2))
	au := lcTestStereo(lcLong, 0, lcNoise, lcNoise, 2)
	for i := 0; i < 3; i++ {
		pcm, err := a.Decode(nil, au)
		if err != nil {
			t.Fatal(err)
		}
		ref, err := b.Decode(nil, au)
		if err != nil || !slices.Equal(pcm, ref) {
			t.Fatal("PNS random state shared")
		}
		var energy int64
		for k := 0; k < len(pcm); k += 2 {
			if pcm[k] != pcm[k+1] {
				t.Fatal("uncorrelated common PNS")
			}
			energy += int64(pcm[k]) * int64(pcm[k])
		}
		if energy == 0 {
			t.Fatal("silent PNS")
		}
	}
}

func TestLCUnsupported(t *testing.T) {
	d, _ := NewDecoder(lcTestConfig(4, 1))
	au := lcTestMono(lcLong, 0, 1, false, false)
	// Reuse the valid channel syntax and append a fill with SBR, then END.
	var w lcTestWriter
	w.put(0, 3)
	w.put(0, 4)
	w.channel(lcLong, 0, 1, false, false, false)
	w.put(6, 3)
	w.put(1, 4)
	w.put(13, 4)
	w.put(0, 4)
	w.put(7, 3)
	if _, err := d.Decode(nil, w.Bytes()); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("SBR: %v", err)
	}
	if _, err := d.Decode(nil, append(au, 0)); err == nil {
		t.Fatal("trailing byte")
	}
}

// Reference PCM generated by FFmpeg 7.1.5 from the synthetic AUs below.
// Keep the unit tests independent of external executables.
func lcTestReference(t *testing.T, name string) []int16 {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]int16, len(b)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return out
}

func lcTestSNR(t *testing.T, got, want []int16, limit float64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("samples %d != %d", len(got), len(want))
	}
	var signal, noise float64
	for i, v := range want {
		x, e := float64(v), float64(v)-float64(got[i])
		signal += x * x
		noise += e * e
	}
	if signal == 0 {
		t.Fatal("silent reference")
	}
	snr := 10 * math.Log10(signal/noise)
	t.Logf("SNR %.2f dB", snr)
	if snr < limit {
		t.Fatalf("SNR %.2f < %.2f dB", snr, limit)
	}
}

func TestLCSpectralTools(t *testing.T) {
	t.Run("pulse/TNS/window transitions", func(t *testing.T) {
		d, err := NewDecoder(lcTestConfig(4, 1))
		if err != nil {
			t.Fatal(err)
		}
		var pcm []int16
		for i, seq := range []int{lcLong, lcStart, lcShort, lcShort, lcStop, lcLong} {
			pcm, err = d.Decode(pcm, lcTestMono(seq, i%2, 1, seq != lcShort, true))
			if err != nil {
				t.Fatal(err)
			}
		}
		lcTestSNR(t, pcm, lcTestReference(t, "lc_windows.s16le"), 70)
	})
	t.Run("MS/intensity", func(t *testing.T) {
		d, err := NewDecoder(lcTestConfig(4, 2))
		if err != nil {
			t.Fatal(err)
		}
		var pcm []int16
		for _, books := range [][3]int{{1, 1, 2}, {1, lcIntensity, 0}, {1, lcIntensity2, 0}, {1, lcIntensity, 2}, {1, lcIntensity2, 2}} {
			pcm, err = d.Decode(pcm, lcTestStereo(lcLong, 0, books[0], books[1], books[2]))
			if err != nil {
				t.Fatal(err)
			}
		}
		lcTestSNR(t, pcm, lcTestReference(t, "lc_stereo.s16le"), 70)
	})
	t.Run("PNS energy", func(t *testing.T) {
		d, err := NewDecoder(lcTestConfig(4, 1))
		if err != nil {
			t.Fatal(err)
		}
		au := lcTestMono(lcLong, 0, lcNoise, false, false)
		var pcm []int16
		var energy float64
		for range 32 {
			pcm, err = d.Decode(pcm[:0], au)
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range pcm {
				energy += float64(v) * float64(v)
			}
		}
		// PNS is stochastic; compare RMS rather than individual samples.
		const referenceEnergy = 534002849
		if ratio := math.Sqrt(energy / referenceEnergy); math.IsNaN(ratio) || math.Abs(ratio-1) > 0.1 {
			t.Fatalf("PNS RMS ratio %g", ratio)
		}
	})
}

func FuzzLCDecode(f *testing.F) {
	f.Add(lcTestConfig(4, 1), lcTestMono(lcLong, 0, 1, true, true))
	f.Add(lcTestConfig(4, 2), lcTestStereo(lcShort, 1, lcNoise, lcNoise, 2))
	f.Add([]byte{}, []byte{})
	f.Fuzz(func(t *testing.T, conf, au []byte) {
		d, err := NewDecoder(conf)
		if err != nil {
			return
		}
		var pcm []int16
		for i := 0; i < 2; i++ {
			pcm, err = d.Decode(pcm[:0], au)
			if err == nil && len(pcm) != 1024*d.channels {
				t.Fatal("wrong frame size")
			}
		}
	})
}

func BenchmarkLCDecode(b *testing.B) {
	d, _ := NewDecoder(lcTestConfig(4, 2))
	au := lcTestStereo(lcLong, 0, 1, 1, 2)
	pcm := make([]int16, 0, 2048)
	b.ReportAllocs()
	for b.Loop() {
		var err error
		pcm, err = d.Decode(pcm[:0], au)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func TestLCPCM(t *testing.T) {
	// Check half-way values and their immediate float32 neighbors, including
	// clipping limits. The previous conversion used float64 math.Round.
	for i := -32770; i <= 32770; i++ {
		v := float32(i) + .5
		for _, x := range []float32{v, math.Nextafter32(v, float32(math.Inf(-1))), math.Nextafter32(v, float32(math.Inf(1)))} {
			want := int16(math.Round(float64(max(-32768, min(32767, x)))))
			if got := lcPCM(x); got != want {
				t.Fatalf("%g: %d != %d", x, got, want)
			}
		}
	}
	if lcPCM(float32(math.NaN())) != 0 || lcPCM(float32(math.Inf(1))) != 32767 || lcPCM(float32(math.Inf(-1))) != -32768 {
		t.Fatal("non-finite sample")
	}
}

// Exercise the largest long-window band count and all eight independent
// short-window groups. The compact band and TNS buffers must fit both layouts.
func TestLCBandStorage(t *testing.T) {
	for _, tc := range []struct{ rate, seq, groups, bands int }{
		{5, lcLong, 1, 51}, {11, lcShort, 8, 15},
	} {
		var w lcTestWriter
		w.put(1, 3) // CPE
		w.put(0, 4)
		w.put(1, 1) // common window
		w.put(0, 1)
		w.put(tc.seq, 2)
		w.put(0, 1)
		sectionBits := 5
		if tc.seq == lcShort {
			w.put(tc.bands, 4)
			w.put(0, 7) // eight independent groups
			sectionBits = 3
		} else {
			w.put(tc.bands, 6)
			w.put(0, 1)
		}
		w.put(2, 2) // all M/S bits set
		for range 2 {
			w.put(160, 8)
			for range tc.groups {
				w.put(0, 4) // ZERO_HCB
				count, escape := tc.bands-1, (1<<sectionBits)-1
				for count >= escape {
					w.put(escape, sectionBits)
					count -= escape
				}
				w.put(count, sectionBits)
				w.put(lcNoise, 4)
				w.put(1, sectionBits)
			}
			w.put(256, 9) // first noise scalefactor
			for g := 1; g < tc.groups; g++ {
				w.huff(0, 60)
			}
			w.put(0, 1) // no pulse
			w.put(1, 1) // TNS
			for range tc.groups {
				n, nBits, lBits, oBits := 3, 2, 6, 5
				if tc.seq == lcShort {
					n, nBits, lBits, oBits = 1, 1, 4, 3
				}
				w.put(n, nBits)
				w.put(0, 1) // coefficient resolution
				for range n {
					w.put(1, lBits)
					w.put(1, oBits)
					w.put(0, 1) // direction
					w.put(0, 1) // compression
					w.put(1, 3)
				}
			}
			w.put(0, 1) // no gain control
		}
		w.put(7, 3)
		d, err := NewDecoder(lcTestConfig(tc.rate, 2))
		if err != nil {
			t.Fatal(err)
		}
		pcm, err := d.Decode(nil, w.Bytes())
		if err != nil || len(pcm) != AUTime*2 {
			t.Fatalf("seq %d: %v", tc.seq, err)
		}
		var nonzero bool
		for k := 0; k < len(pcm); k += 2 {
			if pcm[k] != pcm[k+1] {
				t.Fatalf("seq %d: uncorrelated noise", tc.seq)
			}
			nonzero = nonzero || pcm[k] != 0
		}
		if !nonzero {
			t.Fatalf("seq %d: silent noise", tc.seq)
		}
	}
}
