package crypto

import (
	"bytes"
	"testing"
)

func TestDecode(t *testing.T) {
	key := make([]byte, 32)
	src := []byte("payload")

	enc, err := Encode(src, key)
	if err != nil {
		t.Fatal(err)
	}

	dst, err := Decode(enc, key)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(dst, src) {
		t.Fatalf("Decode() = %x, want %x", dst, src)
	}
}

func TestDecodeShortPayload(t *testing.T) {
	key := make([]byte, 32)

	// Payload is shorter than the 8 byte nonce.
	if _, err := Decode(make([]byte, 7), key); err == nil {
		t.Fatal("Decode() err = nil, want error")
	}
}
