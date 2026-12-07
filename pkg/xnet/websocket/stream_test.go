package websocket

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"testing"
)

func TestStreamAdapterRejectsOversizedMessage(t *testing.T) {
	var wire [10]byte
	wire[0], wire[1] = 0x82, 127
	binary.BigEndian.PutUint64(wire[2:], streamReadLimit+1)
	ws := newConn(&discardConn{}, bufio.NewReader(bytes.NewReader(wire[:])), true)
	stream := ws.BinaryStream().(*streamConn)
	if got := ws.MaxMessageBytes; got != streamReadLimit {
		t.Fatalf("stream read limit = %d, want %d", got, streamReadLimit)
	}

	if _, err := stream.Read(make([]byte, 1)); err == nil {
		t.Fatal("expected oversized stream message to fail")
	}
}

func TestStreamAdapterReadsBeforeFrameEnds(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	setTestDeadline(t, a, b)
	stream := newConn(a, nil, true).BinaryStream()
	go func() { _, _ = b.Write([]byte{0x82, 3, 'a'}) }()

	var buf [3]byte
	n, err := stream.Read(buf[:])
	if n != 1 || err != nil || buf[0] != 'a' {
		t.Fatalf("Read = %q, %v, want partial payload", buf[:n], err)
	}

	_ = b.Close()
	if _, err := stream.Read(buf[:]); err != io.ErrUnexpectedEOF {
		t.Fatalf("Read after truncated frame = %v, want unexpected EOF", err)
	}
}

func TestStreamAdapterFragmentedLimitAndPing(t *testing.T) {
	wire := frame(false, BinaryMessage, []byte("abc"), true)
	wire = append(wire, frame(true, pingMessage, []byte("p"), true)...)
	wire = append(wire, frame(true, 0, []byte("de"), true)...)
	wire = append(wire, frame(false, BinaryMessage, []byte("fgh"), true)...)
	wire = append(wire, frame(true, 0, []byte("ijk"), true)...)

	raw := &recordConn{}
	ws := newConn(raw, bufio.NewReader(bytes.NewReader(wire)), false)
	stream := ws.BinaryStream()
	ws.MaxMessageBytes = 5

	// Read on an offset inside a masked frame, then across a Ping and a continuation.
	var buf [5]byte
	if _, err := io.ReadFull(stream, buf[:1]); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(stream, buf[1:]); err != nil || string(buf[:]) != "abcde" {
		t.Fatalf("Read = %q, %v", buf, err)
	}

	pong := frame(true, pongMessage, []byte("p"), false)
	if got := raw.Bytes(); !bytes.Equal(got, pong) {
		t.Fatalf("Pong = %x, want %x", got, pong)
	}

	if _, err := io.ReadFull(stream, buf[:3]); err != nil || string(buf[:3]) != "fgh" {
		t.Fatalf("next message = %q, %v", buf[:3], err)
	}
	if n, err := stream.Read(buf[:]); n != 0 || err == nil {
		t.Fatalf("oversized continuation = %d, %v", n, err)
	}

	got := raw.Bytes()[len(pong):]
	if len(got) < 4 || got[0] != 0x88 || binary.BigEndian.Uint16(got[2:4]) != 1009 {
		t.Fatalf("Close = %x, want code 1009", got)
	}
}

func TestStreamAdapterPartialReadsAndEmptyWrite(t *testing.T) {
	a, b := net.Pipe()
	setTestDeadline(t, a, b)
	c := newConn(a, bufio.NewReader(a), true).BinaryStream().(*streamConn)
	if n, err := c.Write(nil); n != 0 || err != nil {
		t.Fatalf("empty write = %d, %v", n, err)
	}

	go func() {
		_, _ = b.Write(frame(true, BinaryMessage, []byte("abc"), false))
		_, _ = b.Write(frame(false, BinaryMessage, []byte("d"), false))
		_, _ = b.Write(frame(true, 0, []byte("e"), false))
	}()

	buf := make([]byte, 2)
	n, err := c.Read(buf)
	if err != nil || n != 2 || string(buf) != "ab" {
		t.Fatalf("first read = %d %q %v", n, buf, err)
	}

	n, err = c.Read(buf)
	if err != nil || n != 1 || string(buf[:n]) != "c" {
		t.Fatalf("second read = %d %q %v", n, buf[:n], err)
	}

	n, err = io.ReadFull(c, buf)
	if err != nil || n != 2 || string(buf) != "de" {
		t.Fatalf("third read = %d %q %v", n, buf, err)
	}

	_ = c.Close()
	_ = b.Close()
}

func BenchmarkStreamRead(b *testing.B) {
	payload := bytes.Repeat([]byte{0x5a}, 64<<10)
	wire := binaryServerFrame(payload)
	conn := newConn(&discardConn{}, bufio.NewReader(&repeatingReader{data: wire}), true)
	stream := conn.BinaryStream()
	buffer := make([]byte, 4<<10)
	b.SetBytes(int64(len(buffer)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := io.ReadFull(stream, buffer); err != nil {
			b.Fatal(err)
		}
	}
}

func TestBinaryStreamPreservesMessageLimit(t *testing.T) {
	for _, limit := range []int{8, -1} {
		ws := newConn(&discardConn{}, nil, true)
		ws.MaxMessageBytes = limit
		_ = ws.BinaryStream()
		if ws.MaxMessageBytes != limit {
			t.Fatalf("limit = %d, want %d", ws.MaxMessageBytes, limit)
		}
	}
}
