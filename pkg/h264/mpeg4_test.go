package h264

import (
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDecodeConfig(t *testing.T) {
	s := "01640033ffe1000c67640033ac1514a02800f19001000468ee3cb0"
	src, err := hex.DecodeString(s)
	require.Nil(t, err)

	profile, sps, pps := DecodeConfig(src)
	require.NotNil(t, profile)
	require.NotNil(t, sps)
	require.NotNil(t, pps)

	dst := EncodeConfig(sps, pps)
	require.Equal(t, src, dst)
}

func TestDecodeConfigMissingPPSCount(t *testing.T) {
	for _, b := range [][]byte{
		{1, 0x42, 0, 0x1f, 0xff, 0xe0},
		{1, 0x42, 0, 0x1f, 0xff, 0xe1, 0, 1, 0x67},
	} {
		_, _, pps := DecodeConfig(b)
		if pps != nil {
			t.Fatal("unexpected PPS")
		}
	}
}
