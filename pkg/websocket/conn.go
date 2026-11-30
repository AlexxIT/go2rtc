package websocket

import (
	"bufio"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"slices"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// TextMessage identifies a text message.
	TextMessage = 1
	// BinaryMessage identifies a binary message.
	BinaryMessage = 2

	closeMessage = 8
	pingMessage  = 9
	pongMessage  = 10

	// CloseNoStatusReceived is returned when a close frame has no status code.
	CloseNoStatusReceived = 1005
)

const (
	maxMessageSize       = 16 << 20
	maskedWriteChunkSize = 32 << 10
	controlWriteTimeout  = 5 * time.Second
)

// Conn is a WebSocket message connection.
type Conn struct {
	conn       net.Conn
	clientSide bool
	closeOnce  sync.Once

	readMu     sync.Mutex
	reader     *bufio.Reader
	readBuffer [125]byte
	readMask   [4]byte

	writeMu         chan struct{}
	writeHeader     [14]byte
	writeBufferList [2][]byte
	writeBuffers    net.Buffers
	maskBuffer      []byte
	closeSent       bool

	deadlineMu sync.Mutex
	writeLimit time.Time

	// MaxMessageBytes sets the maximum complete message size. Zero uses the
	// default limit of 16 MiB; a negative value disables the configurable limit.
	// It must not be modified concurrently with reads.
	MaxMessageBytes int
}

func newConn(conn net.Conn, reader *bufio.Reader, clientSide bool) *Conn {
	if reader == nil {
		reader = bufio.NewReader(conn)
	}

	writeMu := make(chan struct{}, 1)
	writeMu <- struct{}{}

	return &Conn{
		conn:       conn,
		reader:     reader,
		clientSide: clientSide,
		writeMu:    writeMu,
	}
}

func (c *Conn) RemoteAddr() net.Addr {
	return c.conn.RemoteAddr()
}

func (c *Conn) SetReadDeadline(t time.Time) error {
	return c.conn.SetReadDeadline(t)
}

func (c *Conn) SetWriteDeadline(t time.Time) error {
	c.deadlineMu.Lock()
	defer c.deadlineMu.Unlock()

	if err := c.conn.SetWriteDeadline(t); err != nil {
		return err
	}

	c.writeLimit = t
	return nil
}

func (c *Conn) Close() error {
	var err error
	c.closeOnce.Do(func() { err = closeConn(c.conn) })
	return err
}

func closeConn(conn net.Conn) error {
	_ = conn.SetDeadline(time.Now())
	return conn.Close()
}

// ReadMessage reads the next complete text or binary message.
func (c *Conn) ReadMessage() (_ int, _ []byte, err error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	defer func() {
		if err != nil {
			_ = c.Close()
		}
	}()

	var data []byte
	var kind byte
	limit := c.messageReadLimit()

	for {
		frame, err := c.readDataFrame(kind, limit-len(data))
		if err != nil {
			return 0, nil, err
		}

		kind = frame.kind

		start := len(data)
		data = slices.Grow(data, frame.length)
		data = data[:start+frame.length]
		payload := data[start:]

		if _, err := io.ReadFull(c.reader, payload); err != nil {
			return 0, nil, err
		}
		if !c.clientSide {
			maskPayload(payload, payload, c.readMask)
		}

		if frame.fin {
			if kind == TextMessage && !utf8.Valid(data) {
				return 0, nil, c.protocolError(1007, "invalid UTF-8 text")
			}

			return int(kind), data, nil
		}
	}
}

func (c *Conn) messageReadLimit() int {
	limit := c.MaxMessageBytes
	switch {
	case limit == 0:
		return maxMessageSize
	case limit < 0:
		return math.MaxInt
	default:
		return limit
	}
}

type dataFrame struct {
	kind   byte
	fin    bool
	length int
}

