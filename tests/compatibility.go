package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"time"

	"golang.org/x/net/websocket"
)

// Use a client independent of go2rtc's WebSocket implementation. x/net is
// already a project dependency and NewClient supports Unix sockets.
func compatibilityWS(network, address, target, origin string, header http.Header) (*websocket.Conn, error) {
	config, err := websocket.NewConfig(target, origin)
	if err != nil {
		return nil, err
	}
	config.Header = header
	conn, err := net.DialTimeout(network, address, 5*time.Second)
	if err != nil {
		return nil, err
	}
	if err = conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	ws, err := websocket.NewClient(config, conn)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err = ws.SetDeadline(time.Time{}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	ws.MaxPayloadBytes = 16 << 20
	return ws, nil
}

// Check the wire frame type as well as its payload.
var compatibilityJSON = websocket.Codec{
	Marshal: websocket.JSON.Marshal,
	Unmarshal: func(data []byte, kind byte, v any) error {
		if kind != websocket.TextFrame {
			return fmt.Errorf("expected WebSocket text frame, got %d", kind)
		}
		return json.Unmarshal(data, v)
	},
}

var compatibilityBinary = websocket.Codec{
	Unmarshal: func(data []byte, kind byte, v any) error {
		if kind != websocket.BinaryFrame {
			return fmt.Errorf("expected WebSocket binary frame, got %d: %s", kind, data)
		}
		*v.(*[]byte) = data
		return nil
	},
}
