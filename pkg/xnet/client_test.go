package xnet

import (
	"bufio"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestHTTPBasicReplay(t *testing.T) {
	var requests, connections atomic.Int32
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		b, err := io.ReadAll(r.Body)
		if err != nil || string(b) != "payload" || r.Method != http.MethodPut {
			t.Errorf("request: %s %q %v", r.Method, b, err)
		}
		if n == 1 {
			if r.Header.Get("Authorization") != "" {
				t.Error("unexpected authorization on first request")
			}
			w.Header().Set("WWW-Authenticate", `Basic realm="camera"`)
			w.WriteHeader(401)
			_, _ = io.WriteString(w, "unauthorized")
			return
		}
		user, pass, ok := r.BasicAuth()
		if !ok || user != "user" || pass != "pass" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		_, _ = io.WriteString(w, "ok")
	}))
	s.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	s.Start()
	defer s.Close()

	u := strings.Replace(s.URL, "://", "://user:pass@", 1)
	req, _ := http.NewRequest(http.MethodPut, u, strings.NewReader("payload"))
	res, err := Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 || string(b) != "ok" || requests.Load() != 2 {
		t.Fatalf("status = %d, body = %q, requests = %d, err = %v", res.StatusCode, b, requests.Load(), err)
	}
	if n := connections.Load(); n != 1 {
		t.Fatalf("connections = %d, want 1", n)
	}
	if req.URL.User.Username() != "user" || req.Header.Get("Authorization") != "" {
		t.Fatal("original request modified")
	}
}

func TestHTTPDigestReplay(t *testing.T) {
	var requests, connections atomic.Int32
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		b, err := io.ReadAll(r.Body)
		if err != nil || string(b) != "payload" {
			t.Errorf("body = %q, err = %v", b, err)
		}
		if n == 1 {
			if r.Header.Get("Authorization") != "" {
				t.Error("unexpected authorization on first request")
			}
			w.Header().Set("WWW-Authenticate", `Digest realm="camera", nonce="test"`)
			w.WriteHeader(401)
			w.(http.Flusher).Flush()
			_, _ = io.WriteString(w, "unauthorized")
			return
		}
		auth := r.Header.Get("Authorization")
		hash := HexMD5(HexMD5("user", "camera", "pass"), "test", HexMD5("PUT", "/ISAPI/test"))
		if !strings.Contains(auth, `response="`+hash+`"`) {
			t.Errorf("authorization = %q", auth)
		}
		_, _ = io.WriteString(w, "ok")
	}))
	s.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	s.Start()
	defer s.Close()

	req, _ := http.NewRequest("PUT", strings.Replace(s.URL, "://", "://user:pass@", 1)+"/ISAPI/test", strings.NewReader("payload"))
	res, err := Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil || string(b) != "ok" || requests.Load() != 2 {
		t.Fatalf("body = %q, requests = %d, err = %v", b, requests.Load(), err)
	}
	if n := connections.Load(); n != 1 {
		t.Fatalf("connections = %d, want 1", n)
	}
	if req.URL.User.Username() != "user" || req.Header.Get("Authorization") != "" {
		t.Fatal("original request modified")
	}
}

func TestHTTPAuthReconnect(t *testing.T) {
	for _, mode := range []string{"close", "oversized", "truncated", "no challenge"} {
		t.Run(mode, func(t *testing.T) {
			var requests, connections atomic.Int32
			s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if requests.Add(1) == 1 {
					if mode == "no challenge" {
						conn, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						defer conn.Close()
						_, _ = io.WriteString(conn, "HTTP/1.1 401 Unauthorized\r\nContent-Length: 0\r\n\r\n")
						return
					}

					if mode == "truncated" {
						conn, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						defer conn.Close()
						_, _ = io.WriteString(conn, "HTTP/1.1 401 Unauthorized\r\nWWW-Authenticate: Basic realm=\"camera\"\r\nContent-Length: 20\r\n\r\nshort")
						return
					}

					w.Header().Set("WWW-Authenticate", `Basic realm="camera"`)
					if mode == "close" {
						w.Header().Set("Connection", "close")
					}
					w.WriteHeader(401)
					if mode == "oversized" {
						_, _ = io.WriteString(w, strings.Repeat("x", (1<<20)+1))
					}
					return
				}

				user, pass, ok := r.BasicAuth()
				if !ok || user != "user" || pass != "pass" {
					t.Error("invalid Basic auth")
				}
				_, _ = io.WriteString(w, "ok")
			}))
			s.Config.ConnState = func(_ net.Conn, state http.ConnState) {
				if state == http.StateNew {
					connections.Add(1)
				}
			}
			s.Start()
			defer s.Close()

			u := strings.Replace(s.URL, "://", "://user:pass@", 1)
			req, _ := http.NewRequest("GET", u, nil)
			res, err := Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			b, err := io.ReadAll(res.Body)
			if err != nil || res.StatusCode != 200 || string(b) != "ok" {
				t.Fatalf("status = %d, body = %q, err = %v", res.StatusCode, b, err)
			}
			if requests.Load() != 2 || connections.Load() != 2 {
				t.Fatalf("requests = %d, connections = %d, want 2 each", requests.Load(), connections.Load())
			}
		})
	}
}

