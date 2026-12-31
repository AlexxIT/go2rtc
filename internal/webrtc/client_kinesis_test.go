package webrtc

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/xnet/websocket"
)

func TestReadKinesisResponseSkipsEmptyFrames(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		// AWS KVS sends empty text frames before/between signaling payloads.
		_ = conn.WriteMessage(websocket.TextMessage, nil)
		_ = conn.WriteMessage(websocket.TextMessage, []byte("   \r\n"))
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"messageType":"SDP_ANSWER","messagePayload":"eyJ0eXBlIjoiYW5zd2VyIn0="}`))
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, err := websocket.Dial(wsURL)
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer conn.Close()

	res, err := readKinesisResponse(conn)
	if err != nil {
		t.Fatalf("readKinesisResponse: %v", err)
	}
	if res.Type != "SDP_ANSWER" {
		t.Fatalf("res.Type = %q, want %q", res.Type, "SDP_ANSWER")
	}
	if string(res.Payload) != `{"type":"answer"}` {
		t.Fatalf("res.Payload = %q, want %q", string(res.Payload), `{"type":"answer"}`)
	}
}
