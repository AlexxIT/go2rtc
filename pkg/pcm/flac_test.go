package pcm

import (
	"slices"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

func TestFLACFrameBufferSize(t *testing.T) {
	for _, codec := range []string{core.CodecPCMA, core.CodecPCMU, core.CodecPCM, core.CodecPCML} {
		width := 1
		if codec == core.CodecPCM || codec == core.CodecPCML {
			width = 2
		}
		var got []uint32
		h := FLACEncoder(codec, 16000, func(p *rtp.Packet) {
			got = append(got, FLACFrameSamples(p.Payload))
			if len(p.Payload) < int(got[len(got)-1])*2 {
				t.Fatal("short frame")
			}
		})
		for _, n := range []int{0, 32760, 32768, 32769, 65536} {
			h(&rtp.Packet{Payload: make([]byte, n*width)})
		}
		if width == 2 {
			h(&rtp.Packet{Payload: []byte{1, 2, 3}})
		}
		if !slices.Equal(got, []uint32{32760, 32768}) {
			t.Fatalf("%s: %v", codec, got)
		}
	}
}
