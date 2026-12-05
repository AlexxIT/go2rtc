package wav

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/stretchr/testify/require"
)

func TestHeaderValidation(t *testing.T) {
	for _, codec := range []*core.Codec{
		nil,
		{Name: core.CodecPCML},
		{Name: core.CodecOpus, ClockRate: 48000},
		{Name: core.CodecPCML, ClockRate: math.MaxUint32},
		{Name: core.CodecPCMA, ClockRate: 8000, Channels: 2},
	} {
		require.Nil(t, Header(codec))
	}

	for _, tc := range []struct {
		codec    core.Codec
		channels uint16
		align    uint16
	}{
		{core.Codec{Name: core.CodecPCML, ClockRate: 16000}, 1, 2},
		{core.Codec{Name: core.CodecPCMU, ClockRate: 8000, Channels: 1}, 1, 1},
		{core.Codec{Name: core.CodecPCMA, ClockRate: 48000, Channels: 1}, 1, 1},
	} {
		b := Header(&tc.codec)
		require.NotNil(t, b)
		require.Equal(t, tc.channels, binary.LittleEndian.Uint16(b[22:]))
		require.Equal(t, tc.codec.ClockRate, binary.LittleEndian.Uint32(b[24:]))
		require.Equal(t, tc.codec.ClockRate*uint32(tc.align), binary.LittleEndian.Uint32(b[28:]))
		require.Equal(t, tc.align, binary.LittleEndian.Uint16(b[32:]))
	}
}

func TestBackchannelInvalidAudioNumbers(t *testing.T) {
	for _, audio := range []string{
		"s16le/-1", "alaw/-1", "alaw/4294967296", "alaw/abc",
		"s16le/48000/-1", "s16le/48000/256", "s16le/48000/abc",
		"s16le/0", "s16le/4294967295",
	} {
		_, err := NewBackchannel(nil, audio)
		require.Error(t, err, audio)
	}
}
