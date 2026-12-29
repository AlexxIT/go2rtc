package wav

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestHeaderValidation(t *testing.T) {
	for _, codec := range []*core.Codec{
		nil,
		{Name: core.CodecPCML},
		{Name: core.CodecOpus, ClockRate: 48000},
		{Name: core.CodecPCML, ClockRate: math.MaxUint32},
		{Name: core.CodecPCMA, ClockRate: math.MaxUint32, Channels: 2},
	} {
		if got := Header(codec); got != nil {
			t.Fatalf("Header(codec) = %v, want nil", got)
		}
	}

	for _, tc := range []struct {
		codec    core.Codec
		channels uint16
		align    uint16
	}{
		{core.Codec{Name: core.CodecPCML, ClockRate: 16000}, 1, 2},
		{core.Codec{Name: core.CodecPCMU, ClockRate: 8000, Channels: 1}, 1, 1},
		{core.Codec{Name: core.CodecPCMA, ClockRate: 48000, Channels: 1}, 1, 1},
		{core.Codec{Name: core.CodecPCML, ClockRate: 22050, Channels: 2}, 2, 4},
		{core.Codec{Name: core.CodecPCMA, ClockRate: 11025, Channels: 2}, 2, 2},
	} {
		b := Header(&tc.codec)
		if got := b; got == nil {
			t.Fatalf("b = %v, want non-nil", got)
		}
		if want, got := tc.channels, binary.LittleEndian.Uint16(b[22:]); got != want {
			t.Fatalf("binary.LittleEndian.Uint16(b[22:]) = %v, want %v", got, want)
		}
		if want, got := tc.codec.ClockRate, binary.LittleEndian.Uint32(b[24:]); got != want {
			t.Fatalf("binary.LittleEndian.Uint32(b[24:]) = %v, want %v", got, want)
		}
		if want, got := tc.codec.ClockRate*uint32(tc.align), binary.LittleEndian.Uint32(b[28:]); got != want {
			t.Fatalf("binary.LittleEndian.Uint32(b[28:]) = %v, want %v", got, want)
		}
		if want, got := tc.align, binary.LittleEndian.Uint16(b[32:]); got != want {
			t.Fatalf("binary.LittleEndian.Uint16(b[32:]) = %v, want %v", got, want)
		}
	}
}
