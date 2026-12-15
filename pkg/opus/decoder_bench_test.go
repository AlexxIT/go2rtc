package opus

import (
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

// Benchmark the fixed 48 kHz decoder on existing 20 ms packets. Reuse the
// decoder and output buffer to measure the steady-state decode path.
func BenchmarkFixedDecoder(b *testing.B) {
	file, err := os.Open("testdata/fixed_decoder.json.gz")
	if err != nil {
		b.Fatal(err)
	}
	defer file.Close()
	z, err := gzip.NewReader(file)
	if err != nil {
		b.Fatal(err)
	}
	defer z.Close()
	var silk [][]hybridVector
	if err = json.NewDecoder(z).Decode(&silk); err != nil {
		b.Fatal(err)
	}
	hybrid := hybridVectors(b)
	for _, test := range []struct {
		name   string
		packet string
	}{
		{"SILK/stereo", silk[2][0].Packet},
		{"Hybrid/stereo", hybrid[2][0].Packet},
	} {
		packet, err := hex.DecodeString(test.packet)
		if err != nil {
			b.Fatal(err)
		}
		b.Run(test.name, func(b *testing.B) { benchmarkFixedPacket(b, packet) })
	}
	for _, toc := range []byte{0xf8, 0xfc} {
		for _, packet := range celtDecoderTestPackets(b) {
			if packet[0] == toc && len(packet) >= 120 {
				name := "CELT/mono"
				if toc&4 != 0 {
					name = "CELT/stereo"
				}
				b.Run(name, func(b *testing.B) { benchmarkFixedPacket(b, packet) })
				break
			}
		}
	}
}

func benchmarkFixedPacket(b *testing.B, packet []byte) {
	channels := int(parseChannels(packet[0] >> 2 & 1))
	d, err := NewDecoder(48000, channels)
	if err != nil {
		b.Fatal(err)
	}
	var dst [1920]int16
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if n, err := d.Decode(dst[:], packet); err != nil || n != 960*channels {
			b.Fatalf("Decode: %d %v", n, err)
		}
	}
}
