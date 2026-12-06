package baichuan

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

type shortTransport struct {
	bytes.Buffer
	step int
}

type failingTransport struct {
	closed chan struct{}
	once   sync.Once
}

func (t *failingTransport) Read([]byte) (int, error) {
	<-t.closed
	return 0, io.EOF
}

func (t *failingTransport) Write([]byte) (int, error)        { return 1, io.ErrUnexpectedEOF }
func (t *failingTransport) SetWriteDeadline(time.Time) error { return nil }
func (t *failingTransport) Close() error {
	t.once.Do(func() { close(t.closed) })
	return nil
}

type delayedCloseTransport struct {
	transport
	closing  chan struct{}
	release  chan struct{}
	closeErr error
}

func (t *delayedCloseTransport) Close() error {
	close(t.closing)
	<-t.release
	_ = t.transport.Close()
	return t.closeErr
}

func (t *shortTransport) Write(b []byte) (int, error) {
	if len(b) > t.step {
		b = b[:t.step]
	}
	return t.Buffer.Write(b)
}

func (t *shortTransport) SetWriteDeadline(time.Time) error { return nil }
func (t *shortTransport) Close() error                     { return nil }

func TestWriteFullHandlesShortWrites(t *testing.T) {
	conn := &shortTransport{step: 2}
	requireNoError(t, writeFull(context.Background(), conn, time.Second, []byte("abcdef")))
	if actual := conn.String(); actual != "abcdef" {
		t.Fatalf("unexpected payload: %s", actual)
	}
}

func TestClientCloseInterruptsFrameRead(t *testing.T) {
	conn, peer := net.Pipe()
	defer peer.Close()
	client := newClient(context.Background(), Config{}, conn)
	done := make(chan error, 1)
	go func() { done <- client.Close() }()
	select {
	case err := <-done:
		requireNoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("client close did not interrupt frame read")
	}
}

func TestClientTransportClosedWaitsForClose(t *testing.T) {
	conn, peer := net.Pipe()
	defer peer.Close()
	closeErr := errors.New("transport close failed")
	delayed := &delayedCloseTransport{
		transport: conn, closing: make(chan struct{}), release: make(chan struct{}, 1), closeErr: closeErr,
	}
	defer close(delayed.release)
	client := newClient(context.Background(), Config{}, delayed)
	result := make(chan error, 1)
	go func() { result <- client.Close() }()

	select {
	case <-delayed.closing:
	case <-time.After(time.Second):
		t.Fatal("transport close did not start")
	}
	select {
	case <-client.Done():
		if err := client.Err(); !errors.Is(err, context.Canceled) {
			t.Fatalf("client shutdown error = %v", err)
		}
	default:
		t.Fatal("client Done remained open during transport close")
	}
	select {
	case <-client.TransportClosed():
		t.Fatal("TransportClosed signaled before transport close returned")
	default:
	}

	delayed.release <- struct{}{}
	select {
	case <-client.TransportClosed():
	case <-time.After(time.Second):
		t.Fatal("TransportClosed did not signal after transport close returned")
	}
	select {
	case err := <-result:
		if !errors.Is(err, closeErr) {
			t.Fatalf("client close error = %v, want %v", err, closeErr)
		}
	case <-time.After(time.Second):
		t.Fatal("client Close did not return")
	}
}

func TestClientPartialWriteShutsDown(t *testing.T) {
	cfg, err := NewConfig("camera.local", "admin", "password").normalized()
	requireNoError(t, err)
	client := newClient(context.Background(), cfg, &failingTransport{closed: make(chan struct{})})
	_, err = client.roundTrip(context.Background(), request{command: commandPing, class: classOffset})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("unexpected write error: %v", err)
	}
	select {
	case <-client.Done():
	default:
		t.Fatal("client remained active after partial write")
	}
	client.wg.Wait()
}
