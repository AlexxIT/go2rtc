package h26x

import (
	"bytes"
	"testing"
)

func BenchmarkConversions(b *testing.B) {
	for _, tt := range []struct {
		name  string
		sizes []int
	}{
		{"MultiNAL", []int{33, 8, 128, 1200, 1200, 600}},
		{"IDR100KiB", []int{33, 8, 128, 25 << 10, 25 << 10, 50 << 10}},
		{"IDR1MiB", []int{33, 8, 128, 256 << 10, 256 << 10, 512 << 10}},
	} {
		b.Run(tt.name, func(b *testing.B) {
			var annex, avcc []byte
			for i, size := range tt.sizes {
				nal := bytes.Repeat([]byte{0x55}, size)
				nal[0] = []byte{0x67, 0x68, 0x06, 0x65, 0x65, 0x65}[i]
				if i < 2 || i%2 != 0 {
					annex = append(annex, 0)
				}
				annex = append(annex, 0, 0, 1)
				annex = append(annex, nal...)
				avcc, _ = AppendAVCC(avcc, nal)
			}
			canonical, err := AVCCToAnnexB(avcc)
			if err != nil {
				b.Fatal(err)
			}

			b.Run("AppendAVCC/Reuse", func(b *testing.B) {
				dst := make([]byte, 0, len(avcc))
				b.SetBytes(int64(len(avcc)))
				b.ReportAllocs()
				for b.Loop() {
					dst = dst[:0]
					r := NewAVCC(avcc)
					for nal := r.Next(); nal != nil; nal = r.Next() {
						dst, _ = AppendAVCC(dst, nal)
					}
				}
				if !bytes.Equal(dst, avcc) {
					b.Fatal("invalid AVCC")
				}
			})
			for _, variant := range []struct {
				name     string
				fn       func([]byte) ([]byte, error)
				in, want []byte
			}{
				{"AnnexBToAVCC/TwoPass", AnnexBToAVCC, annex, avcc},
				{"AnnexBToAVCC/SinglePass", annexBSinglePass, annex, avcc},
				{"AVCCToAnnexB/TwoPass", AVCCToAnnexB, avcc, canonical},
				{"AVCCToAnnexB/SinglePass", avccSinglePass, avcc, canonical},
			} {
				b.Run(variant.name, func(b *testing.B) {
					var out []byte
					var err error
					b.SetBytes(int64(len(variant.in)))
					b.ReportAllocs()
					for b.Loop() {
						out, err = variant.fn(variant.in)
						if err != nil {
							b.Fatal(err)
						}
					}
					if !bytes.Equal(out, variant.want) {
						b.Fatal("invalid conversion")
					}
				})
			}
		})
	}
}

// Single-pass baselines allocate before validating the entire input.
func annexBSinglePass(data []byte) ([]byte, error) {
	dst := make([]byte, 0, len(data))
	r := NewAnnexB(data)
	for nal := r.Next(); nal != nil; nal = r.Next() {
		var err error
		dst, err = AppendAVCC(dst, nal)
		if err != nil {
			return nil, err
		}
	}
	if err := r.Err(); err != nil {
		return nil, err
	}
	return dst, nil
}

func avccSinglePass(data []byte) ([]byte, error) {
	dst := make([]byte, 0, len(data))
	r := NewAVCC(data)
	for nal := r.Next(); nal != nil; nal = r.Next() {
		dst = append(dst, 0, 0, 0, 1)
		dst = append(dst, nal...)
	}
	if err := r.Err(); err != nil {
		return nil, err
	}
	return dst, nil
}
