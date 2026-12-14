package opus

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"testing"
)

func celtDecoderTestPackets(t testing.TB) [][]byte {
	t.Helper()
	data, err := os.ReadFile("testdata/celt_spectrum.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct{ Packet string }
	if err = json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	var packets [][]byte
	for _, v := range vectors {
		p, err := hex.DecodeString(v.Packet)
		if err != nil {
			t.Fatal(err)
		}
		packets = append(packets, p)
	}
	return packets
}

func TestDecoderCELTFraming(t *testing.T) {
	for _, packet := range celtDecoderTestPackets(t) {
		frame := packet[1:]
		f, _ := celtFrameFromTOC(packet[0])
		samples := f.samples() * f.channels
		count := 5760 / f.samples()
		var ref Decoder
		var want [11520]int16
		for i := 0; i < count; i++ {
			if n, rate, ch, err := ref.Decode(want[i*samples:], packet); err != nil || n != samples || rate != 48000 || ch != f.channels {
				t.Fatalf("TOC %02x: %d %d %d %v", packet[0], n, rate, ch, err)
			}
		}
		var size []byte
		if len(frame) < 252 {
			size = []byte{byte(len(frame))}
		} else {
			lo := 252 + len(frame)%4
			size = []byte{byte(lo), byte((len(frame) - lo) / 4)}
		}
		toc := packet[0] &^ 3
		for _, test := range []struct {
			prefix         []byte
			count, padding int
		}{
			{[]byte{toc | 1}, 2, 0},
			{append([]byte{toc | 2}, size...), 2, 0},
			{[]byte{toc | 3, byte(count)}, count, 0},
			{append([]byte{toc | 3, 0x82}, size...), 2, 0},
			{[]byte{toc | 3, 0x42, 3}, 2, 3},
		} {
			p := slices.Clone(test.prefix)
			for i := 0; i < test.count; i++ {
				p = append(p, frame...)
			}
			p = append(p, make([]byte, test.padding)...)
			var d Decoder
			var got [11521]int16
			got[test.count*samples] = 123
			n, rate, ch, err := d.Decode(got[:], p)
			if err != nil || n != test.count*samples || rate != 48000 || ch != f.channels || !slices.Equal(got[:n], want[:n]) || got[n] != 123 {
				t.Fatalf("TOC %02x prefix %x: %d %d %d %v", toc, test.prefix, n, rate, ch, err)
			}
			if test.count == count && d != ref {
				t.Fatal("history differs after 120 ms packet")
			}
		}
	}
}

func TestDecoderCELTErrorsAndReset(t *testing.T) {
	var packet []byte
	for _, p := range celtDecoderTestPackets(t) {
		if p[0] == 0xf8 && len(p) > 10 {
			packet = p
			break
		}
	}
	if packet == nil {
		t.Fatal("missing test packet")
	}
	var d Decoder
	var dst [11520]int16
	if _, _, _, err := d.Decode(dst[:], packet); err != nil {
		t.Fatal(err)
	}
	before, pcm := d, dst
	stereo := slices.Clone(packet)
	stereo[0] |= 4
	for _, test := range []struct {
		packet []byte
		short  bool
	}{
		{decoderTestPacket(t), false},
		{stereo, false},
		{[]byte{0xf8}, false},
		{[]byte{0xf8, 255}, false},
		{packet, true},
	} {
		buf := dst[:]
		if test.short {
			buf = buf[:0]
		}
		n, rate, ch, err := d.Decode(buf, test.packet)
		if err == nil || n != 0 || rate != 0 || ch != 0 || d != before || dst != pcm {
			t.Fatalf("non-atomic error: %d %d %d %v", n, rate, ch, err)
		}
		if test.short && !errors.Is(err, io.ErrShortBuffer) {
			t.Fatal(err)
		}
	}
	// This well-framed but corrupt payload fails entropy decoding.
	bad, err := hex.DecodeString("760e170fdc5d8ec8519af8b0aad2eb5fae2972c603ed35ff8e46644803fc042ff8044540280766e35d8aaddcaa81e7c0c7eba28674f710492924c61743da4d241e12b0c51991")
	if err != nil {
		t.Fatal(err)
	}
	// Use VBR framing to append the damaged frame after a valid one.
	size := len(packet) - 1
	p := []byte{packet[0] | 2}
	if size < 252 {
		p = append(p, byte(size))
	} else {
		lo := 252 + size%4
		p = append(p, byte(lo), byte((size-lo)/4))
	}
	p = append(p, packet[1:]...)
	p = append(p, bad...)
	if n, rate, ch, err := d.Decode(dst[:], p); err == nil || n != 0 || rate != 0 || ch != 0 || d != before || dst != pcm {
		t.Fatalf("damaged second frame: %d %d %d %v", n, rate, ch, err)
	}

	d.Reset()
	if d != (Decoder{}) {
		t.Fatal("reset did not clear CELT history")
	}
	if _, _, _, err := d.Decode(dst[:], decoderTestPacket(t)); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := d.Decode(dst[:], packet); err == nil {
		t.Fatal("mode transition accepted")
	}
	d.Reset()
	if _, _, _, err := d.Decode(dst[:], packet); err != nil {
		t.Fatal(err)
	}
	if d != before || dst != pcm {
		t.Fatal("reset changed first frame")
	}
}

func BenchmarkDecoderCELT(b *testing.B) {
	for _, packet := range celtDecoderTestPackets(b) {
		if packet[0] != 0xfc || len(packet) < 120 {
			continue
		}
		var d Decoder
		var dst [1920]int16
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, _, _, err := d.Decode(dst[:], packet); err != nil {
				b.Fatal(err)
			}
		}
		return
	}
	b.Fatal("missing CELT stereo packet")
}
