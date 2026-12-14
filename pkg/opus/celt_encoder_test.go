package opus

import (
	"bytes"
	"math"
	"math/rand"
	"testing"
)

func TestCELTFrameEncoder(t *testing.T) {
	r := rand.New(rand.NewSource(48))
	for config := byte(16); config < 32; config++ {
		for _, stereo := range []byte{0, 4} {
			toc := config<<3 | stereo
			f, _ := celtFrameFromTOC(toc)
			for _, size := range []int{3, 8, 16, 40, 80, 160, 400, 1276} {
				var e celtFrameEncoder
				var d Decoder
				pcm, got := make([]int16, f.samples()*f.channels), make([]int16, f.samples()*f.channels)
				packet := make([]byte, size)
				for frame := 0; frame < 6; frame++ {
					for i := range pcm {
						pcm[i] = int16(r.Intn(24001) - 12000)
					}
					if frame >= 4 {
						clear(pcm)
					}
					if err := e.encode(packet, toc, pcm, frame&1 != 0); err != nil {
						t.Fatalf("TOC %x size %d frame %d: %v", toc, size, frame, err)
					}
					n, rate, ch, err := d.Decode(got, packet)
					if err != nil || n != len(got) || rate != 48000 || ch != f.channels {
						t.Fatalf("TOC %x size %d frame %d: %d %d %d %v", toc, size, frame, n, rate, ch, err)
					}
					if d.finalRange != e.seed || d.celt.energy != e.energy {
						t.Fatalf("TOC %x size %d frame %d: encoder and decoder history differ (range %x != %x)", toc, size, frame, e.seed, d.finalRange)
					}
				}
			}
		}
	}
}

func TestCELTFrameEncoderErrors(t *testing.T) {
	var e celtFrameEncoder
	var pcm [960]int16
	var packet [80]byte
	if err := e.encode(packet[:], 0xf8, pcm[:], false); err != nil {
		t.Fatal(err)
	}
	before, want := e, packet
	for _, tc := range []struct {
		toc  byte
		pcm  []int16
		size int
	}{
		{0x48, pcm[:], 80}, // SILK
		{0x78, pcm[:], 80}, // Hybrid
		{0xf9, pcm[:], 80}, // multiple frames
		{0xf8, pcm[:959], 80},
		{0xf8, pcm[:], 2},
		{0xf4, pcm[:], 80}, // stereo instead of mono
	} {
		if err := e.encode(packet[:tc.size], tc.toc, tc.pcm, false); err == nil || e != before || !bytes.Equal(packet[:], want[:]) {
			t.Fatalf("invalid TOC %x changed state or output: %v", tc.toc, err)
		}
	}
}

func BenchmarkCELTFrameEncoder(b *testing.B) {
	var e celtFrameEncoder
	var pcm [1920]int16
	for i := range pcm {
		pcm[i] = int16(12000 * math.Sin(float64(i)*.018))
	}
	var packet [160]byte
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := e.encode(packet[:], 0xfc, pcm[:], false); err != nil {
			b.Fatal(err)
		}
	}
}

func TestCELTFrameEncoderVariableFrames(t *testing.T) {
	var e celtFrameEncoder
	var d Decoder
	var pcm, got [960]int16
	var packet [80]byte
	for i, toc := range []byte{0xf8, 0xe0, 0xd8, 0xf0, 0xe8, 0xf8, 0xf8, 0xf8} {
		f, _ := celtFrameFromTOC(toc)
		for j := 0; j < f.samples(); j++ {
			pcm[j] = int16(8000 * math.Sin(float64(i*960+j)*.023))
		}
		if i >= 5 {
			clear(pcm[:])
		}
		if err := e.encode(packet[:], toc, pcm[:f.samples()], i%2 != 0); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := d.Decode(got[:], packet[:]); err != nil || d.finalRange != e.seed || d.celt.energy != e.energy {
			t.Fatalf("frame %d: %v", i, err)
		}
		if i >= 6 {
			r := newRangeDecoder(packet[1:])
			if !decodeCELTHeader(&r, f).silence {
				t.Fatal("zero PCM and overlap should produce silence")
			}
		}
	}
}

func FuzzCELTFrameEncoder(f *testing.F) {
	f.Add(byte(0xf8), uint16(60), false, []byte{1, 2, 3, 4})
	f.Add(byte(0xfc), uint16(120), true, []byte{0xff, 0x7f, 0, 0x80})
	f.Fuzz(func(t *testing.T, toc byte, size uint16, transient bool, data []byte) {
		toc = toc&0x7c | 0x80
		frame, _ := celtFrameFromTOC(toc)
		var src, dst [1920]int16
		for i := 0; i < min(len(data)/2, frame.samples()*frame.channels); i++ {
			src[i] = int16(uint16(data[2*i]) | uint16(data[2*i+1])<<8)
		}
		var e celtFrameEncoder
		e.analysis.pitch.enabled = true
		var d Decoder
		var buf [403]byte
		packet := buf[:int(size)%401+3]
		for i := 0; i < 2; i++ {
			if err := e.encode(packet, toc, src[:frame.samples()*frame.channels], transient); err != nil {
				t.Fatal(err)
			}
			if _, _, _, err := d.Decode(dst[:], packet); err != nil || d.finalRange != e.seed || d.celt.energy != e.energy {
				t.Fatalf("frame %d: %v", i, err)
			}
			clear(src[:])
		}
	})
}
