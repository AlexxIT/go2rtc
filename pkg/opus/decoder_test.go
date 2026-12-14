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

func TestDecoderSILK(t *testing.T) {
	b, err := os.ReadFile("testdata/silk_stereo.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Rate, MS, Channels int
		Packets            []string
	}
	if err = json.Unmarshal(b, &vectors); err != nil {
		t.Fatal(err)
	}

	var d Decoder
	for _, v := range vectors {
		d.Reset()
		var reference silkDecoder
		for i, str := range v.Packets {
			packet, err := hex.DecodeString(str)
			if err != nil {
				t.Fatal(err)
			}
			samples := v.Rate * v.MS / 1000 * v.Channels
			got := make([]int16, samples+1)
			got[samples] = 123
			n, rate, channels, err := d.Decode(got, packet)
			if err != nil || n != samples || rate != v.Rate || channels != v.Channels {
				t.Fatalf("Decode %dHz %dms %dch packet %d: %d, %d, %d, %v", v.Rate, v.MS, v.Channels, i, n, rate, channels, err)
			}
			want := make([]int16, samples)
			r := newRangeDecoder(packet[1:])
			reference.decode(&r, want, rate, min(v.MS, 20)/5, max(1, v.MS/20), channels)
			if !slices.Equal(got[:n], want) || got[n] != 123 {
				t.Fatal("PCM or buffer boundary mismatch")
			}
		}
	}
}

func decoderTestPacket(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/silk_stereo.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct{ Packets []string }
	if err = json.Unmarshal(b, &vectors); err != nil {
		t.Fatal(err)
	}
	p, err := hex.DecodeString(vectors[0].Packets[0])
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDecoderPacketFraming(t *testing.T) {
	p := decoderTestPacket(t)
	frame := p[1:]
	// Use the same compressed frame twice. The output must match two
	// sequential Decode calls, including the prediction history.
	var ref Decoder
	var want [3840]int16
	n, rate, channels, err := ref.Decode(want[:], p)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = ref.Decode(want[n:], p); err != nil {
		t.Fatal(err)
	}

	var size []byte
	if len(frame) < 252 {
		size = []byte{byte(len(frame))}
	} else {
		lo := 252 + len(frame)%4
		size = []byte{byte(lo), byte((len(frame) - lo) / 4)}
	}
	for _, prefix := range [][]byte{
		{p[0] | 1},
		append([]byte{p[0] | 2}, size...),
		{p[0] | 3, 2},
		append([]byte{p[0] | 3, 0x82}, size...),
		{p[0] | 3, 0x42, 3},
	} {
		packet := append(slices.Clone(prefix), frame...)
		packet = append(packet, frame...)
		if prefix[0]&3 == 3 && prefix[1]&0x40 != 0 {
			packet = append(packet, 0, 0, 0)
		}
		var d Decoder
		var got [3840]int16
		count, r, ch, err := d.Decode(got[:], packet)
		if err != nil || count != 2*n || r != rate || ch != channels {
			t.Fatalf("prefix %x: %d, %d, %d, %v", prefix, count, r, ch, err)
		}
		if got != want || d != ref {
			t.Fatalf("prefix %x: PCM or history mismatch", prefix)
		}
	}
}

func TestDecoderMaxDuration(t *testing.T) {
	p := decoderTestPacket(t) // 10 ms
	packet := []byte{p[0] | 3, 12}
	var ref Decoder
	var want [3840]int16
	var total int
	for i := 0; i < 12; i++ {
		packet = append(packet, p[1:]...)
		n, _, _, err := ref.Decode(want[total:], p)
		if err != nil {
			t.Fatal(err)
		}
		total += n
	}
	var d Decoder
	var got [3840]int16
	n, rate, ch, err := d.Decode(got[:], packet)
	if err != nil || n != total || n != rate*ch*120/1000 || got != want || d != ref {
		t.Fatalf("120 ms packet: %d, %d, %d, %v", n, rate, ch, err)
	}
}

func TestDecoderErrorsAndReset(t *testing.T) {
	p := decoderTestPacket(t)
	var d Decoder
	var dst [3840]int16
	if _, _, _, err := d.Decode(dst[:], p); err != nil {
		t.Fatal(err)
	}
	before := d
	beforePCM := dst
	for _, test := range []struct {
		name   string
		packet []byte
		limit  int
		short  bool
	}{
		{"empty", nil, len(dst), false},
		{"framing", []byte{3}, len(dst), false},
		{"hybrid", []byte{12 << 3, 0, 0}, len(dst), false},
		{"mode change", []byte{31 << 3, 0, 0}, len(dst), false},
		{"missing", p[:1], len(dst), false},
		{"dtx", p[:2], len(dst), false},
		{"truncated VBR", []byte{p[0] | 2, 252}, len(dst), false},
		{"missing second frame", append([]byte{p[0] | 2, byte(len(p) - 1)}, p[1:]...), len(dst), false},
		{"short buffer", p, 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			n, rate, ch, err := d.Decode(dst[:test.limit], test.packet)
			if err == nil || n != 0 || rate != 0 || ch != 0 || d != before || dst != beforePCM {
				t.Fatalf("Decode: %d, %d, %d, %v; state unchanged: %v", n, rate, ch, err, d == before)
			}
			if test.short && !errors.Is(err, io.ErrShortBuffer) {
				t.Fatal(err)
			}
		})
	}
	d.Reset()
	if d != (Decoder{}) {
		t.Fatal("reset did not clear history")
	}
}

func FuzzDecoder(f *testing.F) {
	f.Add([]byte{0})
	f.Add([]byte{0x78, 0x91, 0x78, 0xc1, 0x8c, 0xd4})
	f.Add([]byte{0xf8, 255, 254})
	f.Add([]byte{0xfc, 0, 1, 2, 3, 4, 5, 6, 7})
	f.Add([]byte{0x48, 0xff, 0xff, 0xff})
	f.Add([]byte{0x4b, 0x42, 0x02, 0, 0, 0, 0, 0, 0})
	f.Fuzz(func(t *testing.T, packet []byte) {
		if len(packet) > 4096 {
			return
		}
		var d Decoder
		var dst [11520]int16
		for i := 0; i < 2; i++ {
			before, pcm := d, dst
			n, rate, ch, err := d.Decode(dst[:], packet)
			if err != nil {
				if d != before || dst != pcm || n != 0 || rate != 0 || ch != 0 {
					t.Fatal("state changed on error")
				}
			} else if n <= 0 || n > len(dst) || n > rate*ch*120/1000 {
				t.Fatalf("invalid sample count %d", n)
			}
		}
	})
}
