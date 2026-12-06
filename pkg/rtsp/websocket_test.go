package rtsp

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/AlexxIT/go2rtc/pkg/xnet/websocket"
	"github.com/stretchr/testify/require"
)

func TestWebSocketTransport(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Sec-WebSocket-Protocol") != "binary" {
			http.Error(w, "expected binary subprotocol", http.StatusBadRequest)
			return
		}

		ws, err := websocket.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		_ = ws.SetDeadline(time.Now().Add(5 * time.Second))

		req, err := tcp.ReadRequest(bufio.NewReader(ws.BinaryStream()))
		if err != nil {
			t.Error(err)
			return
		}
		if req.Method != MethodOptions {
			t.Errorf("unexpected RTSP method: %s", req.Method)
			return
		}

		// RTSP message boundaries need not match WebSocket message boundaries.
		for _, part := range []string{
			"RTSP/1.0 200 OK\r\nCSeq: ",
			req.Header.Get("CSeq") + "\r\n\r\n",
		} {
			if err = ws.WriteMessage(websocket.BinaryMessage, []byte(part)); err != nil {
				t.Error(err)
				return
			}
		}
	}))
	defer server.Close()

	client := NewClient("rtsp://" + strings.TrimPrefix(server.URL, "http://") + "/stream")
	client.Transport = "ws://" + strings.TrimPrefix(server.URL, "http://")
	require.NoError(t, client.Dial())
	defer client.Close()

	require.Equal(t, "ws", client.Protocol)
	require.NoError(t, client.Options())
}
