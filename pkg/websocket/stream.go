package websocket

import (
	"io"
	"net"
	"time"
)

const streamReadLimit = 64 << 20

type streamConn struct {
	ws *Conn

	// Protected by ws.readMu.
	frame        dataFrame
	frameRead    int
	messageBytes int
}

func newStreamConn(ws *Conn) net.Conn {
	ws.MaxMessageBytes = streamReadLimit
	return &streamConn{ws: ws}
}

func (c *streamConn) Read(p []byte) (_ int, err error) {
	if len(p) == 0 {
		return 0, nil
	}

	ws := c.ws
	ws.readMu.Lock()
	defer ws.readMu.Unlock()

	defer func() {
		if err != nil {
			_ = ws.Close()
		}
	}()

	for c.frameRead == c.frame.length {
		kind := c.frame.kind
		if c.frame.fin {
			kind = 0
			c.messageBytes = 0
		}

		frame, err := ws.readDataFrame(kind, ws.messageReadLimit()-c.messageBytes)
		if err != nil {
			if err == io.EOF && kind != 0 {
				err = io.ErrUnexpectedEOF
			}

			return 0, err
		}

		if frame.kind != BinaryMessage {
			return 0, ws.protocolError(1003, "expected binary message")
		}

		c.frame = frame
		c.frameRead = 0
		c.messageBytes += frame.length
	}

	// RFC 6455 §5.4 permits delivering part of a frame without buffering it.
	remaining := c.frame.length - c.frameRead
	n, err := ws.reader.Read(p[:min(len(p), remaining)])

	if !ws.clientSide {
		// RFC 6455 §5.3 starts masking at byte zero of each frame.
		m := ws.readMask
		i := c.frameRead & 3
		key := [4]byte{m[i], m[(i+1)&3], m[(i+2)&3], m[(i+3)&3]}
		maskPayload(p[:n], p[:n], key)
	}

	c.frameRead += n
	if err == io.EOF && (c.frameRead < c.frame.length || !c.frame.fin) {
		err = io.ErrUnexpectedEOF
	}

	return n, err
}

func (c *streamConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	if err := c.ws.WriteMessage(BinaryMessage, p); err != nil {
		return 0, err
	}

	return len(p), nil
}

func (c *streamConn) Close() error {
	return c.ws.Close()
}

func (c *streamConn) LocalAddr() net.Addr {
	return c.ws.conn.LocalAddr()
}

func (c *streamConn) RemoteAddr() net.Addr {
	return c.ws.RemoteAddr()
}

func (c *streamConn) SetDeadline(t time.Time) error {
	if err := c.ws.SetWriteDeadline(t); err != nil {
		return err
	}

	return c.ws.SetReadDeadline(t)
}

func (c *streamConn) SetReadDeadline(t time.Time) error {
	return c.ws.SetReadDeadline(t)
}

func (c *streamConn) SetWriteDeadline(t time.Time) error {
	return c.ws.SetWriteDeadline(t)
}

var _ net.Conn = (*streamConn)(nil)
