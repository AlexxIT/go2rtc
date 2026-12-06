package websocket

import (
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

	continuationMessage = 0
	closeMessage        = 8
	pingMessage         = 9
	pongMessage         = 10
)

// RFC 6455 §5.2: frame flags, opcode and payload length fields.
const (
	finBit            = 0x80
	reservedBits      = 0x70
	opcodeMask        = 0x0F
	controlBit        = 0x08
	maskBit           = 0x80
	payloadLenMask    = 0x7F
	length16          = 126 // followed by a 16-bit payload length
	length64          = 127 // followed by a 64-bit payload length
	maxControlPayload = 125

	frameHeaderSize    = 2 // flags, opcode, mask bit and length indicator
	maskSize           = 4 // client masking key, RFC 6455 §5.3
	maxFrameHeaderSize = frameHeaderSize + 8 + maskSize
)

// RFC 6455 §7.4: close status codes and reserved ranges.
const (
	closeNormalClosure   = 1000
	closeProtocolError   = 1002
	closeUnsupportedData = 1003
	closeReserved        = 1004
	// CloseNoStatusReceived is returned when a close frame has no status code.
	CloseNoStatusReceived = 1005
	closeAbnormalClosure  = 1006
	closeInvalidPayload   = 1007
	closeMessageTooBig    = 1009
	closeTLSHandshake     = 1015
	closeReservedStart    = 1016
	closeRegisteredStart  = 3000
	closeCodeLimit        = 5000
)

const (
	// Bound message allocation before trusting a peer-provided frame length.
	maxMessageSize = 16 << 20 // 16 MiB
	// Reuse a bounded scratch buffer instead of copying an entire media message.
	maskedWriteChunkSize = 32 << 10 // 32 KiB
	// A blocked writer must not stall processing of control frames indefinitely.
	controlWriteTimeout = 5 * time.Second
)

// Conn is a WebSocket message connection. Reads and writes may proceed
// concurrently; each direction serializes access to its own framing state.
// Control frames are handled while reading, without a background goroutine.
type Conn struct {
	conn       net.Conn
	clientSide bool
	closeOnce  sync.Once

	// The read lock protects both the reader and per-frame scratch space.
	readMu     sync.Mutex
	reader     io.Reader
	readBuffer [maxControlPayload]byte
	readMask   [maskSize]byte

	// A channel lock lets control writes bound the time spent waiting for
	// another writer, unlike a mutex. Hold it across the entire frame.
	writeMu         chan struct{}
	writeHeader     [maxFrameHeaderSize]byte
	writeBufferList [2][]byte
	writeBuffers    net.Buffers
	maskBuffer      []byte
	closeSent       bool

	// Protect the caller's write deadline while control writes temporarily
	// replace it with their own deadline.
	deadlineMu sync.Mutex
	writeLimit time.Time

	// MaxMessageBytes sets the maximum complete message size. Zero uses the
	// default limit of 16 MiB; a negative value disables the configurable limit.
	// It must not be modified concurrently with reads.
	MaxMessageBytes int
}

// newConn accepts an existing reader to preserve data buffered during server
// hijacking. The client connection returned by xnet.Open is already buffered.
func newConn(conn net.Conn, reader io.Reader, clientSide bool) *Conn {
	if reader == nil {
		reader = conn
	}

	// One token represents an available write lock.
	writeMu := make(chan struct{}, 1)
	writeMu <- struct{}{}

	return &Conn{
		conn:       conn,
		reader:     reader,
		clientSide: clientSide,
		writeMu:    writeMu,
	}
}

// ReadMessage reads the next complete text or binary message. Fragments are
// assembled into a caller-owned slice; control frames are not returned.
func (c *Conn) ReadMessage() (_ int, _ []byte, err error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	// After a frame read fails, its boundaries may no longer be recoverable.
	defer func() {
		if err != nil {
			_ = c.Close()
		}
	}()

	var data []byte
	// Zero means that no fragmented message is in progress.
	var kind byte
	limit := c.messageReadLimit()

	for {
		frame, err := c.readDataFrame(kind, limit-len(data))
		if err != nil {
			return 0, nil, err
		}

		kind = frame.kind

		// Append directly into the message buffer; no intermediate frame copy.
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
			// A UTF-8 code point may span multiple fragments. Validate only
			// after the entire text message has been assembled.
			if kind == TextMessage && !utf8.Valid(data) {
				return 0, nil, c.protocolError(closeInvalidPayload, "invalid UTF-8 text")
			}

			return int(kind), data, nil
		}
	}
}

// WriteMessage writes a complete text or binary message as a single frame.
// Hold the write lock until all bytes have been sent to prevent interleaving.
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

func (c *Conn) LocalAddr() net.Addr {
	return c.conn.LocalAddr()
}

func (c *Conn) RemoteAddr() net.Addr {
	return c.conn.RemoteAddr()
}