// readDataFrame handles control frames and leaves the next data payload unread.
// The caller holds readMu and passes the current message kind and remaining limit.
func (c *Conn) readDataFrame(kind byte, limit int) (dataFrame, error) {
	for {
		header := c.readBuffer[:2]
		if _, err := io.ReadFull(c.reader, header); err != nil {
			return dataFrame{}, err
		}

		if header[0]&0x70 != 0 {
			return dataFrame{}, c.protocolError(1002, "reserved bits are set")
		}

		fin := header[0]&0x80 != 0
		opcode := header[0] & 0x0f
		masked := header[1]&0x80 != 0

		// RFC 6455 §5.3 requires client frames to be masked and server frames not to be.
		if masked == c.clientSide {
			return dataFrame{}, c.protocolError(1002, "invalid masking direction")
		}

		length, err := c.readFrameLength(header[1] & 0x7f)
		if err != nil {
			return dataFrame{}, err
		}

		control := opcode&8 != 0
		if control {
			// RFC 6455 §5.5 requires control frames to be final and at most 125 bytes.
			if !fin || length > 125 {
				return dataFrame{}, c.protocolError(1002, "invalid control frame")
			}
		} else {
			switch opcode {
			case TextMessage, BinaryMessage:
				if kind != 0 {
					return dataFrame{}, c.protocolError(1002, "unexpected data frame")
				}

				kind = opcode
			case 0:
				if kind == 0 {
					return dataFrame{}, c.protocolError(1002, "unexpected continuation frame")
				}
			default:
				return dataFrame{}, c.protocolError(1002, "unknown data opcode")
			}

			if length > uint64(limit) {
				return dataFrame{}, c.protocolError(1009, "message too large")
			}
		}

		if masked {
			if _, err := io.ReadFull(c.reader, c.readMask[:]); err != nil {
				return dataFrame{}, err
			}
		}

		if !control {
			return dataFrame{kind: kind, fin: fin, length: int(length)}, nil
		}

		// RFC 6455 §5.4 allows control frames between message fragments.
		payload := c.readBuffer[:int(length)]
		if _, err := io.ReadFull(c.reader, payload); err != nil {
			return dataFrame{}, err
		}

		if masked {
			maskPayload(payload, payload, c.readMask)
		}

		if err := c.handleControl(opcode, payload); err != nil {
			return dataFrame{}, err
		}
	}
}

func (c *Conn) readFrameLength(marker byte) (uint64, error) {
	switch marker {
	case 126:
		encoded := c.readBuffer[:2]
		if _, err := io.ReadFull(c.reader, encoded); err != nil {
			return 0, err
		}

		length := uint64(binary.BigEndian.Uint16(encoded))
		// RFC 6455 §5.2 requires the shortest valid length encoding.
		if length < 126 {
			return 0, c.protocolError(1002, "non-canonical frame length")
		}

		return length, nil
	case 127:
		encoded := c.readBuffer[:8]
		if _, err := io.ReadFull(c.reader, encoded); err != nil {
			return 0, err
		}

		length := binary.BigEndian.Uint64(encoded)
		// The high bit is reserved; RFC 6455 §5.2 limits lengths to 63 bits.
		if length < 65536 || length>>63 != 0 {
			return 0, c.protocolError(1002, "invalid frame length")
		}

		return length, nil
	default:
		return uint64(marker), nil
	}
}

// maskPayload applies the repeating four-byte XOR from RFC 6455 §5.3.
// dst and src may be the same slice.
func maskPayload(dst, src []byte, mask [4]byte) {
	key := uint64(binary.LittleEndian.Uint32(mask[:]))
	key |= key << 32
	dst = dst[:len(src)]

	for len(src) >= 8 {
		binary.LittleEndian.PutUint64(dst, binary.LittleEndian.Uint64(src)^key)
		src = src[8:]
		dst = dst[8:]
	}

	for i, b := range src {
		dst[i] = b ^ mask[i&3]
	}
}

func (c *Conn) handleControl(op byte, payload []byte) error {
	switch op {
	case pingMessage:
		return c.writeControl(pongMessage, payload)
	case pongMessage:
		return nil
	case closeMessage:
		if len(payload) == 1 {
			return c.protocolError(1002, "invalid close payload")
		}

		closeErr := &CloseError{Code: CloseNoStatusReceived}
		if len(payload) >= 2 {
			code := binary.BigEndian.Uint16(payload)
			if !validCloseCode(code) {
				return c.protocolError(1002, "invalid close code")
			}

			if !utf8.Valid(payload[2:]) {
				return c.protocolError(1007, "invalid close reason")
			}

			closeErr.Code = int(code)
			closeErr.Text = string(payload[2:])
		}

		_ = c.writeControl(closeMessage, payload)
		return closeErr
	default:
		return c.protocolError(1002, "unknown control opcode")
	}
}

func (c *Conn) protocolError(code uint16, reason string) error {
	payload := []byte{byte(code >> 8), byte(code)}
	payload = append(payload, reason...)

	_ = c.writeControl(closeMessage, payload)
	return errors.New("websocket: " + reason)
}

