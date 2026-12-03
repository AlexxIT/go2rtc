package webrtc

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/webrtc"
)

func TestConcurrentWHIPSessions(t *testing.T) {
	const workers = 64
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := t.Name() + "/" + strconv.Itoa(i)
			conn := new(webrtc.Conn)
			storeSession(id, conn)
			if popSession(id) != conn {
				t.Error("session not found")
			}
			if popSession(id) != nil {
				t.Error("session was not removed")
			}
		}(i)
	}
	wg.Wait()

	id := t.Name() + "/shared"
	conn := new(webrtc.Conn)
	storeSession(id, conn)
	var removed atomic.Int32
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if popSession(id) == conn {
				removed.Add(1)
			}
		}()
	}
	wg.Wait()
	if n := removed.Load(); n != 1 {
		t.Fatalf("session removed %d times, want 1", n)
	}
}
