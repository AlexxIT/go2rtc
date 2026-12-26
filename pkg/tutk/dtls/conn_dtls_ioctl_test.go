package dtls

import (
	"context"
	"encoding/hex"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWaitIOCtrlSendsBeforeQueuedResponse(t *testing.T) {
	responses := make(chan []byte, 1)
	responses <- []byte("resp")

	var log []string
	send := func() error { log = append(log, "send"); return nil }
	ack := func() error { log = append(log, "ack"); return nil }
	match := func(b []byte) bool {
		if len(log) == 0 || log[0] != "send" {
			t.Fatal("response read before the request was sent")
		}
		return string(b) == "resp"
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	got, err := waitIOCtrl(ctx, responses, send, ack, match, time.Hour)
	if err != nil || string(got) != "resp" {
		t.Fatalf("got %q, %v", got, err)
	}
	if len(log) != 2 || log[1] != "ack" {
		t.Fatalf("log = %v, want [send ack]", log)
	}
}

func TestWaitIOCtrlAcksUnmatchedAndKeepsWaiting(t *testing.T) {
	responses := make(chan []byte, 2)
	responses <- []byte("other")
	responses <- []byte("want")

	var acks int
	ack := func() error { acks++; return nil }

	got, err := waitIOCtrl(context.Background(), responses, func() error { return nil }, ack,
		func(b []byte) bool { return string(b) == "want" }, time.Hour)
	if err != nil || string(got) != "want" || acks != 2 {
		t.Fatalf("got %q, %v, acks=%d", got, err, acks)
	}
}

func TestWaitIOCtrlSendErrorKeepsQueue(t *testing.T) {
	responses := make(chan []byte, 1)
	responses <- []byte("resp")
	errSend := errors.New("send")

	_, err := waitIOCtrl(context.Background(), responses, func() error { return errSend }, nil,
		func([]byte) bool { return true }, time.Hour)
	if !errors.Is(err, errSend) {
		t.Fatalf("err = %v, want %v", err, errSend)
	}
	if len(responses) != 1 {
		t.Fatal("failed send consumed a queued response")
	}
}

func TestWaitIOCtrlNoResendAfterReturn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var sends atomic.Int32
	send := func() error {
		if sends.Add(1) == 2 {
			cancel()
		}
		return nil
	}
	_, err := waitIOCtrl(ctx, make(chan []byte), send, nil, func([]byte) bool { return true }, 5*time.Millisecond)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	n := sends.Load()
	time.Sleep(30 * time.Millisecond)
	if got := sends.Load(); got != n {
		t.Fatalf("resend after return: %d -> %d", n, got)
	}
}

func TestWriteAndWaitIOCtrlQueuesBehindHolder(t *testing.T) {
	c := &DTLSConn{ctx: context.Background(), rawCmd: make(chan []byte, 1)}
	c.rawCmd <- []byte("stale")

	if err := c.lockIOCtrl(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err := c.WriteAndWaitIOCtrl(nil, func([]byte) bool { return true }, 50*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if len(c.rawCmd) != 1 || c.avSeq != 0 {
		t.Fatal("queued caller touched rawCmd or built a frame")
	}
	c.unlockIOCtrl()

	// Lock released: the next caller gets past the queue to the closed conn.
	if _, err = c.WriteAndWaitIOCtrl(nil, nil, time.Second); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("err = %v, want net.ErrClosed", err)
	}
}

func TestWriteAndWaitIOCtrlDiscardsStaleReply(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	client, _ := dtlsPair(t, ctx)
	c := &DTLSConn{ctx: ctx, cancel: cancel, clientConn: client, rawCmd: make(chan []byte, 4)}
	c.rawCmd <- []byte("stale")

	_, err := c.WriteAndWaitIOCtrl(nil, func(b []byte) bool { return string(b) == "stale" }, 50*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded (stale reply matched)", err)
	}
}

func TestWriteAndWaitIOCtrlCloseWakesQueue(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c := &DTLSConn{ctx: ctx, cancel: cancel}
	if err := c.lockIOCtrl(ctx); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := c.WriteAndWaitIOCtrl(nil, nil, time.Hour)
		done <- err
	}()
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not wake the queued caller")
	}
}

// Run with -race: reader port updates must not race with writers.
func TestRemoteAddrPortUpdateRace(t *testing.T) {
	udp, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()

	c := &DTLSConn{conn: udp, addr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9}, isCC51: true}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 100 {
			c.setRemotePort(10 + i)
		}
	}()
	go func() {
		defer wg.Done()
		for range 100 {
			_ = c.Write([]byte{0})
			_ = c.RemoteAddr()
		}
	}()
	wg.Wait()
}

func TestMsgCloseCC51(t *testing.T) {
	c := &DTLSConn{uid: "ABCDEFGHIJKLMNOPQRST", authKey: "12345678", sid: []byte{1, 2, 3, 4, 5, 6, 7, 8}}
	const want = "51cc00000213240000000000000000000403020101020304050607085014d8c2a76060e6f07c41067d6cc463d1f7c8d9"
	if got := hex.EncodeToString(c.msgCloseCC51(time.Unix(0x01020304, 0))); got != want {
		t.Fatalf("frame = %s, want %s", got, want)
	}
}

func TestCloseCC51NotifiesOnce(t *testing.T) {
	peer, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	local, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	c := &DTLSConn{
		conn: local, addr: peer.LocalAddr().(*net.UDPAddr), ctx: ctx, cancel: cancel,
		isCC51: true, uid: "ABCDEFGHIJKLMNOPQRST", authKey: "12345678", sid: []byte{1, 2, 3, 4, 5, 6, 7, 8},
	}
	if err = c.Close(); err != nil {
		t.Fatal(err)
	}
	if err = c.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	buf := make([]byte, 256)
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	for range 3 {
		n, _, err := peer.ReadFromUDP(buf)
		if err != nil || n != keepaliveSizeCC51 || buf[5] != 0x13 || string(buf[20:28]) != string(c.sid) {
			t.Fatalf("close notify: n=%d err=%v", n, err)
		}
	}
	_ = peer.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	if _, _, err = peer.ReadFromUDP(buf); err == nil {
		t.Fatal("second Close sent another notify")
	}
}
