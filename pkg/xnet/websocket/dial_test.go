package websocket

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestDialerHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/ws?q=1" ||
			!reflect.DeepEqual(r.Header.Values("X-Test"), []string{"one", "two"}) ||
			r.Header.Get("Sec-WebSocket-Protocol") != "binary, rtsp.onvif.org" ||
			r.Header.Get("Authorization") != "Bearer token" ||
			r.Header.Get("Proxy-Authorization") != "" ||
			r.Header.Get("Sec-WebSocket-Version") != websocketVersion ||
			r.Header.Get("Sec-WebSocket-Key") == "caller-key" {
			http.Error(w, "unexpected handshake request", http.StatusBadRequest)
			return
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		response := fmt.Sprintf("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: %s\r\nSec-WebSocket-Protocol: rtsp.onvif.org\r\n\r\n", acceptKey(r.Header.Get("Sec-WebSocket-Key")))
		_, _ = conn.Write(append([]byte(response), frame(true, BinaryMessage, []byte("data"), false)...))
	}))
	defer server.Close()

	header := http.Header{
		"X-Test":                 {"one", "two"},
		"Sec-Websocket-Protocol": {"binary, rtsp.onvif.org"},
		"Authorization":          {"Bearer token"},
		"Proxy-Authorization":    {"Basic secret"},
		"sec-websocket-key":      {"caller-key"},
		"sec-websocket-version":  {"12"},
	}
	original := header.Clone()
	dialer := Dialer{Header: header}
	ws, err := dialer.Dial("ws" + strings.TrimPrefix(server.URL, "http") + "/ws?q=1")
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	if !reflect.DeepEqual(header, original) {
		t.Fatal("Dial modified the caller's headers")
	}
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	stream := ws.BinaryStream()
	var p [4]byte
	n, err := io.ReadFull(stream, p[:])
	if err != nil || string(p[:n]) != "data" {
		t.Fatalf("Read = %q, %v", p[:n], err)
	}
}

func TestDialerTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	dialer := Dialer{Timeout: 100 * time.Millisecond}
	ws, err := dialer.Dial(server.URL)
	if err == nil {
		_ = ws.Close()
		t.Fatal("expected handshake timeout")
	}
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("expected timeout, got %v", err)
	}
}

func TestDialerTimeoutDoesNotLimitStream(t *testing.T) {
	release := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		select {
		case <-release:
			_ = ws.WriteMessage(BinaryMessage, []byte("data"))
		case <-time.After(3 * time.Second):
		}
	}))
	defer server.Close()
	dialer := Dialer{Timeout: 200 * time.Millisecond}
	ws, err := dialer.Dial(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	stream := ws.BinaryStream()
	// Read after the original handshake deadline has expired. Do not set
	// another read deadline, which would hide a stale handshake deadline.
	time.Sleep(dialer.Timeout)
	release <- struct{}{}
	var p [4]byte
	if _, err := io.ReadFull(stream, p[:]); err != nil || string(p[:]) != "data" {
		t.Fatalf("Read = %q, %v", p, err)
	}
}

func TestDialRejectsInvalidURL(t *testing.T) {
	for _, address := range []string{"", "://", "ftp://camera.invalid"} {
		if ws, err := Dial(address); err == nil {
			_ = ws.Close()
			t.Fatalf("accepted invalid address %q", address)
		}
	}
}

func TestBinaryStreamPreservesMessageLimit(t *testing.T) {
	for _, limit := range []int{8, -1} {
		ws := newConn(&discardConn{}, nil, true)
		ws.MaxMessageBytes = limit
		_ = ws.BinaryStream()
		if ws.MaxMessageBytes != limit {
			t.Fatalf("limit = %d, want %d", ws.MaxMessageBytes, limit)
		}
	}
}