// SetDeadline updates both deadlines, including the write deadline state
// used to restore application deadlines after control frames.
func (c *Conn) SetDeadline(t time.Time) error {
	if err := c.SetWriteDeadline(t); err != nil {
		return err
	}
	return c.SetReadDeadline(t)
}

func (c *Conn) SetReadDeadline(t time.Time) error {
	return c.conn.SetReadDeadline(t)
}

// SetWriteDeadline records the application deadline so temporary control
// frame deadlines can be restored without racing another caller.
func (c *Conn) SetWriteDeadline(t time.Time) error {
	c.deadlineMu.Lock()
	defer c.deadlineMu.Unlock()

	if err := c.conn.SetWriteDeadline(t); err != nil {
		return err
	}

	c.writeLimit = t
	return nil
}

// Close terminates the transport without waiting for the peer or acquiring
// the frame locks. It is safe to call while a read or write is blocked.
func (c *Conn) Close() error {
	var err error
	c.closeOnce.Do(func() { err = closeConn(c.conn) })
	return err
}

type dataFrame struct {
	kind   byte
	fin    bool
	length int
}

// messageReadLimit returns the total message budget. Readers subtract the
// bytes already consumed before accepting another data frame.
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

// readDataFrame handles control frames and leaves the next data payload unread.
// The caller holds readMu and passes the current message kind and remaining limit.
func (c *Conn) readDataFrame(kind byte, limit int) (dataFrame, error) {
	for {
		header := c.readBuffer[:frameHeaderSize]
		if _, err := io.ReadFull(c.reader, header); err != nil {
			return dataFrame{}, err
		}

		// No extensions are negotiated, so all reserved bits must be zero.
		if header[0]&reservedBits != 0 {
			return dataFrame{}, c.protocolError(closeProtocolError, "reserved bits are set")
		}

		fin := header[0]&finBit != 0
		opcode := header[0] & opcodeMask
		masked := header[1]&maskBit != 0

		// RFC 6455 §5.3 requires client frames to be masked and server frames not to be.
		if masked == c.clientSide {
			return dataFrame{}, c.protocolError(closeProtocolError, "invalid masking direction")
		}

		length, err := c.readFrameLength(header[1] & payloadLenMask)
		if err != nil {
			return dataFrame{}, err
		}

		control := opcode&controlBit != 0
		if control {
			// RFC 6455 §5.5 requires control frames to be final and at most 125 bytes.
			if !fin || length > maxControlPayload {
				return dataFrame{}, c.protocolError(closeProtocolError, "invalid control frame")
			}
		} else {
			switch opcode {
			case TextMessage, BinaryMessage:
				if kind != 0 {
					return dataFrame{}, c.protocolError(closeProtocolError, "unexpected data frame")
				}

				kind = opcode
			case continuationMessage:
				// Continuations inherit the opcode of the first data frame.
				if kind == 0 {
					return dataFrame{}, c.protocolError(closeProtocolError, "unexpected continuation frame")
				}
			default:
				return dataFrame{}, c.protocolError(closeProtocolError, "unknown data opcode")
			}

			// Check the remaining message budget before converting to int
			// or allocating payload storage, including on 32-bit systems.
			if length > uint64(limit) {
				return dataFrame{}, c.protocolError(closeMessageTooBig, "message too large")
			}
		}

		if masked {
			if _, err := io.ReadFull(c.reader, c.readMask[:]); err != nil {
				return dataFrame{}, err
			}
		}

		// Only the header and mask have been consumed. The caller chooses
		// whether to assemble a message or stream the payload incrementally.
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

// readFrameLength decodes the wire length without allocating a payload.
// Reject non-minimal encodings and lengths with the reserved high bit set.
func (c *Conn) readFrameLength(marker byte) (uint64, error) {
	switch marker {
	case length16:
		encoded := c.readBuffer[:2]
		if _, err := io.ReadFull(c.reader, encoded); err != nil {
			return 0, err
		}

		length := uint64(binary.BigEndian.Uint16(encoded))
		// RFC 6455 §5.2 requires the shortest valid length encoding.
		if length < length16 {
			return 0, c.protocolError(closeProtocolError, "non-canonical frame length")
		}

		return length, nil
	case length64:
		encoded := c.readBuffer[:8]
		if _, err := io.ReadFull(c.reader, encoded); err != nil {
			return 0, err
		}

		length := binary.BigEndian.Uint64(encoded)
		// The high bit is reserved; RFC 6455 §5.2 limits lengths to 63 bits.
		if length <= math.MaxUint16 || length > math.MaxInt64 {
			return 0, c.protocolError(closeProtocolError, "invalid frame length")
		}

		return length, nil
	default:
		return uint64(marker), nil
	}
}

// handleControl consumes frames internally, even between data fragments.
// The close status is returned to the reader instead of as a data message.
func (c *Conn) handleControl(op byte, payload []byte) error {
	switch op {
	case pingMessage:
		return c.writeControl(pongMessage, payload)
	case pongMessage:
		return nil
	case closeMessage:
		if len(payload) == 1 {
			return c.protocolError(closeProtocolError, "invalid close payload")
		}

		closeErr := &CloseError{Code: CloseNoStatusReceived}
		if len(payload) >= 2 {
			code := binary.BigEndian.Uint16(payload)
			if !validCloseCode(code) {
				return c.protocolError(closeProtocolError, "invalid close code")
			}

			if !utf8.Valid(payload[2:]) {
				return c.protocolError(closeInvalidPayload, "invalid close reason")
			}

			closeErr.Code = int(code)
			closeErr.Text = string(payload[2:])
		}

		// Acknowledge the peer's Close before the read path closes the transport.
		_ = c.writeControl(closeMessage, payload)
		return closeErr
	default:
		return c.protocolError(closeProtocolError, "unknown control opcode")
	}
}

// protocolError attempts to report the violation to the peer. The caller
// closes the connection even if the Close frame cannot be delivered.
func (c *Conn) protocolError(code uint16, reason string) error {
	payload := []byte{byte(code >> 8), byte(code)}
	payload = append(payload, reason...)

	_ = c.writeControl(closeMessage, payload)
	return errors.New("websocket: " + reason)
}

func validCloseCode(code uint16) bool {
	// RFC 6455 §7.4.1 reserves several values for protocol use and forbids them on wire.
	return code >= closeNormalClosure && code < closeCodeLimit &&
		code != closeReserved && code != CloseNoStatusReceived &&
		code != closeAbnormalClosure && code != closeTLSHandshake &&
		!(code >= closeReservedStart && code < closeRegisteredStart)
}

// writeControl bounds both lock acquisition and the network write with a
// single deadline, so the read path cannot wait indefinitely behind media.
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

	// Use an independent deadline even if the application's media deadline
	// has expired. Restore the application deadline before releasing the lock.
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

	// Reserve space for the largest header (including the client mask).
	// Client frames use a reusable buffer for header and masked payload.
	h := c.writeHeader[:frameHeaderSize]
	if c.clientSide {
		size := len(c.writeHeader) + min(len(p), maskedWriteChunkSize)
		if len(c.maskBuffer) < size {
			c.maskBuffer = make([]byte, size)
		}

		h = c.maskBuffer[:frameHeaderSize]
	}

	h[0] = finBit | op

	switch n := len(p); {
	case n < length16:
		h[1] = byte(n)
	case n <= math.MaxUint16:
		h[1] = length16
		h = binary.BigEndian.AppendUint16(h, uint16(n))
	default:
		h[1] = length64
		h = binary.BigEndian.AppendUint64(h, uint64(n))
	}

	var err error
	if c.clientSide {
		h[1] |= maskBit
		mask := h[len(h) : len(h)+maskSize]

		// RFC 6455 §5.3 requires a fresh, unpredictable key for each client frame.
		rand.Read(mask)
		err = c.writeMaskedFrame(len(h)+maskSize, p, [maskSize]byte(mask))
	} else {
		// Server payloads are unmasked. Keep header and payload separate to
		// avoid copying media and allow vectored writes where supported.
		c.writeBufferList[0] = h
		count := 1
		if len(p) != 0 {
			c.writeBufferList[1] = p
			count++
		}

		// WriteTo consumes the slice. Reset it for each frame.
		c.writeBuffers = c.writeBufferList[:count]
		_, err = c.writeBuffers.WriteTo(c.conn)
		// Do not retain references to the caller's payload after writing.
		clear(c.writeBufferList[:])
	}

	if err != nil {
		// A partial frame cannot be safely retried on the same connection.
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

// writeMaskedFrame writes one frame in bounded chunks without changing the
// caller's payload. The chunks are transport writes, not WebSocket fragments.
func (c *Conn) writeMaskedFrame(headerLen int, p []byte, mask [maskSize]byte) error {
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

// maskPayload applies the repeating four-byte XOR from RFC 6455 §5.3.
// dst and src may be the same slice.
func maskPayload(dst, src []byte, mask [maskSize]byte) {
	// Repeat the mask across a 64-bit word to process eight bytes
	// at a time without requiring aligned input.
	key := uint64(binary.LittleEndian.Uint32(mask[:]))
	key |= key << 32
	dst = dst[:len(src)]

	for len(src) >= 8 {
		binary.LittleEndian.PutUint64(dst, binary.LittleEndian.Uint64(src)^key)
		src = src[8:]
		dst = dst[8:]
	}

	for i, b := range src {
		dst[i] = b ^ mask[i%maskSize]
	}
}

// writeFull handles short writes without silently truncating a frame.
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

func closeConn(conn net.Conn) error {
	// Interrupt pending I/O, including TLS writes, before closing the socket.
	_ = conn.SetDeadline(time.Now())
	return conn.Close()
}

// CloseError reports the close code and reason received from the peer.
type CloseError struct {
	Code int
	Text string
}

func (e *CloseError) Error() string {
	return fmt.Sprintf("websocket: close %d: %s", e.Code, e.Text)
}
