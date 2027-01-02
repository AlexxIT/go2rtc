package webtorrent

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/xnet/websocket"
)

func TestAddShareReusesTrackerConnection(t *testing.T) {
	type announce struct {
		conn *websocket.Conn
		hash string
	}
	announces := make(chan announce, 10)

	tracker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()

		var msg Message
		for ws.ReadJSON(&msg) == nil {
			announces <- announce{ws, msg.InfoHash}
		}
	}))
	defer tracker.Close()

	waitShare := func(name string) *websocket.Conn {
		t.Helper()
		timeout := time.After(5 * time.Second)
		for {
			select {
			case a := <-announces:
				if a.hash == InfoHash(name) {
					return a.conn
				}
			case <-timeout:
				t.Fatalf("share %s was not announced", name)
			}
		}
	}

	srv := &Server{URL: "ws" + strings.TrimPrefix(tracker.URL, "http")}

	srv.AddShare("first", "pwd", "camera")
	conn := waitShare("first")

	srv.RemoveShare("first")
	srv.AddShare("second", "pwd", "camera")
	if waitShare("second") != conn {
		t.Fatal("second share opened another tracker connection")
	}

	// a duplicate connection would announce the same share again
	select {
	case a := <-announces:
		if a.conn != conn {
			t.Fatal("second share was announced from two tracker connections")
		}
	case <-time.After(200 * time.Millisecond):
	}
}
