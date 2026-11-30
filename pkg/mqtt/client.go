package mqtt

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

const Timeout = 5 * time.Second
const disconnectTimeout = 100 * time.Millisecond
const messageQueueSize = 32

var ErrAckTimeout = errors.New("mqtt: acknowledgment timeout")

// Config controls MQTT timeouts. Zero values use the defaults in NewClient.
type Config struct {
	ConnectTimeout time.Duration
	KeepAlive      time.Duration
	PingTimeout    time.Duration
	AckTimeout     time.Duration // Total time to send a publish or subscribe and receive its ACK.
}

type pendingAck struct {
	kind   byte
	result chan error // nil after timeout; the ID stays reserved until its ACK
}

type incoming struct {
	topic   string
	payload []byte
}

// Client owns one MQTT 3.1.1 connection. Call Connect once before using it.
type Client struct {
	conn   net.Conn
	config Config

	writeLock chan struct{}
	mu        sync.Mutex
	started   bool
	ready     bool
	err       error
	nextID    uint16
	pending   map[uint16]pendingAck
	pong      chan struct{}

	messages chan incoming
	done     chan struct{}
}

func NewClient(conn net.Conn) *Client {
	return NewClientWithConfig(conn, Config{})
}

func NewClientWithConfig(conn net.Conn, config Config) *Client {
	if config.ConnectTimeout <= 0 {
		config.ConnectTimeout = Timeout
	}
	if config.KeepAlive <= 0 {
		config.KeepAlive = 30 * time.Second
	}
	if config.PingTimeout <= 0 {
		config.PingTimeout = Timeout
	}
	if config.AckTimeout <= 0 {
		config.AckTimeout = Timeout
	}
	return &Client{
		conn: conn, config: config, writeLock: make(chan struct{}, 1),
		pending: make(map[uint16]pendingAck), messages: make(chan incoming, messageQueueSize),
		done: make(chan struct{}),
	}
}

func (c *Client) Connect(clientID, username, password string) (err error) {
	c.mu.Lock()
	switch {
	case c.err != nil:
		err = c.err
	case c.started:
		err = errors.New("mqtt: Connect called more than once")
	default:
		c.started = true
	}
	c.mu.Unlock()
	if err != nil {
		return err
	}

	defer func() {
		if err != nil {
			err = fmt.Errorf("mqtt: connect: %w", err)
			c.shutdown(err, false)
		}
	}()

	if c.config.KeepAlive > 65535*time.Second {
		return errors.New("keep-alive exceeds 65535 seconds")
	}
	// The wire interval has one-second resolution. Never advertise less than
	// the interval used by the ping loop.
	seconds := uint16((c.config.KeepAlive + time.Second - 1) / time.Second)
	msg := newConnect(clientID, username, password, seconds)
	if err = msg.err; err != nil {
		return err
	}

	deadline := time.Now().Add(c.config.ConnectTimeout)
	if err = c.conn.SetReadDeadline(deadline); err != nil {
		return err
	}
	if _, err = c.write(msg.bytes(), deadline); err != nil {
		return err
	}
	header, body, err := readPacket(c.conn)
	if err != nil {
		return err
	}
	if err = checkConnack(header, body); err != nil {
		return err
	}
	if err = c.conn.SetReadDeadline(time.Time{}); err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	c.ready = true
	go c.readLoop()
	go c.pingLoop()
	return nil
}

func (c *Client) Subscribe(topic string) error {
	return c.send(headerSuback, func(id uint16) *message {
		return newSubscribe(id, topic)
	})
}

func (c *Client) Publish(topic string, payload []byte) error {
	return c.send(headerPuback, func(id uint16) *message {
		return newPublishQoS1(id, topic, payload)
	})
}

func (c *Client) send(kind byte, encode func(uint16) *message) error {
	id, result, err := c.register(kind)
	if err != nil {
		return err
	}
	msg := encode(id)
	if err = msg.err; err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}
	now := time.Now()
	deadline := now.Add(c.config.AckTimeout)
	if started, writeErr := c.write(msg.bytes(), now.Add(min(Timeout, c.config.AckTimeout))); writeErr != nil {
		if !started {
			c.mu.Lock()
			delete(c.pending, id)
			c.mu.Unlock()
		}
		return writeErr
	}

	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case err = <-result:
		return err
	case <-timer.C:
	case <-c.done:
	}

	// Resolve an ACK that arrived concurrently with the timeout or closure
	// before changing the reservation.
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case err = <-result:
		return err
	default:
	}
	if c.err != nil {
		return c.err
	}
	c.pending[id] = pendingAck{kind: kind}
	return ErrAckTimeout
}

func (c *Client) register(kind byte) (uint16, chan error, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return 0, nil, c.err
	}
	if !c.ready {
		return 0, nil, errors.New("mqtt: not connected")
	}
	for range 65535 {
		c.nextID++
		if c.nextID == 0 {
			c.nextID = 1
		}
		if _, used := c.pending[c.nextID]; !used {
			result := make(chan error, 1)
			c.pending[c.nextID] = pendingAck{kind, result}
			return c.nextID, result, nil
		}
	}
	return 0, nil, errors.New("mqtt: packet identifier space exhausted")
}

