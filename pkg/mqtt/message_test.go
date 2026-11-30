package mqtt

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestRemainingLength(t *testing.T) {
	for _, tc := range []struct {
		n    int
		want string
	}{
		{0, "00"}, {127, "7f"}, {128, "8001"}, {16383, "ff7f"},
		{16384, "808001"}, {2097151, "ffff7f"}, {2097152, "80808001"},
		{maxRemainingLength, "ffffff7f"},
	} {
		m := &message{}
		m.writeLen(tc.n)
		want, _ := hex.DecodeString(tc.want)
		if !bytes.Equal(m.bytes(), want) {
			t.Errorf("WriteLen(%d) = %x, want %x", tc.n, m.bytes(), want)
		}
		got, err := readLen(bytes.NewReader(want))
		if err != nil || got != uint32(tc.n) {
			t.Errorf("ReadLen(%x) = %d, %v", want, got, err)
		}
	}
	for _, bad := range [][]byte{{0x80}, {0x80, 0x80, 0x80, 0x80}} {
		if _, err := readLen(bytes.NewReader(bad)); err == nil {
			t.Errorf("ReadLen(%x) expected error", bad)
		}
	}
	for _, n := range []int{-1, maxRemainingLength + 1} {
		m := &message{}
		m.writeLen(n)
		if m.err == nil {
			t.Errorf("WriteLen(%d) expected error", n)
		}
	}
}

func TestWriteStringTooLong(t *testing.T) {
	m := &message{}
	m.writeString(string(bytes.Repeat([]byte{'x'}, 65536)))
	if m.err == nil {
		t.Fatal("expected oversized MQTT string error")
	}
}
