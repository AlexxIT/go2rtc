package aac

import (
	"math"
	"slices"
	"testing"
)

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
