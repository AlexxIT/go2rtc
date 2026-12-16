package rtsp

import (
	"sync"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/rtsp"
)

// Each reservation accepts one publisher. The mutex protects registration,
// delivery and cancellation, not transport I/O.
var (
	waiters   = make(map[string]chan core.Producer)
	waitersMu sync.Mutex
)

// newPublisher reserves a temporary path independently of named streams.
// Each launch, including a reconnect, gets its own URL.
func newPublisher() (*streams.Publisher, error) {
	path := "/" + core.RandString(32, 16)
	// The server can deliver the connection before the caller starts waiting.
	waiter := make(chan core.Producer, 1)

	waitersMu.Lock()
	waiters[path] = waiter
	waitersMu.Unlock()

	return &streams.Publisher{
		URL:   "rtsp://127.0.0.1:" + Port + path,
		Ready: waiter,
		Close: func() { removeWaiter(path, waiter) },
	}, nil
}

// offerPublisher is called by the server after the handshake. Returning true
// tells the server that the reservation owns the connection and will handle it.
func offerPublisher(conn *rtsp.Conn) bool {
	waitersMu.Lock()
	defer waitersMu.Unlock()

	path := conn.URL.Path
	waiter := waiters[path]
	if waiter == nil {
		return false
	}

	// A registered waiter has an empty one-slot buffer. Removing it under
	// the same lock prevents a second delivery.
	waiter <- conn
	close(waiter)
	delete(waiters, path)
	return true
}

// removeWaiter cancels a reservation without racing with offerPublisher.
func removeWaiter(path string, waiter chan core.Producer) {
	waitersMu.Lock()
	if waiters[path] == waiter {
		delete(waiters, path)
		close(waiter)
	}
	waitersMu.Unlock()

	// Close a connection delivered just before startup failed or timed out.
	// A connection already received by the caller is no longer in the channel.
	select {
	case prod, ok := <-waiter:
		if ok {
			// Close the socket even if the handshake did not reach setup.
			_ = prod.(*rtsp.Conn).Close()
		}
	default:
	}
}
