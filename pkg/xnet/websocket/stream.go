package websocket

import (
	"io"
	"net"
)

// streamReadLimit bounds a complete binary message even though its payload
// is streamed without allocating a message-sized buffer.
const streamReadLimit = 64 << 20 // 64 MiB

// streamConn adapts WebSocket binary messages to the byte-oriented net.Conn
// interface expected by RTSP. Message and fragment boundaries are hidden.
// Do not use the embedded Conn's ReadMessage on this adapter: a Read may
// leave the current frame partially consumed.
type streamConn struct {
	*Conn

	// Protected by Conn.readMu. Keep the current frame and payload offset across
	// Read calls; messageBytes includes all frames in the current message.
	frame        dataFrame
	frameRead    int
	messageBytes int
}

// BinaryStream exposes binary messages as a continuous, bidirectional byte
// stream. Each non-empty Write sends a binary message. Read hides message
// boundaries and delivers payload bytes without buffering a complete message.
// Call once before reading from the connection; do not mix stream reads with
// ReadMessage or ReadJSON. A custom MaxMessageBytes limit is preserved.
func (c *Conn) BinaryStream() net.Conn {
	if c.MaxMessageBytes == 0 {
		c.MaxMessageBytes = streamReadLimit
	}
	return &streamConn{Conn: c}
}

// Read returns available payload bytes from a single frame. It never waits
// for an entire WebSocket message, so RTSP can consume media incrementally.
func (c *streamConn) Read(p []byte) (_ int, err error) {
	if len(p) == 0 {
		return 0, nil
	}

	ws := c.Conn
	ws.readMu.Lock()
	defer ws.readMu.Unlock()

	defer func() {
		if err != nil {
			_ = ws.Close()
		}
	}()

	// Advance past exhausted and empty frames. Control frames are handled by
	// readDataFrame and never appear in the byte stream.
	// Keep the original message opcode and cumulative size until the final
	// fragment has been consumed.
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

		// Text messages cannot be part of the binary stream.
		if frame.kind != BinaryMessage {
			return 0, ws.protocolError(closeUnsupportedData, "expected binary message")
		}

		c.frame = frame
		c.frameRead = 0
		c.messageBytes += frame.length
	}

	// RFC 6455 §5.4 permits delivering part of a frame without buffering it.
	// Use Read rather than ReadFull to deliver media as soon as it arrives,
	// even when the remaining payload has not reached the socket yet.
	remaining := c.frame.length - c.frameRead
	n, err := ws.reader.Read(p[:min(len(p), remaining)])

	if !ws.clientSide {
		// RFC 6455 §5.3 starts masking at byte zero of each frame. Rotate the
		// mask by the bytes already delivered to preserve its position.
		m := ws.readMask
		i := c.frameRead % maskSize
		key := [maskSize]byte{m[i], m[(i+1)%maskSize], m[(i+2)%maskSize], m[(i+3)%maskSize]}
		maskPayload(p[:n], p[:n], key)
	}

	c.frameRead += n
	if err == io.EOF && (c.frameRead < c.frame.length || !c.frame.fin) {
		err = io.ErrUnexpectedEOF
	}

	return n, err
}

// Write maps application bytes to a binary message without exposing framing.
func (c *streamConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	// Each non-empty Write becomes one binary message. Return the number of
	// application bytes, not the size of the encoded WebSocket frame.
	if err := c.WriteMessage(BinaryMessage, p); err != nil {
		return 0, err
	}

	return len(p), nil
}

var _ net.Conn = (*streamConn)(nil)
