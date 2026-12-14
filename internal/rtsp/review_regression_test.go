package rtsp

import (
	"net"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/rtsp"
)

// Cancellation must wake a caller waiting for an unpublished reservation.
func TestPublisherCloseUnblocksReady(t *testing.T) {
	registerTestPublisher(t, "8554")
	p, err := streams.NewPublisher("rtsp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)

	started := make(chan struct{})
	done := make(chan bool, 1)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		close(started)
		select {
		case prod, ok := <-p.Ready:
			done <- !ok || prod == nil
		case <-stop:
		}
	}()
	<-started
	p.Close()
	p.Close()

	select {
	case canceled := <-done:
		if !canceled {
			t.Fatal("canceled reservation delivered a producer")
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not unblock Ready")
	}
	if n := testWaiterCount(); n != 0 {
		t.Fatalf("remaining reservations = %d, want 0", n)
	}
}

// Simultaneous reservations must deliver exactly their own connections.
func TestPublisherConcurrentReservations(t *testing.T) {
	registerTestPublisher(t, "8554")
	const n = 16
	var publishers [n]*streams.Publisher
	var errs [n]error
	var wg sync.WaitGroup

	for i := range publishers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			publishers[i], errs[i] = streams.NewPublisher("rtsp")
		}(i)
	}
	wg.Wait()

	paths := make(map[string]bool, n)
	var conns [n]*rtsp.Conn
	var peers [n]net.Conn
	for i, p := range publishers {
		if p != nil {
			t.Cleanup(p.Close)
		}
		if errs[i] != nil {
			t.Error(errs[i])
		}
	}
	if t.Failed() {
		return
	}
	for i, p := range publishers {
		u, err := url.Parse(p.URL)
		if err != nil {
			t.Fatal(err)
		}
		if paths[u.Path] {
			t.Fatalf("duplicate reservation path %q", u.Path)
		}
		paths[u.Path] = true
		local, remote := net.Pipe()
		t.Cleanup(func() { _ = local.Close(); _ = remote.Close() })
		conns[i] = rtsp.NewServer(local)
		conns[i].URL = u
		peers[i] = remote
	}

	var accepted [n]bool
	for i := range conns {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			accepted[i] = offerPublisher(conns[i])
		}(i)
	}
	wg.Wait()

	for i, p := range publishers {
		if !accepted[i] {
			t.Fatalf("publisher %d was rejected", i)
		}
		select {
		case got := <-p.Ready:
			if got != conns[i] {
				t.Fatalf("publisher %d received %p, want %p", i, got, conns[i])
			}
		case <-time.After(time.Second):
			t.Fatalf("publisher %d was not delivered", i)
		}
		if offerPublisher(conns[i]) {
			t.Fatalf("publisher %d accepted twice", i)
		}
		p.Close()

		// Once claimed, Close must not close the accepted socket.
		if err := peers[i].SetReadDeadline(time.Now().Add(10 * time.Millisecond)); err != nil {
			t.Fatalf("publisher %d: %v", i, err)
		}
		_, err := peers[i].Read(make([]byte, 1))
		if e, ok := err.(net.Error); !ok || !e.Timeout() {
			t.Fatalf("publisher %d: read error = %v, want timeout (socket still open)", i, err)
		}
	}
	if count := testWaiterCount(); count != 0 {
		t.Fatalf("remaining reservations = %d, want 0", count)
	}
}
