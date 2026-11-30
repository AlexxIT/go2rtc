package mqtt

import (
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"syscall"
	"testing"
	"time"
)

func TestDial(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err = listener.SetDeadline(time.Now().Add(testDeadline)); err != nil {
		t.Fatal(err)
	}

	conn, err := Dial(listener.Addr().String(), false, time.Second)
	skipDeniedLoopback(t, err)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	peer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
}

func TestDialTLSHandshakeTimeout(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err = listener.SetDeadline(time.Now().Add(testDeadline)); err != nil {
		t.Fatal(err)
	}
	probe, err := Dial(listener.Addr().String(), false, time.Second)
	skipDeniedLoopback(t, err)
	if err != nil {
		t.Fatal(err)
	}
	_ = probe.Close()
	peer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	_ = peer.Close()

	result := startAsync(func() error {
		conn, err := Dial(listener.Addr().String(), true, 200*time.Millisecond)
		if conn != nil {
			_ = conn.Close()
		}
		return err
	})
	peer, err = listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if err = peer.SetReadDeadline(time.Now().Add(testDeadline)); err != nil {
		t.Fatal(err)
	}

	// The TCP server leaves the TLS ClientHello unanswered.
	var header [5]byte
	if _, err = io.ReadFull(peer, header[:]); err != nil {
		t.Fatal(err)
	}
	var netErr net.Error
	if err = await(t, result); !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("Dial error: %v, want a TLS handshake timeout", err)
	}
	if _, err = io.Copy(io.Discard, peer); err != nil {
		t.Fatalf("read after handshake timeout: %v", err)
	}
}

func TestDialFailure(t *testing.T) {
	for _, secure := range []bool{false, true} {
		conn, err := Dial("missing-port", secure, time.Second)
		if conn != nil || err == nil {
			t.Fatalf("Dial(secure=%v) = %v, %v; want nil connection and error", secure, conn, err)
		}
	}
}

func skipDeniedLoopback(t *testing.T, err error) {
	t.Helper()
	const wsaeacces = syscall.Errno(10013)
	if errors.Is(err, os.ErrPermission) || runtime.GOOS == "windows" && errors.Is(err, wsaeacces) {
		t.Skipf("loopback connections unavailable: %v", err)
	}
}
