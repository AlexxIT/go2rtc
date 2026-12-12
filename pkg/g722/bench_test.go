package g722

import "testing"

func BenchmarkEncode(b *testing.B) {
	var e Encoder
	var pcm [320]int16
	var encoded [160]byte
	for i := range pcm {
		pcm[i] = int16(i * 1237)
	}
	b.ReportAllocs()
	b.SetBytes(640)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e.Encode(encoded[:], pcm[:])
	}
}

func BenchmarkDecode(b *testing.B) {
	var d Decoder
	var pcm [320]int16
	var encoded [160]byte
	for i := range encoded {
		encoded[i] = byte(i * 37)
	}
	b.ReportAllocs()
	b.SetBytes(160)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		d.Decode(pcm[:], encoded[:])
	}
}
