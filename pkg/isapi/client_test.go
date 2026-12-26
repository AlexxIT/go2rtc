package isapi

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Verify the command order, challenge-based authentication and transition
// from a zero-length HTTP response to the raw audioData connection.
func TestAudioDataConnection(t *testing.T) {
	paths := make(chan string, 4)
	done := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Require authentication separately for each control or audio request.
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="camera", nonce="test"`)
			w.Header().Set("Content-Length", "0")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		if !strings.HasPrefix(r.Header.Get("Authorization"), "Digest ") {
			w.Header().Set("Connection", "close")
			http.Error(w, "expected Digest authentication", http.StatusUnauthorized)
			return
		}

		path := strings.TrimPrefix(r.URL.Path, "/ISAPI/System/TwoWayAudio/channels")
		select {
		case paths <- path:
		default:
			t.Error("unexpected extra request")
		}

		switch path {
		case "":
			if r.Method != http.MethodGet {
				t.Errorf("channels method = %s", r.Method)
			}
			_, _ = io.WriteString(w, `<TwoWayAudioChannel><id>1</id><audioCompressionType>G.711ulaw</audioCompressionType></TwoWayAudioChannel>`)
		case "/1/close", "/1/open":
			if r.Method != http.MethodPut {
				t.Errorf("%s method = %s", path, r.Method)
			}
			w.WriteHeader(http.StatusOK)
		case "/1/audioData":
			if r.Method != http.MethodPut || r.ContentLength != 0 || r.Header.Get("Content-Length") != "0" || r.Header.Get("Content-Type") != "application/octet-stream" {
				t.Error("invalid audioData request")
			}

			conn, rw, err := w.(http.Hijacker).Hijack()
			if err != nil {
				done <- err
				return
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

			// The raw data may arrive in the same read as the response headers.
			if _, err = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\nx"); err == nil {
				err = rw.Flush()
			}
			if err != nil {
				done <- err
				return
			}
			var b [1]byte
			_, err = rw.Read(b[:])
			if !errors.Is(err, io.EOF) {
				done <- fmt.Errorf("audioData connection was not closed: %v", err)
				return
			}
			done <- nil
		default:
			w.Header().Set("Connection", "close")
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client, err := Dial(strings.Replace(server.URL, "http://", "http://user:pass@", 1))
	if err != nil {
		t.Fatal(err)
	}
	if client.channel != "1" {
		t.Fatalf("channel = %q, want 1", client.channel)
	}
	if err = client.Open(); err != nil {
		t.Fatal(err)
	}

	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("audioData request did not complete")
	}
	for _, want := range []string{"", "/1/close", "/1/open", "/1/audioData"} {
		select {
		case got := <-paths:
			if got != want {
				t.Fatalf("request path = %q, want %q", got, want)
			}
		default:
			t.Fatalf("missing request %q", want)
		}
	}
}
