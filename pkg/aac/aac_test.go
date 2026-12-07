package aac

import (
	"encoding/hex"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/stretchr/testify/require"
)

func TestConfigToCodec(t *testing.T) {
	s := "profile-level-id=1;mode=AAC-hbr;sizelength=13;indexlength=3;indexdeltalength=3;config=F8EC3000"
	s = core.Between(s, "config=", ";")
	src, err := hex.DecodeString(s)
	require.Nil(t, err)

	codec := ConfigToCodec(src)
	require.Equal(t, core.CodecAAC, codec.Name)
	require.Equal(t, uint32(24000), codec.ClockRate)
	require.Equal(t, uint8(1), codec.Channels)

	dst := EncodeConfig(TypeAACELD, 24000, 1, true)
	require.Equal(t, src, dst)
}

func TestEncodeConfig(t *testing.T) {
	conf := EncodeConfig(TypeAACLC, 48000, 1, false)
	require.Equal(t, "1188", hex.EncodeToString(conf))
	conf = EncodeConfig(TypeAACLC, 16000, 1, false)
	require.Equal(t, "1408", hex.EncodeToString(conf))
	conf = EncodeConfig(TypeAACLC, 8000, 1, false)
	require.Equal(t, "1588", hex.EncodeToString(conf))
}
