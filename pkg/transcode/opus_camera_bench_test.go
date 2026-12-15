package transcode

import (
	"encoding/binary"
	"fmt"
	"math"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func BenchmarkOpusCamera(b *testing.B) {
	for _, rate := range []uint32{8000, 16000, 48000} {
		for _, dstChannels := range []uint8{1, 2} {
			b.Run(fmt.Sprintf("%dHz_to_%dch", rate, dstChannels), func(b *testing.B) {
				src := &core.Codec{Name: core.CodecPCML, ClockRate: rate, Channels: 1}
				dst := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: dstChannels, PayloadType: 111}
				pcm := make([]byte, rate/50*2)
				for i := 0; i < len(pcm)/2; i++ {
					binary.LittleEndian.PutUint16(pcm[2*i:], uint16(int16(12000*math.Sin(2*math.Pi*180*float64(i)/float64(rate)))))
				}
				var count int
				convert := newConverter(dst, src, func(out []byte, duration uint32) {
					if duration != 960 || len(out) == 0 {
						b.Fatal("wrong packet")
					}
					count++
				})
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					convert(pcm)
				}
				if count != b.N {
					b.Fatalf("packets: %d want %d", count, b.N)
				}
			})
		}
	}
}
