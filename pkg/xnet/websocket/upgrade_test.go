package websocket

import (
	"bufio"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

type hijackWriter struct {
	header http.Header
	conn   net.Conn
	rw     *bufio.ReadWriter
	status int
}

func (w *hijackWriter) Header() http.Header {
	return w.header
}

func (w *hijackWriter) WriteHeader(code int) {
	w.status = code
}

func (w *hijackWriter) Write(p []byte) (int, error) {
	return len(p), nil
}

func (w *hijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.conn, w.rw, nil
}

func TestUpgradeAndDefaultOrigin(t *testing.T) {
	server, peer := net.Pipe()
	setTestDeadline(t, server, peer)
	defer peer.Close()
	w := &hijackWriter{header: make(http.Header), conn: server, rw: bufio.NewReadWriter(bufio.NewReader(server), bufio.NewWriter(server))}
	req := httptest.NewRequest(http.MethodGet, "http://camera.test/ws", nil)
	req.Header.Set("Connection", "keep-alive, Upgrade")
	req.Header.Set("Upgrade", "WebSocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	req.Header.Set("Origin", "http://camera.test")
	type result struct {
		c   *Conn
		err error
	}
	done := make(chan result, 1)
	go func() {
		conn, err := Upgrade(w, req, nil)
		done <- result{conn, err}
	}()
	res, err := http.ReadResponse(bufio.NewReader(peer), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusSwitchingProtocols || res.Header.Get("Sec-WebSocket-Accept") != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("bad handshake: %v", res)
	}
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	defer r.c.Close()
	wrote := make(chan error, 1)
	go func() {
		_, err := peer.Write(frame(true, BinaryMessage, []byte("ok"), true))
		wrote <- err
	}()
	kind, p, err := r.c.ReadMessage()
	if writeErr := <-wrote; writeErr != nil {
		t.Fatal(writeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if kind != BinaryMessage || string(p) != "ok" {
		t.Fatalf("got %d %q", kind, p)
	}
}

func TestUpgradeRejectsCrossOrigin(t *testing.T) {
	server, peer := net.Pipe()
	setTestDeadline(t, server, peer)
	defer server.Close()
	defer peer.Close()
	w := &hijackWriter{header: make(http.Header), conn: server, rw: bufio.NewReadWriter(bufio.NewReader(server), bufio.NewWriter(server))}
	req := httptest.NewRequest(http.MethodGet, "http://camera.test/ws", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	req.Header.Set("Origin", "http://attacker.test")
	if _, err := Upgrade(w, req, nil); err == nil || w.status != http.StatusForbidden {
		t.Fatalf("expected origin rejection, status=%d err=%v", w.status, err)
	}
}