func validCloseCode(code uint16) bool {
	// RFC 6455 §7.4.1 reserves several values for protocol use and forbids them on wire.
	return code >= 1000 && code < 5000 &&
		code != 1004 && code != 1005 && code != 1006 && code != 1015 &&
		!(code >= 1016 && code < 3000)
}

func (c *Conn) writeControl(op byte, p []byte) error {
	deadline := time.Now().Add(controlWriteTimeout)
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()

	select {
	case <-c.writeMu:
	case <-timer.C:
		return errors.New("websocket: control write deadline exceeded")
	}
	defer func() { c.writeMu <- struct{}{} }()

	c.deadlineMu.Lock()
	defer c.deadlineMu.Unlock()

	if err := c.conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	defer func() { _ = c.conn.SetWriteDeadline(c.writeLimit) }()

	return c.writeFrame(op, p)
}

// writeFrame requires the write lock.
func (c *Conn) writeFrame(op byte, p []byte) error {
	if c.closeSent {
		return net.ErrClosed
	}

	h := c.writeHeader[:2]
	if c.clientSide {
		size := len(c.writeHeader) + min(len(p), maskedWriteChunkSize)
		if len(c.maskBuffer) < size {
			c.maskBuffer = make([]byte, size)
		}

		h = c.maskBuffer[:2]
	}

	h[0] = 0x80 | op

	switch n := len(p); {
	case n < 126:
		h[1] = byte(n)
	case n <= 65535:
		h[1] = 126
		h = binary.BigEndian.AppendUint16(h, uint16(n))
	default:
		h[1] = 127
		h = binary.BigEndian.AppendUint64(h, uint64(n))
	}

	var err error
	if c.clientSide {
		h[1] |= 0x80
		mask := h[len(h) : len(h)+4]

		// RFC 6455 §5.3 requires a fresh, unpredictable key for each client frame.
		rand.Read(mask)
		err = c.writeMaskedFrame(len(h)+4, p, [4]byte(mask))
	} else {
		c.writeBufferList[0] = h
		count := 1
		if len(p) != 0 {
			c.writeBufferList[1] = p
			count++
		}

		// WriteTo consumes the slice. Reset it for each frame.
		c.writeBuffers = c.writeBufferList[:count]
		_, err = c.writeBuffers.WriteTo(c.conn)
		clear(c.writeBufferList[:])
	}

	if err != nil {
		_ = c.Close()
		return err
	}

	if op == closeMessage {
		// RFC 6455 §5.5.1 forbids data frames after Close. Record it before
		// handing the write lock to another writer.
		c.closeSent = true
	}

	return nil
}

func (c *Conn) writeMaskedFrame(headerLen int, p []byte, mask [4]byte) error {
	// The first write includes the header. The chunk size is a multiple of
	// the mask length, so each subsequent chunk starts at mask byte zero.
	for {
		n := min(len(p), maskedWriteChunkSize)
		frame := c.maskBuffer[:headerLen+n]
		maskPayload(frame[headerLen:], p[:n], mask)

		if err := writeFull(c.conn, frame); err != nil {
			return err
		}

		p = p[n:]
		if len(p) == 0 {
			return nil
		}

		headerLen = 0
	}
}

func writeFull(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}

		p = p[n:]
	}

	return nil
}

// WriteMessage writes a complete text or binary message.
func (c *Conn) WriteMessage(kind int, p []byte) error {
	if kind != TextMessage && kind != BinaryMessage {
		return errors.New("websocket: invalid message type")
	}

	if kind == TextMessage && !utf8.Valid(p) {
		return errors.New("websocket: invalid UTF-8 text")
	}

	<-c.writeMu
	defer func() { c.writeMu <- struct{}{} }()

	return c.writeFrame(byte(kind), p)
}

// ReadJSON reads one message and decodes its JSON value into v.
func (c *Conn) ReadJSON(v any) error {
	_, message, err := c.ReadMessage()
	if err != nil {
		return err
	}

	return json.Unmarshal(message, v)
}

// WriteJSON encodes v as JSON and writes it as a text message.
func (c *Conn) WriteJSON(v any) error {
	message, err := json.Marshal(v)
	if err != nil {
		return err
	}

	return c.WriteMessage(TextMessage, message)
}

// CloseError reports the close code and reason received from the peer.
type CloseError struct {
	Code int
	Text string
}

func (e *CloseError) Error() string {
	return fmt.Sprintf("websocket: close %d: %s", e.Code, e.Text)
}
