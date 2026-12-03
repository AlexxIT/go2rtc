package xnet

import (
	"context"
	"errors"
	"io"
	"net"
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

	u, _ := url.Parse("rtspx://" + ln.Addr().String())
	conn, err := Dial(u, 100*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		t.Fatal("unexpected handshake success")
	}
	var e net.Error
	if !errors.As(err, &e) || !e.Timeout() {
		t.Fatalf("expected timeout, got %v", err)
	}
	if u.Scheme != "rtspx" {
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
