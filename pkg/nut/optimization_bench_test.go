package nut

import (
	"bufio"
	"bytes"
	"testing"
)

// Keep benchmark results observable so the compiler cannot discard the work.
var benchTS uint32
var benchPayload []byte

// BenchmarkNUTFrame measures the common fixed-size frame path, including
// payload allocation but excluding NUT file and stream header parsing.
func BenchmarkNUTFrame(b *testing.B) {
	data := make([]byte, 160)
	r := bytes.NewReader(data)
	d := Demuxer{rd: bufio.NewReader(r), maxDistance: 1024, Streams: []Stream{{maxPTSDistance: 1000}}, prefixes: [][]byte{nil}}
	d.codes[1] = frameCode{size: 160, ptsDelta: 1}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		r.Reset(data)
		d.rd.Reset(r)
		f, err := d.readFrame(1)
		if err != nil {
			b.Fatal(err)
		}
		benchPayload = f.Data
	}
}

// BenchmarkNUTTimestamp compares the integer, power-of-two denominator
// and general fractional timestamp paths. Ratio setup is outside the timer.
func BenchmarkNUTTimestamp(b *testing.B) {
	for _, c := range []struct {
		name string
		tb   TimeBase
		rate uint32
	}{
		{"integer", TimeBase{1, 48000}, 48000},
		{"power-of-two", TimeBase{1, 51200}, 90000},
		{"fractional", TimeBase{1, 44100}, 48000},
	} {
		b.Run(c.name, func(b *testing.B) {
			scale := c.tb.timestampScale(c.rate)
			b.ResetTimer()
			var sum uint32
			for i := range b.N {
				sum += scale.timestamp(int64(i) * 1024)
			}
			benchTS = sum
		})
	}
}

// BenchmarkNUTUint32 measures decoding a three-byte varint from a header
// slice, including CRC accumulation.
func BenchmarkNUTUint32(b *testing.B) {
	data := []byte{0x81, 0x82, 0x03}
	b.ReportAllocs()
	for range b.N {
		f := fieldReader{buf: data}
		benchTS = f.readUint32(1 << 24)
	}
}
