package websocket

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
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

func TestSubprotocolSelectionIsCaseSensitive(t *testing.T) {
	header := make(http.Header)
	header.Set("Connection", "keep-alive, Upgrade")
	header.Set("Upgrade", "websocket")
	header.Set("Sec-WebSocket-Accept", acceptKey("dGhlIHNhbXBsZSBub25jZQ=="))
	header.Set("Sec-WebSocket-Protocol", "binary")
	res := &http.Response{
		StatusCode: http.StatusSwitchingProtocols,
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header:     header,
	}
	if err := validateHandshake(res, "dGhlIHNhbXBsZSBub25jZQ==", []string{"Binary"}); err == nil {
		t.Fatal("accepted a subprotocol with different case")
	}
	header.Del("Sec-WebSocket-Protocol")
	if err := validateHandshake(res, "dGhlIHNhbXBsZSBub25jZQ==", []string{"Binary"}); err != nil {
		t.Fatalf("server may omit subprotocol selection: %v", err)
	}
}

// Exercise the public client, including xnet's HTTP parser and TLS policy,
// rather than passing a prebuilt reader directly to newConn.
func TestDialWSAndWSSBufferedFrame(t *testing.T) {
	for _, scheme := range []string{"ws", "wss"} {
		t.Run(scheme, func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

				// Send the upgrade response and first frame in one write.
				accept := acceptKey(r.Header.Get("Sec-WebSocket-Key"))
				response := fmt.Sprintf("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept)
				_, _ = conn.Write(append([]byte(response), frame(true, BinaryMessage, []byte("buffered"), false)...))
			})

			var server *httptest.Server
			if scheme == "wss" {
				server = httptest.NewTLSServer(handler)
			} else {
				server = httptest.NewServer(handler)
			}
			defer server.Close()

			u, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			u.Scheme = scheme
			conn, err := Dial(u.String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err = conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			kind, message, err := conn.ReadMessage()
			if err != nil || kind != BinaryMessage || string(message) != "buffered" {
				t.Fatalf("ReadMessage = %d %q, %v", kind, message, err)
			}
		})
	}
}

// Camera streams must authenticate only after a challenge and keep the
// binary subprotocol offer on the authenticated upgrade request.
func TestBinaryStreamDigestAuthentication(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestNumber := requests.Add(1)
		if requestNumber == 1 && r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="test", nonce="nonce", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Digest ") {
			http.Error(w, "invalid Authorization", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Sec-WebSocket-Protocol") != "binary" {
			http.Error(w, "missing binary subprotocol", http.StatusBadRequest)
			return
		}
		conn, err := Upgrade(w, r, nil)
		if err == nil {
			_ = conn.Close()
		}
	}))
	defer server.Close()
	timeout := time.AfterFunc(3*time.Second, func() {
		server.CloseClientConnections()
		_ = server.Listener.Close()
	})
	defer timeout.Stop()
	address := strings.Replace(server.URL, "http://", "ws://user:pass@", 1)
	dialer := Dialer{Header: http.Header{
		"Sec-WebSocket-Protocol": {"binary"},
	}}
	ws, err := dialer.Dial(address)
	if err != nil {
		t.Fatal(err)
	}
	conn := ws.BinaryStream()
	_ = conn.Close()
	if got := requests.Load(); got != 2 {
		t.Fatalf("request count = %d, want 2", got)
	}
}
