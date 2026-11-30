package websocket

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/tcp"
)

func frame(fin bool, op byte, p []byte, masked bool) []byte {
	h := []byte{op, byte(len(p))}
	if fin {
		h[0] |= 0x80
	}

	if len(p) >= 126 {
		panic("test helper only handles short frames")
	}

	if masked {
		h[1] |= 0x80
		key := []byte{1, 2, 3, 4}
		h = append(h, key...)
		for i, v := range p {
			h = append(h, v^key[i&3])
		}
	} else {
		h = append(h, p...)
	}

	return h
}

func setTestDeadline(t *testing.T, conns ...net.Conn) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for _, conn := range conns {
		if err := conn.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadFragmentedAndPing(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	setTestDeadline(t, a, b)
	c := newConn(a, nil, true)
	c.MaxMessageBytes = 5
	go func() {
		defer b.Close()
		_, _ = b.Write(frame(false, TextMessage, []byte("hel"), false))
		_, _ = b.Write(frame(true, pingMessage, []byte("p"), false))
		var h [2]byte
		_, _ = io.ReadFull(b, h[:])
		var k [4]byte
		_, _ = io.ReadFull(b, k[:])
		var p [1]byte
		_, _ = io.ReadFull(b, p[:])
		_, _ = b.Write(frame(true, 0, []byte("lo"), false))
	}()
	kind, p, err := c.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if kind != TextMessage || string(p) != "hello" {
		t.Fatalf("got %d %q", kind, p)
	}
}

func TestRejectInvalidFramesBeforePayloadAllocation(t *testing.T) {
	oversized := make([]byte, 10)
	oversized[0], oversized[1] = 0x82, 127
	binary.BigEndian.PutUint64(oversized[2:], maxMessageSize+1)
	overflow := append([]byte{0x82, 127}, make([]byte, 8)...)
	overflow[2] = 0x80
	for name, wire := range map[string][]byte{
		"reserved bits":           {0xc2, 0},
		"noncanonical length":     {0x82, 126, 0, 125},
		"invalid text UTF-8":      {0x81, 1, 0xff},
		"unexpected continuation": {0x80, 0},
		"wrong mask direction":    {0x82, 0x80, 1, 2, 3, 4},
		"oversized length":        oversized,
		"overflow length":         overflow,
	} {
		t.Run(name, func(t *testing.T) {
			a, b := net.Pipe()
			setTestDeadline(t, a, b)
			c := newConn(a, nil, true)
			go func() {
				_, _ = b.Write(wire)
				_ = b.Close()
			}()
			if _, _, err := c.ReadMessage(); err == nil {
				t.Fatal("expected invalid frame error")
			}
			_ = c.Close()
		})
	}
}

func TestProtocolViolationSendsCloseCode(t *testing.T) {
	raw := &recordConn{}
	c := newConn(raw, bufio.NewReader(bytes.NewReader([]byte{0xc2, 0})), false)
	if _, _, err := c.ReadMessage(); err == nil {
		t.Fatal("expected protocol error")
	}
	got := raw.Bytes()
	if len(got) < 4 || !bytes.Equal(got[:4], []byte{0x88, byte(len(got) - 2), 0x03, 0xea}) {
		t.Fatalf("close frame = %x, want a close frame with code 1002", got)
	}
}

func TestReadFrameLengthPreservesTransportError(t *testing.T) {
	readErr := errors.New("frame length read failed")
	reader := bufio.NewReader(io.MultiReader(bytes.NewReader([]byte{0x82, 126}), errorReader{readErr}))
	raw := &recordConn{}
	conn := newConn(raw, reader, true)
	_, _, err := conn.ReadMessage()
	if !errors.Is(err, readErr) {
		t.Fatalf("ReadMessage error = %v, want %v", err, readErr)
	}
	if got := raw.Bytes(); len(got) != 0 {
		t.Fatalf("transport read error sent a protocol close frame: %x", got)
	}
}

func TestReadFrameLengthPreservesDeadlineError(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	conn := newConn(client, nil, true)
	if err := conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = peer.Write([]byte{0x82, 126}) }()
	_, _, err := conn.ReadMessage()
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("ReadMessage error = %v, want timeout", err)
	}
}

func TestReadLimitCanBeConfigured(t *testing.T) {
	conn := newConn(&discardConn{}, bufio.NewReader(bytes.NewReader(frame(true, BinaryMessage, []byte("large"), false))), true)
	conn.MaxMessageBytes = 4
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("expected read limit error")
	}
	_ = conn.Close()

	var wire [10]byte
	wire[0], wire[1] = 0x82, 127
	binary.BigEndian.PutUint64(wire[2:], maxMessageSize+1)
	conn = newConn(&discardConn{}, bufio.NewReader(bytes.NewReader(wire[:])), true)
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("zero value should use the default message limit")
	}
	_ = conn.Close()

	conn = newConn(&discardConn{}, bufio.NewReader(bytes.NewReader(frame(true, BinaryMessage, []byte("large"), false))), true)
	conn.MaxMessageBytes = -1
	if _, message, err := conn.ReadMessage(); err != nil || string(message) != "large" {
		t.Fatalf("ReadMessage with disabled limit = %q, %v", message, err)
	}
	_ = conn.Close()
}

func TestStreamAdapterRejectsOversizedMessage(t *testing.T) {
	var wire [10]byte
	wire[0], wire[1] = 0x82, 127
	binary.BigEndian.PutUint64(wire[2:], streamReadLimit+1)
	ws := newConn(&discardConn{}, bufio.NewReader(bytes.NewReader(wire[:])), true)
	stream := newStreamConn(ws).(*streamConn)
	if got := ws.MaxMessageBytes; got != streamReadLimit {
		t.Fatalf("stream read limit = %d, want %d", got, streamReadLimit)
	}

	if _, err := stream.Read(make([]byte, 1)); err == nil {
		t.Fatal("expected oversized stream message to fail")
	}
}

