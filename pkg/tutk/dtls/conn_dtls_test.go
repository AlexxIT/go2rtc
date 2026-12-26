package dtls

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/tutk"
	"github.com/pion/dtls/v3"
)

// dtlsPair connects a DTLS client and server through in-memory channels.
func dtlsPair(t *testing.T, ctx context.Context) (client, server *dtls.Conn) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	hsCtx, stopHandshake := context.WithTimeout(ctx, 5*time.Second)
	defer stopHandshake()

	psk := DerivePSK("test")
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	toClient := make(chan []byte, 1024)
	toServer := make(chan []byte, 1024)
	forward := func(ch chan []byte) func([]byte, uint8) error {
		return func(b []byte, _ uint8) error {
			select {
			case ch <- append([]byte(nil), b...):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}

	// Stand in for the camera: a server offering the client's custom suite.
	adapter := &channelAdapter{ctx: ctx, addr: addr, writeFn: forward(toClient), readChan: toServer}
	server, err := dtls.Server(adapter, addr, buildDTLSConfig(psk, false))
	if err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 1)
	done := make(chan struct{})
	t.Cleanup(func() {
		cancel() // unblock channel reads and writes before closing either peer
		<-done
		_ = server.Close()
		if client != nil {
			_ = client.Close()
		}
	})
	go func() {
		defer close(done)
		errs <- server.HandshakeContext(hsCtx)
	}()

	// NewDTLSClient has its own five-second handshake timeout. Keep the
	// transport context alive after the handshake has completed.
	client, err = NewDTLSClient(ctx, iotcChannelMain, addr, forward(toServer), toClient, psk)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-errs:
		if err != nil {
			t.Fatal(err)
		}
	case <-hsCtx.Done():
		t.Fatal(hsCtx.Err())
	}
	return client, server
}

// Close clears clientConn while the ACK ticker started by AVClientStart is
// still running. Run with -race: the ticker must not read the field unlocked.
func TestCloseWhileAckTickerRunning(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	client, server := dtlsPair(t, ctx)
	acks := make(chan struct{}, 2)
	readerDone := make(chan struct{})
	t.Cleanup(func() {
		_ = server.Close()
		<-readerDone
	})
	go func() {
		defer close(readerDone)
		buf := make([]byte, 2048)
		for {
			n, err := server.Read(buf)
			if err != nil {
				return
			}
			if n >= 2 && binary.LittleEndian.Uint16(buf) == magicACK {
				select {
				case acks <- struct{}{}:
				default:
				}
			}
		}
	}()

	udp, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = udp.Close() })

	connCtx, connCancel := context.WithCancel(ctx)
	c := &DTLSConn{
		conn:       udp,
		ctx:        connCtx,
		cancel:     connCancel,
		clientConn: client,
		rawCmd:     make(chan []byte, 1),
	}

	t.Cleanup(func() {
		if c.getClientConn() != nil {
			_ = c.Close()
		}
	})

	resp := make([]byte, 32)
	binary.LittleEndian.PutUint16(resp, magicAVLoginResp)
	c.rawCmd <- resp

	if err := c.AVClientStart(time.Second); err != nil {
		t.Fatal(err)
	}

	// Wait for the initial ACK and at least one ACK from the ticker.
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for range 2 {
		select {
		case <-acks:
		case <-timer.C:
			t.Fatal("ACK ticker did not send a packet")
		}
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if got := c.getClientConn(); got != nil {
		t.Fatalf("c.getClientConn() = %v, want nil", got)
	}
}

// Messages must reach the camera in the order of their sequence numbers, even
// when several goroutines send at once.
func TestMessagesSentInSequenceOrder(t *testing.T) {
	const senders, perSender = 4, 2000

	client, server := dtlsPair(t, context.Background())
	c := &DTLSConn{clientConn: client}

	errs := make(chan error, senders)
	for range senders {
		go func() {
			for range perSender {
				if err := c.WriteIOCtrl([]byte("test")); err != nil {
					errs <- err
					return
				}
			}
			errs <- nil
		}()
	}

	_ = server.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 2048)
	outOfOrder := 0
	for want := range uint32(senders * perSender) {
		if _, err := server.Read(buf); err != nil {
			t.Fatal(err)
		}
		if binary.LittleEndian.Uint32(buf[4:]) != want {
			outOfOrder++
		}
	}
	for range senders {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if outOfOrder > 0 {
		t.Fatalf("%d of %d messages out of order", outOfOrder, senders*perSender)
	}
}

// A command whose first write fails must still be resent.
func TestWriteAndWaitIOCtrlRetriesFailedWrite(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	client, server := dtlsPair(t, ctx)
	c := &DTLSConn{ctx: ctx, clientConn: client, rawCmd: make(chan []byte, 1)}

	if err := client.SetWriteDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	restore := time.AfterFunc(500*time.Millisecond, func() {
		_ = client.SetWriteDeadline(time.Time{})
	})
	defer restore.Stop()

	// The camera answers the first command it receives.
	go func() {
		if _, err := server.Read(make([]byte, 2048)); err == nil {
			c.rawCmd <- []byte("answer")
		}
	}()

	match := func(b []byte) bool { return string(b) == "answer" }
	if _, err := c.WriteAndWaitIOCtrl([]byte("test"), match, 3*time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestAVRecvFrameDataHonorsDeadline(t *testing.T) {
	conn := newRecvDeadlineTestConn(t)
	if err := conn.SetDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}

	checkRecvFrameError(t, conn, os.ErrDeadlineExceeded)
}

func TestAVRecvFrameDataExpiredDeadline(t *testing.T) {
	conn := newRecvDeadlineTestConn(t)
	if err := conn.SetDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}

	checkRecvFrameError(t, conn, os.ErrDeadlineExceeded)
}

func TestAVRecvFrameDataClearDeadline(t *testing.T) {
	conn := newRecvDeadlineTestConn(t)
	if err := conn.SetDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	if ns := conn.recvDeadline.Load(); ns != 0 {
		t.Fatalf("deadline not cleared: %d", ns)
	}

	conn.cancel()
	checkRecvFrameError(t, conn, io.EOF)
}

func TestAVRecvFrameDataCanceled(t *testing.T) {
	conn := newRecvDeadlineTestConn(t)
	if err := conn.SetDeadline(time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	conn.cancel()
	checkRecvFrameError(t, conn, io.EOF)
}

func newRecvDeadlineTestConn(t *testing.T) *DTLSConn {
	t.Helper()

	udp, err := net.ListenUDP("udp", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = udp.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	return &DTLSConn{
		conn:   udp,
		frames: tutk.NewFrameHandler(false),
		ctx:    ctx,
		cancel: cancel,
	}
}

func checkRecvFrameError(t *testing.T, conn *DTLSConn, want error) {
	t.Helper()

	done := make(chan error, 1)
	go func() {
		_, err := conn.AVRecvFrameData()
		done <- err
	}()

	select {
	case err := <-done:
		if !errors.Is(err, want) {
			t.Fatalf("got error %v, want %v", err, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("AVRecvFrameData is still blocked")
	}
}