func TestHTTPCancelAuthBody(t *testing.T) {
	var requests atomic.Int32
	ready := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) != 1 {
			t.Error("retried after cancellation")
			return
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="camera"`)
		w.WriteHeader(401)
		w.(http.Flusher).Flush()
		close(ready)
		<-r.Context().Done()
	}))
	defer s.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	u := strings.Replace(s.URL, "://", "://user:pass@", 1)
	req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
	done := make(chan error, 1)
	go func() {
		res, err := Do(req)
		if res != nil {
			_ = res.Body.Close()
		}
		done <- err
	}()

	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("401 was not sent")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("authentication blocked after cancellation")
	}
}

func TestHTTPRedirectCredentials(t *testing.T) {
	end := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "" {
			t.Errorf("redirect: %s %v", r.Method, r.Header)
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer end.Close()
	location := strings.Replace(end.URL, "127.0.0.1", "localhost", 1) + "/end"
	start := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", location)
		w.WriteHeader(302)
	}))
	defer start.Close()

	req, _ := http.NewRequest("POST", strings.Replace(start.URL, "://", "://user:pass@", 1), strings.NewReader("data"))
	req.SetBasicAuth("user", "pass")
	res, err := Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.Request.URL.String() != location || res.Request.URL.User != nil {
		t.Fatalf("URL = %s", res.Request.URL)
	}
}

func TestHTTPRedirectReplay(t *testing.T) {
	var connections atomic.Int32
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil || string(b) != "data" || r.Method != "POST" {
			t.Errorf("request: %s %q %v", r.Method, b, err)
		}
		if r.URL.Path == "/" {
			w.Header().Set("Location", "/end")
			w.WriteHeader(307)
			_, _ = io.WriteString(w, "redirect")
			return
		}
		_, _ = io.WriteString(w, "ok")
	}))
	s.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	s.Start()
	defer s.Close()
	req, _ := http.NewRequest("POST", s.URL, strings.NewReader("data"))
	res, err := Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Request.URL.Path != "/end" {
		t.Fatalf("response: %s %s", res.Status, res.Request.URL)
	}
	if n := connections.Load(); n != 1 {
		t.Fatalf("connections = %d, want 1", n)
	}
}

func TestHTTPReuseChain(t *testing.T) {
	for _, secure := range []bool{false, true} {
		name := "http"
		if secure {
			name = "https"
		}
		t.Run(name, func(t *testing.T) {
			var requests, connections atomic.Int32
			s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := requests.Add(1)
				switch n {
				case 1:
					if r.URL.Path != "/" || r.Header.Get("Authorization") != "" {
						t.Errorf("unexpected request: %s %v", r.URL, r.Header)
					}
					w.Header().Set("Location", "/auth")
					w.WriteHeader(302)
					_, _ = io.WriteString(w, "redirect")
				case 2:
					if r.URL.Path != "/auth" || r.Header.Get("Authorization") != "" {
						t.Errorf("unexpected request: %s %v", r.URL, r.Header)
					}
					w.Header().Set("WWW-Authenticate", `Digest realm="camera", nonce="test"`)
					w.WriteHeader(401)
					w.(http.Flusher).Flush()
					_, _ = io.WriteString(w, "unauthorized")
				case 3:
					want := HexMD5(HexMD5("user", "camera", "pass"), "test", HexMD5("GET", "/auth"))
					if r.URL.Path != "/auth" || !strings.Contains(r.Header.Get("Authorization"), `response="`+want+`"`) {
						t.Errorf("unexpected request: %s %v", r.URL, r.Header)
					}
					w.Header().Set("Location", "/end")
					w.WriteHeader(303)
					_, _ = io.WriteString(w, "redirect")
				case 4:
					if r.URL.Path != "/end" || r.Header.Get("Authorization") != "" {
						t.Errorf("unexpected request: %s %v", r.URL, r.Header)
					}
					w.Header().Set("WWW-Authenticate", `Basic realm="camera"`)
					w.WriteHeader(401)
				case 5:
					user, pass, ok := r.BasicAuth()
					if r.URL.Path != "/end" || !ok || user != "user" || pass != "pass" {
						t.Errorf("unexpected request: %s %v", r.URL, r.Header)
					}
					_, _ = io.WriteString(w, "ok")
				default:
					t.Error("unexpected extra request")
					w.WriteHeader(500)
				}
			}))
			s.Config.ConnState = func(_ net.Conn, state http.ConnState) {
				if state == http.StateNew {
					connections.Add(1)
				}
			}
			if secure {
				s.StartTLS()
			} else {
				s.Start()
			}
			defer s.Close()

			u := strings.Replace(s.URL, "://", "://user:pass@", 1)
			req, _ := http.NewRequest("GET", u, nil)
			res, err := Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			b, err := io.ReadAll(res.Body)
			if err != nil || res.StatusCode != 200 || string(b) != "ok" {
				t.Fatalf("status = %d, body = %q, err = %v", res.StatusCode, b, err)
			}
			if requests.Load() != 5 || connections.Load() != 1 {
				t.Fatalf("requests = %d, connections = %d, want 5 and 1", requests.Load(), connections.Load())
			}
		})
	}
}

func TestHTTPRedirectReconnect(t *testing.T) {
	for _, mode := range []string{"close", "request-close", "header-close", "oversized", "truncated"} {
		t.Run(mode, func(t *testing.T) {
			var requests, connections atomic.Int32
			s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.URL.Path == "/" {
					if mode == "truncated" {
						conn, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						defer conn.Close()
						_, _ = io.WriteString(conn, "HTTP/1.1 302 Found\r\nLocation: /end\r\nContent-Length: 20\r\n\r\nshort")
						return
					}
					w.Header().Set("Location", "/end")
					if mode == "close" {
						w.Header().Set("Connection", "close")
					}
					w.WriteHeader(302)
					if mode == "oversized" {
						_, _ = io.WriteString(w, strings.Repeat("x", (1<<20)+1))
					}
					return
				}
				_, _ = io.WriteString(w, "ok")
			}))
			s.Config.ConnState = func(_ net.Conn, state http.ConnState) {
				if state == http.StateNew {
					connections.Add(1)
				}
			}
			s.Start()
			defer s.Close()

			req, _ := http.NewRequest("GET", s.URL, nil)
			if mode == "request-close" {
				req.Close = true
			} else if mode == "header-close" {
				req.Header.Set("Connection", "close")
			}
			res, err := Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			b, err := io.ReadAll(res.Body)
			if err != nil || res.StatusCode != 200 || string(b) != "ok" {
				t.Fatalf("status = %d, body = %q, err = %v", res.StatusCode, b, err)
			}
			if requests.Load() != 2 || connections.Load() != 2 {
				t.Fatalf("requests = %d, connections = %d, want 2 each", requests.Load(), connections.Load())
			}
		})
	}
}

func TestHTTPRedirectDifferentPort(t *testing.T) {
	end := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "user" || pass != "pass" {
			t.Error("authorization was not preserved")
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer end.Close()
	start := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Errorf("request sent to wrong port: %s", r.URL)
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Location", end.URL+"/end")
		w.WriteHeader(302)
	}))
	defer start.Close()

	req, _ := http.NewRequest("GET", start.URL, nil)
	req.SetBasicAuth("user", "pass")
	res, err := Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 || string(b) != "ok" {
		t.Fatalf("status = %d, body = %q, err = %v", res.StatusCode, b, err)
	}
}

func TestHTTPUpgradeBuffered(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\nhello")
		b := make([]byte, 5)
		if _, err = io.ReadFull(conn, b); err != nil || string(b) != "world" {
			t.Errorf("upgrade reply: %q, %v", b, err)
		}
	}))
	defer s.Close()
	req, _ := http.NewRequest("GET", s.URL, nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	res, conn, err := Open(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	b := make([]byte, 5)
	if _, err = io.ReadFull(conn, b); err != nil || string(b) != "hello" {
		t.Fatalf("buffered payload: %q, %v", b, err)
	}
	if _, err = conn.Write([]byte("world")); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPChunkedDeadline(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "abc")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer s.Close()
	req, _ := http.NewRequest("GET", s.URL, nil)
	res, err := Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b := make([]byte, 3)
	if _, err = io.ReadFull(res.Body, b); err != nil || string(b) != "abc" {
		t.Fatalf("chunk: %q, %v", b, err)
	}
	body := res.Body.(interface{ SetReadDeadline(time.Time) error })
	if err = body.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, err = res.Body.Read(b); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read error = %v", err)
	}
}

func TestHTTPCancelBody(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", s.URL, nil)
	res, err := Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	cancel()
	done := make(chan error, 1)
	go func() { _, err := res.Body.Read(make([]byte, 1)); done <- err }()
	select {
	case err = <-done:
		if err == nil {
			t.Fatal("read succeeded after cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("read did not stop")
	}
}

// blockedRequestBody reports when Write starts reading and counts Close calls.
type blockedRequestBody struct {
	io.ReadCloser
	reading chan struct{}
	closes  atomic.Int32
}

func (b *blockedRequestBody) Read(p []byte) (int, error) {
	select {
	case b.reading <- struct{}{}:
	default:
	}
	return b.ReadCloser.Read(p)
}

func (b *blockedRequestBody) Close() error {
	b.closes.Add(1)
	return b.ReadCloser.Close()
}

func TestHTTPCancelRequestBody(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
	}))
	defer s.Close()

	pr, pw := io.Pipe()
	defer pw.Close()
	body := &blockedRequestBody{ReadCloser: pr, reading: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, s.URL, body)

	done := make(chan error, 1)
	go func() {
		res, err := Do(req)
		if res != nil {
			_ = res.Body.Close()
		}
		done <- err
	}()

	// Cancel only after the body read has started and is waiting for data.
	select {
	case <-body.reading:
	case <-time.After(time.Second):
		t.Fatal("request body was not read")
	}
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("request blocked after cancellation")
	}
	if n := body.closes.Load(); n != 1 {
		t.Fatalf("body closed %d times, want 1", n)
	}
}

func TestHTTPInsecureTLS(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer s.Close()
	for _, u := range []string{s.URL, strings.Replace(s.URL, "https:", "httpx:", 1)} {
		req, _ := http.NewRequest("GET", u, nil)
		res, err := Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil || string(b) != "ok" || req.URL.String() != u {
			t.Fatalf("TLS response = %q, URL = %s, err = %v", b, req.URL, err)
		}
	}
}

func TestHTTPInformational(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = http.ReadRequest(bufio.NewReader(conn))
		_, _ = fmt.Fprint(conn, "HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
	}()
	req, _ := http.NewRequest("GET", "http://"+ln.Addr().String(), nil)
	res, err := Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil || string(b) != "ok" || res.StatusCode != 200 {
		t.Fatalf("response = %s %q, %v", res.Status, b, err)
	}
}

func TestHTTPInsecureRedirect(t *testing.T) {
	end := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("cross-origin redirect inherited insecure TLS")
	}))
	defer end.Close()
	start := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A scheme-relative redirect inherits the URL scheme, but must not
		// inherit the caller's explicit insecure TLS policy.
		w.Header().Set("Location", "//"+strings.Replace(end.Listener.Addr().String(), "127.0.0.1", "localhost", 1)+"/end")
		w.WriteHeader(302)
	}))
	defer start.Close()

	req, _ := http.NewRequest("GET", strings.Replace(start.URL, "https:", "httpx:", 1), nil)
	res, err := Do(req)
	if err == nil {
		_ = res.Body.Close()
		t.Fatal("expected certificate verification failure")
	}
}

func TestHTTPDigestCannotReplay(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("WWW-Authenticate", `Digest realm="camera", nonce="test"`)
		w.WriteHeader(401)
	}))
	defer s.Close()
	req, _ := http.NewRequest("POST", strings.Replace(s.URL, "://", "://user:pass@", 1), io.NopCloser(strings.NewReader("data")))
	res, err := Do(req)
	if err == nil {
		_ = res.Body.Close()
		t.Fatal("unexpected replay of non-rewindable body")
	}
}

func HexMD5(s ...string) string {
	b := md5.Sum([]byte(strings.Join(s, ":")))
	return hex.EncodeToString(b[:])
}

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