func TestStreamAdapterReadsBeforeFrameEnds(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	setTestDeadline(t, a, b)
	stream := newStreamConn(newConn(a, nil, true))
	go func() { _, _ = b.Write([]byte{0x82, 3, 'a'}) }()

	var buf [3]byte
	n, err := stream.Read(buf[:])
	if n != 1 || err != nil || buf[0] != 'a' {
		t.Fatalf("Read = %q, %v, want partial payload", buf[:n], err)
	}

	_ = b.Close()
	if _, err := stream.Read(buf[:]); err != io.ErrUnexpectedEOF {
		t.Fatalf("Read after truncated frame = %v, want unexpected EOF", err)
	}
}

func TestStreamAdapterFragmentedLimitAndPing(t *testing.T) {
	wire := frame(false, BinaryMessage, []byte("abc"), true)
	wire = append(wire, frame(true, pingMessage, []byte("p"), true)...)
	wire = append(wire, frame(true, 0, []byte("de"), true)...)
	wire = append(wire, frame(false, BinaryMessage, []byte("fgh"), true)...)
	wire = append(wire, frame(true, 0, []byte("ijk"), true)...)

	raw := &recordConn{}
	ws := newConn(raw, bufio.NewReader(bytes.NewReader(wire)), false)
	stream := newStreamConn(ws)
	ws.MaxMessageBytes = 5

	// Read on an offset inside a masked frame, then across a Ping and a continuation.
	var buf [5]byte
	if _, err := io.ReadFull(stream, buf[:1]); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(stream, buf[1:]); err != nil || string(buf[:]) != "abcde" {
		t.Fatalf("Read = %q, %v", buf, err)
	}

	pong := frame(true, pongMessage, []byte("p"), false)
	if got := raw.Bytes(); !bytes.Equal(got, pong) {
		t.Fatalf("Pong = %x, want %x", got, pong)
	}

	if _, err := io.ReadFull(stream, buf[:3]); err != nil || string(buf[:3]) != "fgh" {
		t.Fatalf("next message = %q, %v", buf[:3], err)
	}
	if n, err := stream.Read(buf[:]); n != 0 || err == nil {
		t.Fatalf("oversized continuation = %d, %v", n, err)
	}

	got := raw.Bytes()[len(pong):]
	if len(got) < 4 || got[0] != 0x88 || binary.BigEndian.Uint16(got[2:4]) != 1009 {
		t.Fatalf("Close = %x, want code 1009", got)
	}
}

func TestCloseUnblocksRead(t *testing.T) {
	a, b := net.Pipe()
	setTestDeadline(t, a, b)
	c := newConn(a, nil, true)
	done := make(chan error, 1)
	go func() {
		_, _, err := c.ReadMessage()
		done <- err
	}()
	_ = c.Close()
	if err := <-done; err == nil {
		t.Fatal("expected read to unblock with error")
	}
	_ = b.Close()
}

func TestCloseUnblocksControlWrite(t *testing.T) {
	conn, peer := net.Pipe()
	ws := newConn(conn, nil, false)
	writeDone := make(chan error, 1)
	go func() { writeDone <- ws.writeControl(pingMessage, []byte("blocked")) }()
	closeDone := make(chan error, 1)
	go func() { closeDone <- ws.Close() }()
	select {
	case <-closeDone:
	case <-time.After(time.Second):
		t.Fatal("Close blocked on a control write")
	}
	select {
	case <-writeDone:
	case <-time.After(time.Second):
		t.Fatal("Close did not unblock the control write")
	}
	_ = peer.Close()
}

func TestReadJSONRequiresCompleteJSON(t *testing.T) {
	for _, message := range []string{"", `{"value":`, `{} {}`} {
		t.Run(fmt.Sprintf("%q", message), func(t *testing.T) {
			a, b := net.Pipe()
			setTestDeadline(t, a, b)
			c := newConn(a, nil, true)
			go func() {
				_, _ = b.Write(frame(true, TextMessage, []byte(message), false))
				_ = b.Close()
			}()
			var value map[string]any
			err := c.ReadJSON(&value)
			var syntaxErr *json.SyntaxError
			if !errors.As(err, &syntaxErr) {
				t.Fatalf("ReadJSON error = %v, want JSON syntax error", err)
			}
			_ = c.Close()
		})
	}
}

func TestControlWriteUsesIndependentDeadline(t *testing.T) {
	a, b := net.Pipe()
	c := newConn(a, nil, false)
	defer b.Close()
	previous := time.Now().Add(-time.Second)
	if err := c.SetWriteDeadline(previous); err != nil {
		t.Fatal(err)
	}
	readDone := make(chan error, 1)
	go func() {
		var frame [6]byte
		_, err := io.ReadFull(b, frame[:])
		readDone <- err
	}()
	if err := c.writeControl(pingMessage, []byte("ping")); err != nil {
		t.Fatal(err)
	}
	if err := <-readDone; err != nil {
		t.Fatal(err)
	}
	if !c.writeLimit.Equal(previous) {
		t.Fatalf("write deadline was not restored: %v", c.writeLimit)
	}
	_ = c.Close()
}

func TestConnCloseOnlyClosesUnderlyingOnce(t *testing.T) {
	raw := &closeCountingConn{}
	c := newConn(raw, nil, true)
	_ = c.Close()
	_ = c.Close()
	if raw.closes != 1 {
		t.Fatalf("connection closed %d times, want 1", raw.closes)
	}
}

