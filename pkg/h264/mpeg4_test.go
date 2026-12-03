package h264

import "testing"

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
