package xnet

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestResolveTimeout(t *testing.T) {
	for _, tt := range []struct {
		value, want time.Duration
	}{
		{0, core.ConnDialTimeout},
		{time.Second, time.Second},
		{-1, 0},
	} {
		if got := resolveTimeout(tt.value); got != tt.want {
			t.Errorf("resolveTimeout(%v) = %v, want %v", tt.value, got, tt.want)
		}
	}
}

func TestClientDialTimeout(t *testing.T) {
	// Accept TCP without responding to the TLS handshake.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, _ := ln.Accept()
		accepted <- conn
	}()
	defer func() {
		_ = ln.Close()
		if conn := <-accepted; conn != nil {
			_ = conn.Close()
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+ln.Addr().String(), nil)
	client := Client{DialTimeout: 100 * time.Millisecond}
	_, err = client.Do(req)
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() || ctx.Err() != nil {
		t.Fatalf("expected TLS handshake timeout, got %v (context: %v)", err, ctx.Err())
	}
}

func TestClientHandshakeTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	client := Client{HandshakeTimeout: 100 * time.Millisecond}
	_, err := client.Do(req)
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() || ctx.Err() != nil {
		t.Fatalf("expected HTTP exchange timeout, got %v (context: %v)", err, ctx.Err())
	}
}

func TestClientHandshakeTimeoutDoesNotLimitBody(t *testing.T) {
	// The server sends headers immediately, then waits for the client to
	// release the body after the original exchange deadline has expired.
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "4")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-release:
			_, _ = io.WriteString(w, "data")
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	client := Client{HandshakeTimeout: 200 * time.Millisecond}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	time.Sleep(client.HandshakeTimeout)
	close(release)
	body, err := io.ReadAll(res.Body)
	if err != nil || string(body) != "data" {
		t.Fatalf("body = %q, %v", body, err)
	}
}

func TestClientDisabledTimeoutHonorsContext(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	client := Client{DialTimeout: -1, HandshakeTimeout: -1}
	_, err := client.Do(req)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context deadline, got %v", err)
	}
}

func TestDefaultClient(t *testing.T) {
	// Both package-level functions must use the configured default client.
	previous := DefaultClient
	DefaultClient = &Client{HandshakeTimeout: 100 * time.Millisecond}
	t.Cleanup(func() { DefaultClient = previous })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()

	for _, open := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
		var err error
		if open {
			_, _, err = Open(req)
		} else {
			_, err = Do(req)
		}
		var timeout net.Error
		if !errors.As(err, &timeout) || !timeout.Timeout() || ctx.Err() != nil {
			cancel()
			t.Fatalf("open=%v: expected HTTP exchange timeout, got %v", open, err)
		}
		cancel()
	}
}