func TestPeerCloseClosesUnderlyingConnection(t *testing.T) {
	raw := &closeCountingConn{}
	wire := frame(true, closeMessage, []byte{0x03, 0xe8}, false)
	c := newConn(raw, bufio.NewReader(bytes.NewReader(wire)), true)
	_, _, err := c.ReadMessage()
	var closeErr *CloseError
	if !errors.As(err, &closeErr) || closeErr.Code != 1000 {
		t.Fatalf("ReadMessage error = %v, want close code 1000", err)
	}
	if raw.closes != 1 {
		t.Fatalf("connection closed %d times, want 1", raw.closes)
	}
}

func TestWriteMessageAfterCloseFrame(t *testing.T) {
	raw := &recordConn{}
	ws := newConn(raw, nil, false)
	if err := ws.writeControl(closeMessage, nil); err != nil {
		t.Fatal(err)
	}

	if err := ws.WriteMessage(BinaryMessage, []byte("media")); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("WriteMessage after Close = %v, want net.ErrClosed", err)
	}

	if got := raw.Bytes(); !bytes.Equal(got, []byte{0x88, 0}) {
		t.Fatalf("wire data = %x, want only Close", got)
	}
}

func TestBufferedFrameDataIsRead(t *testing.T) {
	frameBytes := frame(true, BinaryMessage, []byte("after 101"), false)
	c := newConn(&discardConn{}, bufio.NewReader(bytes.NewReader(frameBytes)), true)
	kind, message, err := c.ReadMessage()
	if err != nil || kind != BinaryMessage || string(message) != "after 101" {
		t.Fatalf("ReadMessage = %d %q, %v", kind, message, err)
	}
	_ = c.Close()
}

func TestReadMessagePayloadRemainsOwnedByCaller(t *testing.T) {
	wire := append(binaryServerFrame([]byte("first")), binaryServerFrame([]byte("second"))...)
	c := newConn(&discardConn{}, bufio.NewReader(bytes.NewReader(wire)), true)
	_, first, err := c.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	_, second, err := c.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != "first" || string(second) != "second" {
		t.Fatalf("ReadMessage payloads = %q, %q", first, second)
	}
	_ = c.Close()
}