// Read returns application PUBLISH messages, or the terminal connection error.
func (c *Client) Read() (string, []byte, error) {
	select {
	case msg := <-c.messages:
		return msg.topic, msg.payload, nil
	case <-c.done:
		// Deliver messages already received before reporting the terminal error.
		select {
		case msg := <-c.messages:
			return msg.topic, msg.payload, nil
		default:
			return "", nil, c.connectionError()
		}
	}
}

func (c *Client) readLoop() {
	for {
		header, body, err := readPacket(c.conn)
		if err == nil {
			err = c.handlePacket(header, body)
		}
		if err != nil {
			c.shutdown(fmt.Errorf("mqtt: receive: %w", err), false)
			return
		}
	}
}

func (c *Client) handlePacket(header byte, body []byte) error {
	switch {
	case header&0xF0 == headerPublish:
		msg, id, err := decodePublish(header, body)
		if err != nil {
			return err
		}
		// The reader is the only sender, so space cannot disappear before
		// enqueueing. Do not ACK a message that cannot be delivered.
		if len(c.messages) == cap(c.messages) {
			return errors.New("incoming message queue full")
		}
		if id != 0 {
			if _, err = c.write(newPuback(id).bytes(), time.Now().Add(Timeout)); err != nil {
				return err
			}
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.err != nil {
			return c.err
		}
		c.messages <- msg
		return nil

	case header == headerPuback || header == headerSuback:
		id, rejected, err := decodeAck(header, body)
		if err != nil {
			return err
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		ack, ok := c.pending[id]
		if !ok {
			return nil // An unsolicited or duplicate ACK cannot complete an operation.
		}
		if ack.kind != header {
			return fmt.Errorf("unexpected acknowledgment %#x for packet ID %d (want %#x)", header, id, ack.kind)
		}
		if ack.result != nil {
			if rejected {
				err = errors.New("mqtt: subscription rejected")
			}
			ack.result <- err
		}
		delete(c.pending, id)
		return nil

	case header == headerPingresp:
		if len(body) != 0 {
			return errors.New("invalid PINGRESP length")
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.pong == nil {
			return errors.New("unexpected PINGRESP")
		}
		close(c.pong)
		c.pong = nil
		return nil

	default:
		return fmt.Errorf("unsupported packet header %#x", header)
	}
}

func (c *Client) pingLoop() {
	ticker := time.NewTicker(c.config.KeepAlive)
	defer ticker.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-ticker.C:
		}

		pong := make(chan struct{})
		c.mu.Lock()
		if c.err != nil {
			c.mu.Unlock()
			return
		}
		c.pong = pong
		c.mu.Unlock()
		if _, err := c.write([]byte{headerPingreq, 0}, time.Now().Add(Timeout)); err != nil {
			c.shutdown(fmt.Errorf("mqtt: send: %w", err), false)
			return
		}

		timer := time.NewTimer(c.config.PingTimeout)
		select {
		case <-pong:
			timer.Stop()
		case <-timer.C:
			select {
			case <-pong:
			default:
				c.shutdown(errors.New("mqtt: PINGRESP timeout"), false)
				return
			}
		case <-c.done:
			timer.Stop()
			return
		}
	}
}

// write reports whether the packet write started. A packet that expires while
// queued behind another writer can be dropped without closing the connection.
func (c *Client) write(packet []byte, deadline time.Time) (bool, error) {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case c.writeLock <- struct{}{}:
		defer func() { <-c.writeLock }()
	case <-timer.C:
		return false, os.ErrDeadlineExceeded
	case <-c.done:
		return false, c.connectionError()
	}
	if err := c.connectionError(); err != nil {
		return false, err
	}
	if !time.Now().Before(deadline) {
		return false, os.ErrDeadlineExceeded
	}
	started, err := writePacket(c.conn, packet, deadline)
	if err != nil {
		if !started && errors.Is(err, os.ErrDeadlineExceeded) {
			return false, err
		}
		c.shutdown(fmt.Errorf("mqtt: send: %w", err), false)
		return started, c.connectionError()
	}
	return started, nil
}

// writePacket reports whether conn.Write was called.
func writePacket(conn net.Conn, packet []byte, deadline time.Time) (bool, error) {
	if err := conn.SetWriteDeadline(deadline); err != nil {
		return false, err
	}
	if !time.Now().Before(deadline) {
		return false, os.ErrDeadlineExceeded
	}
	n, err := conn.Write(packet)
	if err != nil {
		return true, err
	}
	if n != len(packet) {
		return true, io.ErrShortWrite
	}
	_ = conn.SetWriteDeadline(time.Time{})
	return true, nil
}

func (c *Client) connectionError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *Client) shutdown(err error, graceful bool) {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	c.pending = nil
	c.pong = nil
	close(c.done)
	ready := c.ready
	c.mu.Unlock()

	// Skip DISCONNECT if a write is already in progress. Closing the socket
	// interrupts that write and the packet reader.
	if graceful && ready {
		select {
		case c.writeLock <- struct{}{}:
			_, _ = writePacket(c.conn, []byte{headerDisconnect, 0}, time.Now().Add(disconnectTimeout))
			<-c.writeLock
		default:
		}
	}
	_ = c.conn.Close()
}

func (c *Client) Close() error {
	c.shutdown(net.ErrClosed, true)
	return nil
}
