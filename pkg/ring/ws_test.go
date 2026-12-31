package ring

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/xnet/websocket"
)

func TestCloseSendsCloseMessage(t *testing.T) {
	messages := make(chan WSMessage, 1)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(messages)

		conn, err := websocket.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()

		var msg WSMessage
		if err = conn.ReadJSON(&msg); err == nil {
			messages <- msg
		}
	}))
	defer server.Close()

	dialer := websocket.Dialer{}
	conn, err := dialer.Dial("ws" + strings.TrimPrefix(server.URL, "http"))
	if err != nil {
		t.Fatal(err)
	}

	client := &WSClient{ws: conn, cameraID: 1, sessionID: "session", closed: make(chan struct{})}
	if err = client.Close(); err != nil {
		t.Fatal(err)
	}

	select {
	case msg := <-messages:
		if msg.Method != "close" || msg.Body["session_id"] != "session" {
			t.Fatalf("got %+v, want a close message for the session", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout")
	}

	// The second call must be harmless.
	if err = client.Close(); err != nil {
		t.Fatal(err)
	}
}