func TestDirectHandshakeKeepsBufferedDataAfter101(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	if err := client.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	key := newHandshakeKey()
	req, err := http.NewRequest(http.MethodGet, "http://camera.test/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	setUpgradeHeaders(req, key, "")
	reader := bufio.NewReader(client)
	wireFrame := frame(true, BinaryMessage, []byte("immediate"), false)
	go func() {
		request, err := http.ReadRequest(bufio.NewReader(peer))
		if err != nil {
			return
		}
		_ = request.Body.Close()
		response := fmt.Sprintf("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: %s\r\n\r\n", acceptKey(key))
		_, _ = peer.Write(append([]byte(response), wireFrame...))
	}()
	res, err := exchange(req, client, reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateHandshake(res, key, nil); err != nil {
		t.Fatal(err)
	}
	conn := newConn(client, reader, true)
	_, message, err := conn.ReadMessage()
	if err != nil || string(message) != "immediate" {
		t.Fatalf("ReadMessage = %q, %v", message, err)
	}
	_ = conn.Close()
}

func TestDirectHandshakeDeadlineBoundsResponseRead(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	defer client.Close()
	key := newHandshakeKey()
	req, err := http.NewRequest(http.MethodGet, "http://camera.test/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	setUpgradeHeaders(req, key, "")
	if err := client.SetDeadline(time.Now().Add(30 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	go func() {
		_, _ = http.ReadRequest(bufio.NewReader(peer))
		// Deliberately leave the HTTP upgrade unanswered.
	}()
	_, err = exchange(req, client, bufio.NewReader(client))
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("exchange error = %v, want timeout", err)
	}
}

func TestProxyHandshakeUsesConnectAndKeepsCredentialsAtProxy(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	if err := client.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	proxy, _ := url.Parse("http://proxy-user:proxy-pass@proxy.test:8080")
	req, err := http.NewRequest(http.MethodGet, "http://camera.test/ws?q=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Proxy-Authorization", "Basic cHJveHktdXNlcjpwcm94eS1wYXNz")
	requestResult := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(peer)
		connect, err := http.ReadRequest(reader)
		if err == nil && (connect.Method != http.MethodConnect || connect.Host != "camera.test:80" || connect.Header.Get("Proxy-Authorization") != "Basic cHJveHktdXNlcjpwcm94eS1wYXNz") {
			err = errors.New("invalid proxy CONNECT request")
		}
		_, connectErr := peer.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
		request, requestErr := http.ReadRequest(reader)
		if requestErr == nil && (request.RequestURI != "/ws?q=1" || request.Header.Get("Proxy-Authorization") != "") {
			requestErr = errors.New("proxy credentials leaked to WebSocket server")
		}
		_, responseErr := peer.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: accept\r\n\r\n"))
		requestResult <- errors.Join(err, connectErr, requestErr, responseErr)
	}()
	if err := writeConnect(client, req.URL, proxy, req.Header.Get("Proxy-Authorization")); err != nil {
		t.Fatal(err)
	}
	if _, err := exchange(req, client, bufio.NewReader(client)); err != nil {
		t.Fatal(err)
	}
	if err := <-requestResult; err != nil {
		t.Fatal(err)
	}
}

func TestProxyConnectCarriesProxyCredentials(t *testing.T) {
	for _, test := range []struct {
		scheme string
		port   string
	}{
		{scheme: "http", port: "80"},
		{scheme: "https", port: "443"},
	} {
		t.Run(test.scheme, func(t *testing.T) {
			client, peer := net.Pipe()
			defer client.Close()
			defer peer.Close()
			if err := client.SetDeadline(time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			target, _ := url.Parse(test.scheme + "://camera.test/ws")
			proxy, _ := url.Parse("http://proxy-user:proxy-pass@proxy.test:8080")
			done := make(chan error, 1)
			go func() {
				request, err := http.ReadRequest(bufio.NewReader(peer))
				if err == nil && (request.Method != http.MethodConnect || request.Host != "camera.test:"+test.port || request.Header.Get("Proxy-Authorization") != "Basic cHJveHktdXNlcjpwcm94eS1wYXNz") {
					err = errors.New("invalid proxy CONNECT request")
				}
				_, writeErr := peer.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
				done <- errors.Join(err, writeErr)
			}()
			if err := writeConnect(client, target, proxy, ""); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSOCKS5DialFailureReturnsError(t *testing.T) {
	proxy, err := url.Parse("socks5://192.0.2.1:1080")
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodGet, "http://camera.test/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	conn, _, err := dialHTTPProxy(req, time.Now().Add(250*time.Millisecond), nil, proxy)
	if err == nil {
		if conn != nil {
			_ = conn.Close()
		}
		t.Fatal("expected SOCKS5 connection failure")
	}
}

func TestDialHTTPProxyConnection(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != "camera.invalid:80" {
			http.Error(w, "expected CONNECT to WebSocket target", http.StatusBadRequest)
			return
		}
		client, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer client.Close()
		_, _ = io.WriteString(rw, "HTTP/1.1 200 Connection Established\r\n\r\n")
		_ = rw.Flush()
		request, err := http.ReadRequest(rw.Reader)
		if err != nil || request.RequestURI != "/ws" || request.Header.Get("Proxy-Authorization") != "" {
			return
		}
		accept := acceptKey(request.Header.Get("Sec-WebSocket-Key"))
		_, _ = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept)
		_, _ = rw.Write(frame(true, BinaryMessage, []byte("via proxy"), false))
		_ = rw.Flush()
	}))
	defer proxy.Close()
	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodGet, "http://camera.invalid/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	key := newHandshakeKey()
	setUpgradeHeaders(req, key, "")
	deadline := time.Now().Add(time.Second)
	conn, reader, err := dialHTTPProxy(req, deadline, nil, proxyURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	res, err := exchange(req, conn, reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateHandshake(res, key, nil); err != nil {
		t.Fatal(err)
	}
	ws := newConn(conn, reader, true)
	if err := ws.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	_, message, err := ws.ReadMessage()
	if err != nil || string(message) != "via proxy" {
		t.Fatalf("ReadMessage = %q, %v", message, err)
	}
}

func TestDialWSSThroughHTTPConnectProxy(t *testing.T) {
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		_ = ws.WriteMessage(BinaryMessage, []byte("through wss connect"))
	}))
	defer target.Close()

	targetURL, err := url.Parse(target.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != targetURL.Host {
			http.Error(w, "expected CONNECT to WSS target", http.StatusBadRequest)
			return
		}
		client, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer client.Close()
		remote, err := net.DialTimeout("tcp", targetURL.Host, 2*time.Second)
		if err != nil {
			return
		}
		defer remote.Close()
		deadline := time.Now().Add(3 * time.Second)
		_ = client.SetDeadline(deadline)
		_ = remote.SetDeadline(deadline)
		if _, err = io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		copies := make(chan struct{}, 2)
		go func() {
			_, _ = io.Copy(remote, client)
			_ = remote.Close()
			copies <- struct{}{}
		}()
		go func() {
			_, _ = io.Copy(client, remote)
			_ = client.Close()
			copies <- struct{}{}
		}()
		<-copies
	}))
	defer proxy.Close()

	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	targetURL.Scheme = "https"
	req, err := http.NewRequest(http.MethodGet, targetURL.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	key := newHandshakeKey()
	setUpgradeHeaders(req, key, "")
	tlsConfig := target.Client().Transport.(*http.Transport).TLSClientConfig
	conn, reader, err := dialHTTPProxy(req, time.Now().Add(4*time.Second), tlsConfig, proxyURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	res, err := exchange(req, conn, reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateHandshake(res, key, nil); err != nil {
		t.Fatal(err)
	}
	ws := newConn(conn, reader, true)
	if err := ws.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	_, message, err := ws.ReadMessage()
	if err != nil || string(message) != "through wss connect" {
		t.Fatalf("ReadMessage = %q, %v", message, err)
	}
}

func TestTLSHandshakeValidatesCertificates(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "camera.test"},
		DNSNames:     []string{"camera.test"},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: private}
	roots := x509.NewCertPool()
	parsedCert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots.AddCert(parsedCert)

	verify := func(config *tls.Config, wantError bool) {
		t.Helper()
		client, server := net.Pipe()
		setTestDeadline(t, client, server)
		serverTLS := tls.Server(server, &tls.Config{Certificates: []tls.Certificate{cert}})
		serverDone := make(chan error, 1)
		go func() { serverDone <- serverTLS.Handshake() }()
		_, handshakeErr := handshakeTLS(client, config)
		_ = client.Close()
		_ = server.Close()
		serverErr := <-serverDone
		if (handshakeErr != nil) != wantError {
			t.Fatalf("TLS client handshake error = %v, want error %v", handshakeErr, wantError)
		}
		if !wantError && serverErr != nil {
			t.Fatalf("TLS server handshake: %v", serverErr)
		}
	}
	verify(&tls.Config{RootCAs: roots, ServerName: "camera.test"}, false)
	verify(&tls.Config{ServerName: "camera.test"}, true)
}

func TestTLSHandshakeHonorsDeadline(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	if err := client.SetDeadline(time.Now().Add(30 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	_, err := handshakeTLS(client, &tls.Config{ServerName: "camera.test"})
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("TLS handshake error = %v, want timeout", err)
	}
}

func TestDigestAuthUsesChallengeAndRequestURI(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "http://user:pass@camera.test/stream?channel=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tcp.DigestAuth(req, req.URL.User, `Digest realm="test", nonce="nonce", qop="auth"`); err != nil {
		t.Fatal(err)
	}
	header := req.Header.Get("Authorization")
	uri := "/stream?channel=1"
	cnonce := tcp.Between(header, `cnonce="`, `"`)
	want := tcp.HexMD5(tcp.HexMD5("user", "test", "pass"), "nonce", "00000001", cnonce, "auth", tcp.HexMD5("GET", uri))
	if cnonce == "" || tcp.Between(header, `response="`, `"`) != want || tcp.Between(header, `uri="`, `"`) != uri {
		t.Fatalf("invalid Digest authorization: %s", header)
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

func TestDialWSAndWSSBufferedFrame(t *testing.T) {
	for _, secure := range []bool{false, true} {
		name := "ws"
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-WebSocket-Test") != "custom-header" {
				http.Error(w, "missing custom header", http.StatusBadRequest)
				return
			}
			conn, err := Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			_ = conn.WriteMessage(BinaryMessage, []byte("buffered"))
		})
		server := httptest.NewServer(handler)
		if secure {
			name = "wss"
			server.Close()
			server = httptest.NewTLSServer(handler)
		}
		t.Run(name, func(t *testing.T) {
			defer server.Close()
			timeout := time.AfterFunc(3*time.Second, func() {
				server.CloseClientConnections()
				_ = server.Listener.Close()
			})
			defer timeout.Stop()
			parsed, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			if secure {
				parsed.Scheme = "https"
				header := http.Header{"X-WebSocket-Test": {"custom-header"}}
				req, err := http.NewRequest(http.MethodGet, parsed.String(), nil)
				if err != nil {
					t.Fatal(err)
				}
				for name, values := range header {
					for _, value := range values {
						req.Header.Add(name, value)
					}
				}
				key := newHandshakeKey()
				setUpgradeHeaders(req, key, "")
				raw, reader, res, err := doHandshake(req, time.Now().Add(handshakeTimeout), server.Client().Transport.(*http.Transport).TLSClientConfig)
				if err != nil {
					t.Fatal(err)
				}
				if err := validateHandshake(res, key, nil); err != nil {
					_ = closeConn(raw)
					t.Fatal(err)
				}
				conn := newConn(raw, reader, true)
				defer conn.Close()
				_, message, err := conn.ReadMessage()
				if err != nil || string(message) != "buffered" {
					t.Fatalf("ReadMessage = %q, %v", message, err)
				}
				return
			}
			parsed.Scheme = "ws"
			header := http.Header{"X-WebSocket-Test": {"custom-header"}}
			conn, err := Dial(parsed.String(), header)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_, message, err := conn.ReadMessage()
			if err != nil || string(message) != "buffered" {
				t.Fatalf("ReadMessage = %q, %v", message, err)
			}
		})
	}
}

func TestDialStreamDigestAuthentication(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestNumber := requests.Add(1)
		if requestNumber == 1 && r.Header.Get("Authorization") == "Basic dXNlcjpwYXNz" {
			w.Header().Set("WWW-Authenticate", `Digest realm="test", nonce="nonce", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Digest ") {
			http.Error(w, "invalid Authorization", http.StatusUnauthorized)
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
	conn, err := DialStream(address)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if got := requests.Load(); got != 2 {
		t.Fatalf("request count = %d, want 2", got)
	}
}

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

func TestClientMasksWithoutMutatingPayload(t *testing.T) {
	raw := &recordConn{}
	client := newConn(raw, nil, true)
	messages := [][]byte{nil, []byte("media"), bytes.Repeat([]byte("media"), 14000), []byte("end")}

	for _, want := range messages {
		payload := bytes.Clone(want)
		if err := client.WriteMessage(BinaryMessage, payload); err != nil {
			t.Fatal(err)
		}

		if !bytes.Equal(payload, want) {
			t.Fatalf("mutated payload of length %d", len(want))
		}
	}

	reader := bufio.NewReader(bytes.NewReader(raw.Bytes()))
	server := newConn(discardConn{}, reader, false)
	for _, want := range messages {
		kind, got, err := server.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}

		if kind != BinaryMessage || !bytes.Equal(got, want) {
			t.Fatalf("invalid frame: kind %d, length %d, want binary with length %d", kind, len(got), len(want))
		}
	}
}

func TestMaskPayload(t *testing.T) {
	key := [4]byte{1, 23, 45, 67}
	for size := 0; size < 34; size++ {
		src := make([]byte, size+1)[1:]
		want := make([]byte, size)
		for i := range src {
			src[i] = byte(i)
			want[i] = src[i] ^ key[i%len(key)]
		}

		dst := make([]byte, size+3)[3:]
		maskPayload(dst, src, key)
		if !bytes.Equal(dst, want) {
			t.Fatalf("mask copy with %d bytes = %x, want %x", size, dst, want)
		}

		maskPayload(dst, dst, key)
		if !bytes.Equal(dst, src) {
			t.Fatalf("unmask in place with %d bytes = %x, want %x", size, dst, src)
		}
	}
}

func TestConcurrentWritersKeepFramesWhole(t *testing.T) {
	raw := &recordConn{}
	c := newConn(raw, nil, false)
	const count = 64
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := c.WriteMessage(BinaryMessage, []byte("msg"))
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	got := raw.Bytes()
	if len(got) != count*5 {
		t.Fatalf("got %d bytes", len(got))
	}
	for i := 0; i < len(got); i += 5 {
		if !bytes.Equal(got[i:i+5], []byte{0x82, 3, 'm', 's', 'g'}) {
			t.Fatalf("interleaved frame at %d: %x", i, got[i:i+5])
		}
	}
}

func TestConcurrentControlAndDataWritesKeepFramesWhole(t *testing.T) {
	raw := &recordConn{}
	conn := newConn(raw, nil, false)
	const writes = 64
	var wg sync.WaitGroup
	for i := 0; i < writes; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				if err := conn.writeControl(pongMessage, []byte("p")); err != nil {
					t.Error(err)
				}
			} else if err := conn.WriteMessage(BinaryMessage, []byte("data")); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()

	wire := raw.Bytes()
	frames := 0
	for len(wire) > 0 {
		if len(wire) < 2 || wire[1]&0x80 != 0 || len(wire) < 2+int(wire[1]) {
			t.Fatalf("invalid interleaved frame at %x", wire)
		}
		if wire[0] != BinaryMessage|0x80 && wire[0] != pongMessage|0x80 {
			t.Fatalf("unexpected frame opcode %#x", wire[0])
		}
		wire = wire[2+int(wire[1]):]
		frames++
	}
	if frames != writes {
		t.Fatalf("got %d frames, want %d", frames, writes)
	}
}

func TestStreamAdapterPartialReadsAndEmptyWrite(t *testing.T) {
	a, b := net.Pipe()
	setTestDeadline(t, a, b)
	c := newStreamConn(newConn(a, bufio.NewReader(a), true)).(*streamConn)
	if n, err := c.Write(nil); n != 0 || err != nil {
		t.Fatalf("empty write = %d, %v", n, err)
	}

	go func() {
		_, _ = b.Write(frame(true, BinaryMessage, []byte("abc"), false))
		_, _ = b.Write(frame(false, BinaryMessage, []byte("d"), false))
		_, _ = b.Write(frame(true, 0, []byte("e"), false))
	}()

	buf := make([]byte, 2)
	n, err := c.Read(buf)
	if err != nil || n != 2 || string(buf) != "ab" {
		t.Fatalf("first read = %d %q %v", n, buf, err)
	}

	n, err = c.Read(buf)
	if err != nil || n != 1 || string(buf[:n]) != "c" {
		t.Fatalf("second read = %d %q %v", n, buf[:n], err)
	}

	n, err = io.ReadFull(c, buf)
	if err != nil || n != 2 || string(buf) != "de" {
		t.Fatalf("third read = %d %q %v", n, buf, err)
	}

	_ = c.Close()
	_ = b.Close()
}

func TestLengthEncoding(t *testing.T) {
	for _, n := range []int{0, 1, 125, 126, 65535, 65536} {
		a, b := net.Pipe()
		setTestDeadline(t, a, b)
		c := newConn(a, nil, false)
		p := bytes.Repeat([]byte{'x'}, n)
		done := make(chan error, 1)
		go func() {
			done <- c.WriteMessage(BinaryMessage, p)
		}()
		var first [2]byte
		if _, err := io.ReadFull(b, first[:]); err != nil {
			t.Fatal(n, err)
		}
		got := uint64(first[1] & 127)
		if got == 126 {
			var x [2]byte
			_, _ = io.ReadFull(b, x[:])
			got = uint64(binary.BigEndian.Uint16(x[:]))
		} else if got == 127 {
			var x [8]byte
			_, _ = io.ReadFull(b, x[:])
			got = binary.BigEndian.Uint64(x[:])
		}
		if got != uint64(n) {
			t.Fatalf("length %d encoded as %d", n, got)
		}
		if _, err := io.CopyN(io.Discard, b, int64(n)); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatalf("length %d: %v", n, err)
		}
		_ = b.Close()
		_ = c.Close()
	}
}

type discardConn struct{}

type errorReader struct{ err error }

func (r errorReader) Read([]byte) (int, error) { return 0, r.err }

type recordConn struct {
	discardConn
	mu  sync.Mutex
	buf bytes.Buffer
}

type closeCountingConn struct {
	discardConn
	closes int
}

func (c *closeCountingConn) Close() error {
	c.closes++
	return nil
}

func (c *recordConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}
func (c *recordConn) Bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.buf.Bytes()...)
}

var benchmarkSink byte

func (discardConn) Read([]byte) (int, error) {
	return 0, io.EOF
}

func (discardConn) Write(p []byte) (int, error) {
	for _, v := range p {
		benchmarkSink ^= v
	}
	return len(p), nil
}
func (discardConn) Close() error {
	return nil
}

func (discardConn) LocalAddr() net.Addr {
	return dummyAddr("local")
}

func (discardConn) RemoteAddr() net.Addr {
	return dummyAddr("remote")
}

func (discardConn) SetDeadline(time.Time) error {
	return nil
}

func (discardConn) SetReadDeadline(time.Time) error {
	return nil
}

func (discardConn) SetWriteDeadline(time.Time) error {
	return nil
}

type dummyAddr string

func (a dummyAddr) Network() string {
	return string(a)
}

func (a dummyAddr) String() string {
	return string(a)
}

func BenchmarkWriteMessage(b *testing.B) {
	for _, n := range []int{64, 64 << 10, 512 << 10, 1 << 20} {
		for _, client := range []bool{false, true} {
			role := "server"
			if client {
				role = "client"
			}
			b.Run(fmt.Sprintf("%s/%d", role, n), func(b *testing.B) {
				c := newConn(discardConn{}, nil, client)
				p := bytes.Repeat([]byte{0x5a}, n)
				if err := c.WriteMessage(BinaryMessage, p); err != nil {
					b.Fatal(err)
				}
				b.SetBytes(int64(n))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if err := c.WriteMessage(BinaryMessage, p); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

type repeatingReader struct {
	data   []byte
	offset int
}

func (r *repeatingReader) Read(p []byte) (int, error) {
	if r.offset == len(r.data) {
		r.offset = 0
	}
	n := copy(p, r.data[r.offset:])
	r.offset += n
	return n, nil
}

func BenchmarkReadMessage(b *testing.B) {
	for _, size := range []int{64, 64 << 10, 512 << 10, 1 << 20} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			payload := bytes.Repeat([]byte{0x5a}, size)
			for _, masked := range []bool{false, true} {
				name := "unmasked"
				if masked {
					name = "masked"
				}
				b.Run(name, func(b *testing.B) {
					wire := binaryServerFrame(payload)
					clientSide := true
					if masked {
						wire = maskedClientFrame(payload)
						clientSide = false
					}
					reader := bufio.NewReader(&repeatingReader{data: wire})
					conn := newConn(&discardConn{}, reader, clientSide)
					b.SetBytes(int64(size))
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						if _, _, err := conn.ReadMessage(); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}

func BenchmarkReadFragmentedMessage(b *testing.B) {
	payload := bytes.Repeat([]byte{0x5a}, 64<<10)
	wire := fragmentedServerFrames(payload, 16<<10)
	reader := bufio.NewReader(&repeatingReader{data: wire})
	conn := newConn(&discardConn{}, reader, true)
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := conn.ReadMessage(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkStreamRead(b *testing.B) {
	payload := bytes.Repeat([]byte{0x5a}, 64<<10)
	wire := binaryServerFrame(payload)
	conn := newConn(&discardConn{}, bufio.NewReader(&repeatingReader{data: wire}), true)
	stream := newStreamConn(conn)
	buffer := make([]byte, 4<<10)
	b.SetBytes(int64(len(buffer)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := io.ReadFull(stream, buffer); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMasking(b *testing.B) {
	byteMask := func(dst, src []byte, mask [4]byte) {
		for i, value := range src {
			dst[i] = value ^ mask[i&3]
		}
	}
	for _, size := range []int{64, 1024, 32 << 10, 1 << 20} {
		for _, mode := range []string{"copy", "in-place"} {
			for _, method := range []struct {
				name string
				mask func([]byte, []byte, [4]byte)
			}{{"byte", byteMask}, {"word", maskPayload}} {
				b.Run(fmt.Sprintf("%s/%s/%d", mode, method.name, size), func(b *testing.B) {
					src := bytes.Repeat([]byte{0x5a}, size)
					dst := src
					if mode == "copy" {
						dst = make([]byte, size)
					}
					key := [4]byte{0x13, 0x57, 0x9b, 0xdf}
					b.SetBytes(int64(size))
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						method.mask(dst, src, key)
					}
					benchmarkSink ^= dst[len(dst)-1]
				})
			}
		}
	}
}

func BenchmarkMaskedFrameWrites(b *testing.B) {
	for _, size := range []int{64, 64 << 10, 1 << 20} {
		payload := bytes.Repeat([]byte{0x5a}, size)
		for _, combined := range []bool{false, true} {
			name := "separate-header"
			if combined {
				name = "header-with-first-chunk"
			}
			b.Run(fmt.Sprintf("%s/%d", name, size), func(b *testing.B) {
				const chunkSize = 32 << 10
				var header [14]byte
				header[0] = 0x82
				headerSize := 2
				switch {
				case size < 126:
					header[1] = 0x80 | byte(size)
				case size <= 65535:
					header[1] = 0x80 | 126
					binary.BigEndian.PutUint16(header[2:4], uint16(size))
					headerSize = 4
				default:
					header[1] = 0x80 | 127
					binary.BigEndian.PutUint64(header[2:10], uint64(size))
					headerSize = 10
				}
				mask := []byte{0x13, 0x57, 0x9b, 0xdf}
				copy(header[headerSize:], mask)
				headerSize += len(mask)
				scratch := make([]byte, headerSize+chunkSize)
				writer := new(countingWriter)
				b.SetBytes(int64(size + headerSize))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if combined {
						copy(scratch, header[:headerSize])
					} else if err := writeFull(writer, header[:headerSize]); err != nil {
						b.Fatal(err)
					}
					for offset := 0; offset < len(payload); {
						n := min(chunkSize, len(payload)-offset)
						destination := scratch[:n]
						if combined && offset == 0 {
							destination = scratch[headerSize : headerSize+n]
						}
						for j, value := range payload[offset : offset+n] {
							destination[j] = value ^ mask[(offset+j)&3]
						}
						if combined && offset == 0 {
							if err := writeFull(writer, scratch[:headerSize+n]); err != nil {
								b.Fatal(err)
							}
						} else if err := writeFull(writer, destination); err != nil {
							b.Fatal(err)
						}
						offset += n
					}
				}
				benchmarkSink ^= byte(writer.writes)
			})
		}
	}
}

func BenchmarkServerWriteNetwork(b *testing.B) {
	for _, secure := range []bool{false, true} {
		transport := "TCP"
		if secure {
			transport = "TLS"
		}
		for _, buffered := range []bool{false, true} {
			method := "separate-writes"
			if buffered {
				method = "net.Buffers"
			}
			b.Run(transport+"/"+method, func(b *testing.B) {
				writer, reader, err := benchmarkConnPair(secure)
				if err != nil {
					b.Fatal(err)
				}
				readDone := make(chan struct{})
				go func() {
					defer close(readDone)
					_, _ = io.Copy(io.Discard, reader)
				}()
				defer func() {
					_ = writer.Close()
					_ = reader.Close()
					<-readDone
				}()
				header := []byte{0x82, 127, 0, 0, 0, 0, 0, 0, 0, 0}
				payload := bytes.Repeat([]byte{0x5a}, 64<<10)
				binary.BigEndian.PutUint64(header[2:], uint64(len(payload)))
				b.SetBytes(int64(len(header) + len(payload)))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if buffered {
						buffers := net.Buffers{header, payload}
						_, err = buffers.WriteTo(writer)
					} else {
						err = writeFull(writer, header)
						if err == nil {
							err = writeFull(writer, payload)
						}
					}
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func BenchmarkWriteMessageNetwork(b *testing.B) {
	for _, secure := range []bool{false, true} {
		transport := "TCP"
		if secure {
			transport = "TLS"
		}
		for _, clientSide := range []bool{false, true} {
			role := "server"
			if clientSide {
				role = "client"
			}
			for _, size := range []int{64, 64 << 10} {
				b.Run(fmt.Sprintf("%s/%s/%d", transport, role, size), func(b *testing.B) {
					writer, reader, err := benchmarkConnPair(secure)
					if err != nil {
						b.Fatal(err)
					}
					readDone := make(chan struct{})
					go func() {
						defer close(readDone)
						_, _ = io.Copy(io.Discard, reader)
					}()
					defer func() {
						_ = writer.Close()
						_ = reader.Close()
						<-readDone
					}()
					conn := newConn(writer, nil, clientSide)
					payload := bytes.Repeat([]byte{0x5a}, size)
					if err := conn.WriteMessage(BinaryMessage, payload); err != nil {
						b.Fatal(err)
					}
					b.SetBytes(int64(size))
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						if err := conn.WriteMessage(BinaryMessage, payload); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		}
	}
}

type countingWriter struct{ writes int }

func (w *countingWriter) Write(p []byte) (int, error) {
	w.writes++
	return len(p), nil
}

func benchmarkConnPair(secure bool) (net.Conn, net.Conn, error) {
	var tlsServer *httptest.Server
	if secure {
		tlsServer = httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		defer tlsServer.Close()
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	defer listener.Close()
	type accepted struct {
		conn net.Conn
		err  error
	}
	serverConn := make(chan accepted, 1)
	handshakeDeadline := time.Now().Add(5 * time.Second)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			_ = conn.SetDeadline(handshakeDeadline)
			if secure {
				conn = tls.Server(conn, tlsServer.TLS.Clone())
				err = conn.(*tls.Conn).Handshake()
			}
		}
		serverConn <- accepted{conn, err}
	}()
	clientConn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		return nil, nil, err
	}
	_ = clientConn.SetDeadline(handshakeDeadline)
	if secure {
		config := tlsServer.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		config.ServerName = "127.0.0.1"
		clientTLS := tls.Client(clientConn, config)
		if err = clientTLS.Handshake(); err != nil {
			_ = clientConn.Close()
			acceptedConn := <-serverConn
			if acceptedConn.conn != nil {
				_ = acceptedConn.conn.Close()
			}
			return nil, nil, err
		}
		clientConn = clientTLS
	}
	acceptedConn := <-serverConn
	if acceptedConn.err != nil {
		_ = clientConn.Close()
		if acceptedConn.conn != nil {
			_ = acceptedConn.conn.Close()
		}
		return nil, nil, acceptedConn.err
	}
	_ = acceptedConn.conn.SetDeadline(time.Time{})
	_ = clientConn.SetDeadline(time.Time{})
	return acceptedConn.conn, clientConn, nil
}

func binaryServerFrame(payload []byte) []byte {
	var header [10]byte
	header[0] = 0x80 | BinaryMessage
	headerSize := 2
	switch size := len(payload); {
	case size < 126:
		header[1] = byte(size)
	case size <= 65535:
		header[1] = 126
		binary.BigEndian.PutUint16(header[2:4], uint16(size))
		headerSize = 4
	default:
		header[1] = 127
		binary.BigEndian.PutUint64(header[2:10], uint64(size))
		headerSize = 10
	}
	frame := make([]byte, 0, headerSize+len(payload))
	frame = append(frame, header[:headerSize]...)
	return append(frame, payload...)
}

func maskedClientFrame(payload []byte) []byte {
	frame := binaryServerFrame(payload)
	headerSize := 2
	switch {
	case len(payload) < 126:
	case len(payload) <= 65535:
		headerSize = 4
	default:
		headerSize = 10
	}
	key := [4]byte{1, 2, 3, 4}
	frame[1] |= 0x80
	masked := make([]byte, len(frame)+len(key))
	copy(masked, frame[:headerSize])
	copy(masked[headerSize:], key[:])
	copy(masked[headerSize+len(key):], frame[headerSize:])
	for i := range payload {
		masked[headerSize+len(key)+i] ^= key[i&3]
	}
	return masked
}

func fragmentedServerFrames(payload []byte, fragmentSize int) []byte {
	var wire []byte
	for offset, opcode := 0, byte(BinaryMessage); offset < len(payload); opcode = 0 {
		n := min(fragmentSize, len(payload)-offset)
		fin := offset+n == len(payload)
		wire = append(wire, serverFrame(opcode, fin, payload[offset:offset+n])...)
		offset += n
	}
	return wire
}

func serverFrame(opcode byte, fin bool, payload []byte) []byte {
	var header [10]byte
	header[0] = opcode
	if fin {
		header[0] |= 0x80
	}
	headerSize := 2
	switch size := len(payload); {
	case size < 126:
		header[1] = byte(size)
	case size <= 65535:
		header[1] = 126
		binary.BigEndian.PutUint16(header[2:4], uint16(size))
		headerSize = 4
	default:
		header[1] = 127
		binary.BigEndian.PutUint64(header[2:10], uint64(size))
		headerSize = 10
	}
	frame := make([]byte, headerSize+len(payload))
	copy(frame, header[:headerSize])
	copy(frame[headerSize:], payload)
	return frame
}

func FuzzReadMessage(f *testing.F) {
	f.Add([]byte{0x82, 0})
	f.Add([]byte{0x81, 1, 'x'})
	f.Add([]byte{0xc2, 0})
	f.Fuzz(func(t *testing.T, wire []byte) {
		if len(wire) > maxMessageSize+64 {
			return
		}
		reader := bufio.NewReader(bytes.NewReader(wire))
		conn := newConn(&discardConn{}, reader, true)
		_, _, _ = conn.ReadMessage()
		_ = conn.Close()
	})
}
