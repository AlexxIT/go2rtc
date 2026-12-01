package h26x

import (
	"bytes"
	"io"
	"math"
	"testing"
)

func TestAnnexBAVCCConversion(t *testing.T) {
	nals := [][]byte{
		{0x09, 0x10},
		{0x06, 0, 0, 3, 0, 0x80},
		{0x01, 0x80, 0, 0, 3},
		{0x01, 0x80, 0, 0, 3},
	}
	annex := []byte{0, 0, 0, 0, 1}
	annex = append(annex, nals[0]...)
	annex = append(annex, 0, 0, 1)
	annex = append(annex, nals[1]...)
	annex = append(annex, 0, 0, 0, 1)
	annex = append(annex, nals[2]...)
	annex = append(annex, 0, 0, 0, 0, 0, 1)
	annex = append(annex, nals[3]...)
	annex = append(annex, 0, 0)

	avcc, err := AnnexBToAVCC(annex)
	if err != nil {
		t.Fatal(err)
	}
	roundTrip, err := AVCCToAnnexB(avcc)
	if err != nil {
		t.Fatal(err)
	}
	ar, vr := NewAnnexB(roundTrip), NewAVCC(avcc)
	for _, want := range nals {
		if a, v := ar.Next(), vr.Next(); !bytes.Equal(a, want) || !bytes.Equal(v, want) {
			t.Fatalf("Annex-B %x, AVCC %x, want %x", a, v, want)
		}
	}
	if ar.Next() != nil || vr.Next() != nil || ar.Err() != nil || vr.Err() != nil {
		t.Fatal("expected clean end of stream")
	}
}

func TestAppendAVCCOverlap(t *testing.T) {
	nal := []byte{0x61, 0x80, 0, 0, 3}
	data := make([]byte, len(nal), 4+len(nal))
	copy(data, nal)
	out, err := AppendAVCC(data[:0], data)
	r := NewAVCC(out)
	if got := r.Next(); err != nil || !bytes.Equal(got, nal) || r.Next() != nil || r.Err() != nil {
		t.Fatalf("got %x, want %x (%v)", got, nal, err)
	}
}

func TestMalformedFormats(t *testing.T) {
	for _, data := range [][]byte{
		{1, 0, 0, 1, 9}, {0, 0, 0}, {0, 0, 1}, {0, 0, 1, 0, 0, 1, 9}, {0, 0, 1, 9, 0, 0, 1},
	} {
		if out, err := AnnexBToAVCC(data); err == nil || out != nil {
			t.Errorf("accepted Annex-B %x", data)
		}
	}
	for _, data := range [][]byte{
		{0, 0, 0}, {0, 0, 0, 0}, {0xff, 0xff, 0xff, 0xff, 9}, {0, 0, 0, 1, 9, 0},
	} {
		if out, err := AVCCToAnnexB(data); err == nil || out != nil {
			t.Errorf("accepted AVCC %x", data)
		}
	}
}

func TestRBSP(t *testing.T) {
	r := NewRBSP([]byte{0, 0, 3, 0, 0, 3, 1, 0x4c})
	if got := r.Bits(32); got != 0 {
		t.Fatal(got)
	}
	if got := r.Bits(8); got != 1 {
		t.Fatal(got)
	}
	if r.UE() != 1 || r.SE() != -1 || r.Err() != nil {
		t.Fatal("incorrect Exp-Golomb decoding")
	}
	r = NewRBSP([]byte{0, 0, 3, 0, 0, 0x80, 0, 0, 3, 0, 0})
	if got := r.UE(); got != math.MaxUint32 || r.Err() != nil {
		t.Fatalf("uint32 limit: %d (%v)", got, r.Err())
	}
	for _, data := range [][]byte{{0, 0, 3}, {0, 0, 3, 4}, {0, 0, 1}, {0, 0, 3, 0, 0, 0x40}} {
		r = NewRBSP(data)
		r.UE()
		if r.Err() == nil {
			t.Errorf("accepted invalid RBSP %x", data)
		}
	}
	r = NewRBSP([]byte{0xa0})
	if r.Bits(2) != 2 || r.MoreData() || r.TrailingBits() != nil {
		t.Fatal("incorrect RBSP trailing bits")
	}

	r = NewRBSP([]byte{0x80, 0, 0, 3})
	if got := r.Bits(24); got != 0x800000 || r.Err() != nil {
		t.Fatalf("CABAC zero word: %x (%v)", got, r.Err())
	}
	r.Bits(8)
	if r.Err() != io.ErrUnexpectedEOF {
		t.Fatalf("read beyond terminal emulation prevention byte: %v", r.Err())
	}
}

