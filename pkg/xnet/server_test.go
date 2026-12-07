package xnet

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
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
