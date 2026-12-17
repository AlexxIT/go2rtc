package hds

import (
	"bufio"
	"bytes"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestEncryption(t *testing.T) {
	key := []byte(core.RandString(16, 0))
	salt := core.RandString(32, 0)

	c, err := NewConn(nil, key, salt, true)
	if err != nil {
		t.Fatal(err)
	}

	buf := bytes.NewBuffer(nil)
	c.wr = bufio.NewWriter(buf)

	n, err := c.Write([]byte("test"))
	if err != nil {
		t.Fatal(err)
	}
	if got := n; got != 4 {
		t.Fatalf("n = %v, want %v", got, 4)
	}

	c, err = NewConn(nil, key, salt, false)
	c.rd = bufio.NewReader(buf)
	if err != nil {
		t.Fatal(err)
	}

	b := make([]byte, 32)
	n, err = c.Read(b)
	if err != nil {
		t.Fatal(err)
	}

	if got := string(b[:n]); got != "test" {
		t.Fatalf("string(b[:n]) = %q, want %q", got, "test")
	}
}
