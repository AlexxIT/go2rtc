package xnet

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestRequestBodyReadDeadline(t *testing.T) {
	for _, http2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("HTTP2=%t", http2), func(t *testing.T) {
			result := make(chan error, 1)
			s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body := NewRequestBody(w, r)
				defer body.SetReadDeadline(time.Time{})

				if err := body.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
					result <- err
					return
				}
				var b [1]byte
				if _, err := io.ReadFull(body, b[:]); err != nil || b[0] != 'x' {
					result <- fmt.Errorf("first read: %q, %v", b, err)
					return
				}
				if err := body.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
					result <- err
					return
				}
				_, err := body.Read(b[:])
				result <- err
			}))
			s.EnableHTTP2 = http2
			if http2 {
				s.StartTLS()
			} else {
				s.Start()
			}
			defer s.Close()

			rd, wr := io.Pipe()
			defer rd.Close()
			defer wr.Close()
			client := s.Client()
			client.Timeout = 5 * time.Second
			done := make(chan struct{})
			go func() {
				defer close(done)
				res, err := client.Post(s.URL, "application/octet-stream", rd)
				if err == nil {
					_ = res.Body.Close()
				}
			}()
			go func() { _, _ = wr.Write([]byte("x")) }()

			select {
			case err := <-result:
				if !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Errorf("read error: %v, want deadline exceeded", err)
				}
			case <-time.After(5 * time.Second):
				t.Error("read deadline did not interrupt the handler")
			}
			_ = wr.Close()
			<-done
		})
	}
}

// testListener returns errs from Accept, one per call, then conn.
type testListener struct {
	net.Listener
	errs []error
	conn net.Conn
}

func (l *testListener) Accept() (net.Conn, error) {
	if len(l.errs) > 0 {
		err := l.errs[0]
		l.errs = l.errs[1:]
		return nil, err
	}
	return l.conn, nil
}

func TestAcceptRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, peer := net.Pipe()
		defer conn.Close()
		defer peer.Close()

		emfile := &net.OpError{Op: "accept", Net: "tcp", Err: os.NewSyscallError("accept4", syscall.EMFILE)}
		ln := &testListener{errs: []error{emfile, emfile, emfile}, conn: conn}

		var errs []error
		start := time.Now()
		got, err := Accept(ln, func(err error) { errs = append(errs, err) })
		if err != nil || got != conn {
			t.Fatalf("Accept() = %v, %v, want the connection after the errors", got, err)
		}
		if len(errs) != 3 || !errors.Is(errs[0], syscall.EMFILE) {
			t.Fatalf("onError got %v, want three EMFILE errors", errs)
		}
		// Pauses of 5, 10 and 20 ms, as in net/http.
		if d := time.Since(start); d != 35*time.Millisecond {
			t.Fatalf("Accept waited %s, want 35ms", d)
		}
	})
}

func TestAcceptClosed(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()

	_, err = Accept(ln, func(err error) { t.Errorf("onError(%v) for a closed listener", err) })
	if !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Accept() error = %v, want net.ErrClosed", err)
	}
}
