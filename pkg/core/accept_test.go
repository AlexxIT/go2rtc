package core

import (
	"errors"
	"net"
	"syscall"
	"testing"
)

type failingListener struct {
	net.Listener
	failures int
}

func (l *failingListener) Accept() (net.Conn, error) {
	if l.failures > 0 {
		l.failures--
		return nil, &net.OpError{Op: "accept", Net: "tcp", Err: syscall.EMFILE}
	}
	return l.Listener.Accept()
}

func TestAcceptRetries(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	var reported []error
	conn, err := Accept(&failingListener{Listener: ln, failures: 3}, func(err error) {
		reported = append(reported, err)
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()

	if len(reported) != 3 || !errors.Is(reported[0], syscall.EMFILE) {
		t.Fatalf("reported %v, want three EMFILE errors", reported)
	}
}

func TestAcceptStopsWhenClosed(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()

	if _, err = Accept(ln, nil); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("err = %v, want net.ErrClosed", err)
	}
}