func TestSEI(t *testing.T) {
	data := []byte{255, 5, 3, 0, 0, 3, 1, 128, 0, 6, 1, 0xc4, 128}
	r := NewSEI(data)
	if typ, p, ok := r.Next(); !ok || typ != 260 || p.Bits(24) != 1 {
		t.Fatalf("message type %d, present %v", typ, ok)
	}
	if typ, p, ok := r.Next(); !ok || typ != 128 || p.Bits(1) != 0 || p.Err() == nil {
		t.Fatalf("empty message type %d, present %v", typ, ok)
	}
	if typ, p, ok := r.Next(); !ok || typ != 6 || p.Bits(8) != 0xc4 {
		t.Fatalf("message type %d, present %v", typ, ok)
	}
	if _, _, ok := r.Next(); ok || r.Err() != nil {
		t.Fatal("expected SEI trailing byte")
	}
	for _, data := range [][]byte{{}, {255}, {6, 4, 0xc4, 128}, {6, 1, 0xc4}, {6, 0, 0x81}} {
		r = NewSEI(data)
		for _, _, ok := r.Next(); ok; _, _, ok = r.Next() {
		}
		if r.Err() == nil {
			t.Errorf("accepted malformed SEI %x", data)
		}
	}
}

func TestRBSPSkipBytes(t *testing.T) {
	for _, tail := range [][]byte{
		{0, 0, 3, 0, 0, 3, 1, 0, 0, 3, 3, 4},
		{0, 0, 2}, {0, 0, 3}, {0, 0, 3, 4},
	} {
		data := append(bytes.Repeat([]byte{0xaa}, 18), tail...)
		for start := 0; start < len(data); start++ {
			a := NewRBSP(data)
			for range start {
				a.readByte()
			}
			for n := 0; n <= len(data)+1; n++ {
				fast, slow := a, a
				fast.skipBytes(n)
				for i := 0; i < n && slow.Err() == nil; i++ {
					slow.readByte()
				}
				if fast.Err() != slow.Err() || fast.zeros != slow.zeros || !bytes.Equal(fast.data, slow.data) {
					t.Fatalf("tail %x, start %d, skipped %d", tail, start, n)
				}
			}
		}
	}
}

func BenchmarkAVCCIteration(b *testing.B) {
	data := make([]byte, 0, 4096)
	for range 4 {
		data, _ = AppendAVCC(data, make([]byte, 1000))
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		r := NewAVCC(data)
		for r.Next() != nil {
		}
	}
}

func BenchmarkSEISkip(b *testing.B) {
	for _, tt := range []struct {
		name string
		data []byte
		size int
	}{
		{"Plain", bytes.Repeat([]byte{0x55}, 65536), 65536},
		{"DenseEscapes", bytes.Repeat([]byte{0, 0, 3, 1}, 21844), 65532},
	} {
		b.Run(tt.name, func(b *testing.B) {
			data := []byte{5}
			remaining := tt.size
			for remaining >= 255 {
				data = append(data, 255)
				remaining -= 255
			}
			data = append(data, byte(remaining))
			data = append(data, tt.data...)
			data = append(data, 6, 1, 0xc4, 0x80)
			b.ReportAllocs()
			b.SetBytes(int64(len(tt.data)))
			for b.Loop() {
				r := NewSEI(data)
				for _, _, ok := r.Next(); ok; _, _, ok = r.Next() {
				}
				if err := r.Err(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
