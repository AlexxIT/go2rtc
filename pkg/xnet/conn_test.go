package xnet

import (
	"io"
	"net"
	"testing"
	"time"
)

func TestConnBufferedRead(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	conn := NewConn(a)
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	go func() { _, _ = io.WriteString(b, "head\r\nbody") }()

	line, err := conn.Reader.ReadString('\n')
	if err != nil || line != "head\r\n" {
		t.Fatalf("header = %q, %v", line, err)
	}
	buf := make([]byte, 4)
	if _, err = io.ReadFull(conn, buf); err != nil || string(buf) != "body" {
		t.Fatalf("body = %q, %v", buf, err)
	}
}

func TestConnCloseUnblocksRead(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	conn := NewConn(a)
	done := make(chan error, 1)
	go func() { _, err := conn.Read(make([]byte, 1)); done <- err }()
	_ = conn.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("read succeeded after Close")
		}
	case <-time.After(time.Second):
		t.Fatal("read blocked after Close")
	}
}
