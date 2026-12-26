package tutk

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestSession16RecvIOCtrlHonorsContext(t *testing.T) {
	s := NewSession16(nil, make([]byte, 8))

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := s.RecvIOCtrl(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}

	s.queueIOCtrl([]byte{1, 0, 0, 0, 'x'})
	ctrlType, data, err := s.RecvIOCtrl(context.Background())
	if err != nil || ctrlType != 1 || string(data) != "x" {
		t.Fatalf("got %d %q %v", ctrlType, data, err)
	}
}

func TestReadPacketContextKeepsSession(t *testing.T) {
	c := &Conn{session: NewSession16(nil, make([]byte, 8))}
	s := c.session.(*Session16)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := c.ReadPacketContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}

	s.rawPkt <- [2][]byte{[]byte("h"), []byte("p")}
	hdr, payload, err := c.ReadPacket()
	if err != nil || string(hdr) != "h" || string(payload) != "p" {
		t.Fatalf("got %q %q %v", hdr, payload, err)
	}

	_ = s.Close()
	if _, _, err = c.ReadPacket(); !errors.Is(err, io.EOF) {
		t.Fatalf("err = %v, want io.EOF", err)
	}
}

func TestQueueIOCtrlDropsOldest(t *testing.T) {
	s := NewSession16(nil, make([]byte, 8))
	n := cap(s.rawCmd)
	for i := range n + 2 {
		s.queueIOCtrl([]byte{byte(i), 0, 0, 0})
	}

	ctrlType, _, err := s.RecvIOCtrl(context.Background())
	if err != nil || ctrlType != 2 {
		t.Fatalf("first ctrlType = %d, %v; want 2 (two oldest dropped)", ctrlType, err)
	}
	if got := len(s.rawCmd); got != n-1 {
		t.Fatalf("queued = %d, want %d", got, n-1)
	}
}

func TestDiscardCommands(t *testing.T) {
	c := &Conn{session: NewSession25(discardConn{}, make([]byte, 8))}
	s := c.session.(*Session25)
	for i := range 3 {
		s.queueIOCtrl([]byte{byte(i), 0, 0, 0})
	}

	c.DiscardCommands()

	if n := len(s.rawCmd); n != 0 {
		t.Fatalf("queued = %d after DiscardCommands, want 0", n)
	}
}

func TestSession25QueuesCommandCopy(t *testing.T) {
	s := NewSession25(discardConn{}, make([]byte, 8))

	cmd := make([]byte, cmdHdrSize25+5)
	cmd[0], cmd[1] = 0x00, 0x70
	cmd[cmdHdrSize25] = 7
	cmd[cmdHdrSize25+4] = 'a'

	if got := s.SessionRead(0, cmd); got != msgCommand {
		t.Fatalf("SessionRead() = %d, want msgCommand (%d)", got, msgCommand)
	}
	cmd[cmdHdrSize25+4] = 'b' // worker reuses its read buffer

	ctrlType, data, err := s.RecvIOCtrl(context.Background())
	if err != nil || ctrlType != 7 || string(data) != "a" {
		t.Fatalf("got %d %q %v; queued data must not alias the read buffer", ctrlType, data, err)
	}
}

func TestSession25RejectsShortPackets(t *testing.T) {
	s := NewSession25(discardConn{}, make([]byte, 8))

	for _, cmd := range [][]byte{
		nil,
		{0x00, 0x70},
		make([]byte, cmdHdrSize25-1),
		append([]byte{0x07, 0x09}, make([]byte, 30)...), // flags&8 needs 36 bytes
	} {
		_ = s.SessionRead(0, cmd)
		_ = s.SessionRead(1, cmd)
	}

	// Single last chunk with less than 32 bytes of frame data.
	s.rb = NewReorderBuffer(5)
	cmd := make([]byte, cmdHdrSize25+4)
	cmd[0], cmd[1] = 0x07, 0x01
	if got := s.SessionRead(0, cmd); got != msgMediaLost {
		t.Fatalf("SessionRead() = %d, want msgMediaLost (%d)", got, msgMediaLost)
	}
}

func TestWriteCommandContextCancel(t *testing.T) {
	peer, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	local, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()

	c := &Conn{UDPConn: local, addr: peer.LocalAddr().(*net.UDPAddr)}
	c.session = NewSession16(c, make([]byte, 8))

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	err = c.WriteCommandContext(ctx, 1, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("returned after %v, want about 50ms", d)
	}
	if c.cmdAck.Load() != nil {
		t.Fatal("cmdAck left set after return")
	}

	// The request reached the peer before the wait.
	buf := make([]byte, 1200)
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err = peer.ReadFromUDP(buf); err != nil {
		t.Fatalf("request not sent: %v", err)
	}
}

type discardConn struct{ net.Conn }

func (discardConn) Write(b []byte) (int, error) { return len(b), nil }
