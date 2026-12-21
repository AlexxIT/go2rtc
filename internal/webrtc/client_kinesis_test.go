package webrtc

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/xnet/websocket"
)

// A signaling server that takes the offer and never answers, as for an
// offline camera, must not hold the dial open.
func TestKinesisClientTimeout(t *testing.T) {
	closed := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		defer conn.Close()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				close(closed)
				return
			}
		}
	}))
	defer srv.Close()

	old := kinesisConnectTimeout
	kinesisConnectTimeout = 200 * time.Millisecond
	defer func() { kinesisConnectTimeout = old }()

	start := time.Now()
	prod, err := kinesisClient("ws"+strings.TrimPrefix(srv.URL, "http"), url.Values{}, "test", nil)
	if prod != nil || !errors.Is(err, errKinesisTimeout) {
		t.Fatalf("kinesisClient = %v, %v; want nil, errKinesisTimeout", prod, err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("kinesisClient returned after %v", d)
	}

	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("signaling websocket not closed after the timeout")
	}
}

// Timed-out dials must leave no goroutine or fd behind: pion's ICE
// sockets and the signaling websocket are all closed.
func TestKinesisClientTimeoutNoLeak(t *testing.T) {
	if _, err := os.ReadDir("/proc/self/fd"); err != nil {
		t.Skip("needs /proc/self/fd")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	old := kinesisConnectTimeout
	kinesisConnectTimeout = 200 * time.Millisecond
	defer func() { kinesisConnectTimeout = old }()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	// One dial first, so lazy package state is not counted as a leak.
	_, _ = kinesisClient(wsURL, url.Values{}, "test", nil)
	time.Sleep(500 * time.Millisecond)
	goroutines, fds := runtime.NumGoroutine(), openFDs(t)

	for range 5 {
		if _, err := kinesisClient(wsURL, url.Values{}, "test", nil); !errors.Is(err, errKinesisTimeout) {
			t.Fatalf("kinesisClient err = %v, want errKinesisTimeout", err)
		}
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		g, f := runtime.NumGoroutine(), openFDs(t)
		if g <= goroutines && f <= fds {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("after 5 timed-out dials: goroutines %d to %d, fds %d to %d", goroutines, g, fds, f)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func openFDs(t *testing.T) int {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}
