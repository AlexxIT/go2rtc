package xnet

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestDefaultPort(t *testing.T) {
	for scheme, want := range map[string]string{
		"http": "80", "https": "443", "httpx": "443",
		"rtsp": "554", "rtsps": "554", "rtspx": "554",
		"rtmp": "1935", "rtmps": "443", "rtmpx": "443",
		"unknown": "",
	} {
		u, _ := url.Parse(scheme + "://[::1]")
		if got := defaultPort(u); got != want {
			t.Errorf("%s: %s, want %s", scheme, got, want)
		}
		if want != "" {
			u.Host = "[::1]:12345"
			if got := defaultPort(u); got != "12345" {
				t.Errorf("%s: explicit port = %s", scheme, got)
			}
		}
	}
}

func TestDialIPv6(t *testing.T) {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skip(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			defer conn.Close()
			_, _ = io.WriteString(conn, "ok")
		}
	}()

	u, _ := url.Parse("rtsp://" + ln.Addr().String())
	conn, err := Dial(u, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	b, err := io.ReadAll(conn)
	if err != nil || string(b) != "ok" {
		t.Fatalf("read = %q, %v", b, err)
	}
}

func TestDialTLSHandshakeTimeout(t *testing.T) {
	for _, scheme := range []string{"rtspx", "rtsps"} {
		t.Run(scheme, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			done := make(chan error, 1)
			go func() {
				conn, err := ln.Accept()
				if err == nil {
					defer conn.Close()
					_ = conn.SetReadDeadline(time.Now().Add(time.Second))
					_, err = io.Copy(io.Discard, conn)
				}
				done <- err
			}()

			u, _ := url.Parse(scheme + "://" + ln.Addr().String())
			conn, err := Dial(u, 100*time.Millisecond)
			if err == nil {
				_ = conn.Close()
				t.Fatal("unexpected handshake success")
			}
			var e net.Error
			if !errors.As(err, &e) || !e.Timeout() {
				t.Fatalf("expected timeout, got %v", err)
			}
			if u.Scheme != scheme {
				t.Fatal("URL was modified")
			}
			select {
			case err = <-done:
				if err != nil {
					t.Fatalf("socket was not closed: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("socket was not closed")
			}
		})
	}
}

func TestDialTLSDeadlineClearedAfterHandshake(t *testing.T) {
	// Reuse the standard test certificate for a raw TLS connection.
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	cert := srv.TLS.Certificates[0]
	srv.Close()

	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	const timeout = 500 * time.Millisecond

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		if err = conn.(*tls.Conn).Handshake(); err != nil {
			return
		}

		// The connection must remain usable after the original dial timeout.
		time.Sleep(2 * timeout)
		_, _ = io.WriteString(conn, "x")
	}()

	u, _ := url.Parse("rtspx://" + ln.Addr().String())
	conn, err := Dial(u, timeout)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	// Do not set another deadline: that would hide a leftover dial deadline.
	var b [1]byte
	if _, err = io.ReadFull(conn, b[:]); err != nil || b[0] != 'x' {
		t.Fatalf("read = %q, %v", b, err)
	}
}

func TestDialContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	u, _ := url.Parse("http://127.0.0.1:80")
	conn, err := DialContext(ctx, u, time.Second)
	if err == nil {
		_ = conn.Close()
		t.Fatal("unexpected connection success")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
}
