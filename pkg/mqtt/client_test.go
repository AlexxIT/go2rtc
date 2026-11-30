package mqtt

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

const testDeadline = 3 * time.Second

func pipe(t *testing.T, config Config) (*Client, net.Conn) {
	t.Helper()
	conn, broker := net.Pipe()
	client := NewClientWithConfig(conn, config)
	t.Cleanup(func() {
		_ = broker.Close()
		_ = client.Close()
	})
	if err := broker.SetDeadline(time.Now().Add(testDeadline)); err != nil {
		t.Fatal(err)
	}
	return client, broker
}

func receive(t *testing.T, broker net.Conn, want byte) []byte {
	t.Helper()
	header, body, err := readPacket(broker)
	if err != nil || header != want {
		t.Fatalf("received header %#x, body %x, error %v; want header %#x", header, body, err, want)
	}
	return body
}

func send(t *testing.T, broker net.Conn, packet ...byte) {
	t.Helper()
	if _, err := broker.Write(packet); err != nil {
		t.Fatal(err)
	}
}

func brokerPublish(topic string, payload []byte) []byte {
	m := &message{}
	m.writeByte(headerPublish)
	m.writeLen(2 + len(topic) + len(payload))
	m.writeString(topic)
	m.writeBytes(payload)
	return m.bytes()
}

func startAsync(fn func() error) <-chan error {
	result := make(chan error, 1)
	go func() { result <- fn() }()
	return result
}

func await(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(testDeadline):
		t.Fatal("operation did not finish")
		return nil
	}
}

func connected(t *testing.T, config Config) (*Client, net.Conn) {
	t.Helper()
	client, broker := pipe(t, config)
	result := startAsync(func() error { return client.Connect("camera", "user", "password") })
	receive(t, broker, headerConnect)
	send(t, broker, headerConnack, 2, 0, 0)
	if err := await(t, result); err != nil {
		t.Fatal(err)
	}
	return client, broker
}

func expectClosed(t *testing.T, broker net.Conn) {
	t.Helper()
	var b [1]byte
	if _, err := broker.Read(b[:]); !errors.Is(err, io.EOF) {
		t.Fatalf("broker read after shutdown: %v, want EOF", err)
	}
}

func publishID(t *testing.T, body []byte, topic string, payload []byte) uint16 {
	t.Helper()
	if len(body) < len(topic)+4 ||
		int(binary.BigEndian.Uint16(body)) != len(topic) ||
		string(body[2:2+len(topic)]) != topic ||
		!bytes.Equal(body[len(topic)+4:], payload) {
		t.Fatalf("unexpected PUBLISH body: %x", body)
	}
	id := binary.BigEndian.Uint16(body[len(topic)+2:])
	if id == 0 {
		t.Fatal("zero outgoing packet identifier")
	}
	return id
}

func sendPuback(t *testing.T, broker net.Conn, id uint16) {
	t.Helper()
	send(t, broker, headerPuback, 2, byte(id>>8), byte(id))
}

func TestConnect(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply []byte
		want  string
	}{
		{"accepted", []byte{headerConnack, 2, 0, 0}, ""},
		{"refused", []byte{headerConnack, 2, 0, 4}, "username or password"},
		{"bad return code", []byte{headerConnack, 2, 0, 6}, "return code 6"},
		{"bad flags", []byte{headerConnack | 1, 2, 0, 0}, "invalid CONNACK"},
		{"session present", []byte{headerConnack, 2, 1, 0}, "invalid CONNACK"},
		{"truncated", []byte{headerConnack, 1, 0}, "invalid CONNACK"},
		{"timeout", nil, "timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := Config{KeepAlive: 60 * time.Second}
			if tc.reply == nil {
				config.ConnectTimeout = 100 * time.Millisecond
			}
			client, broker := pipe(t, config)
			result := startAsync(func() error { return client.Connect("camera", "user", "pass") })
			body := receive(t, broker, headerConnect)
			want := []byte("\x00\x04MQTT\x04\xc2\x00\x3c\x00\x06camera\x00\x04user\x00\x04pass")
			if !bytes.Equal(body, want) {
				t.Fatalf("CONNECT body %x, want %x", body, want)
			}
			if tc.reply != nil {
				send(t, broker, tc.reply...)
			}
			err := await(t, result)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				if err = client.Connect("camera", "user", "pass"); err == nil {
					t.Fatal("second CONNECT succeeded")
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Connect error %v, want %q", err, tc.want)
			}
			expectClosed(t, broker)
		})
	}
}

func TestSubscribe(t *testing.T) {
	for _, tc := range []struct {
		name string
		code byte
		want string
	}{
		{"accepted", 1, ""},
		{"lower QoS", 0, ""},
		{"rejected", 0x80, "subscription rejected"},
		{"invalid", 2, "invalid SUBACK"},
		{"timeout", 0, "acknowledgment timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := Config{}
			if tc.name == "timeout" {
				config.AckTimeout = 100 * time.Millisecond
			}
			client, broker := connected(t, config)
			result := startAsync(func() error { return client.Subscribe("/camera/in") })
			body := receive(t, broker, headerSubscribe)
			if len(body) < 2 || !bytes.Equal(body[2:], []byte("\x00\x0a/camera/in\x01")) {
				t.Fatalf("unexpected SUBSCRIBE body: %x", body)
			}
			id := binary.BigEndian.Uint16(body)
			if tc.name != "timeout" {
				wrong := id + 1
				send(t, broker, headerSuback, 3, byte(wrong>>8), byte(wrong), 0x80)
				send(t, broker, headerSuback, 3, body[0], body[1], tc.code)
			}
			err := await(t, result)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("Subscribe error %v, want %q", err, tc.want)
			}
		})
	}
}

func TestConcurrentPublish(t *testing.T) {
	client, broker := connected(t, Config{})
	first := startAsync(func() error { return client.Publish("camera/out", []byte{0, 255}) })
	firstID := publishID(t, receive(t, broker, headerPublish|flagQoS1), "camera/out", []byte{0, 255})
	second := startAsync(func() error { return client.Publish("camera/out", nil) })
	secondID := publishID(t, receive(t, broker, headerPublish|flagQoS1), "camera/out", nil)
	if firstID == secondID {
		t.Fatal("concurrent publishes share a packet identifier")
	}
	sendPuback(t, broker, secondID)
	if err := await(t, second); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-first:
		t.Fatalf("out-of-order ACK completed the wrong publish: %v", err)
	default:
	}
	sendPuback(t, broker, firstID)
	if err := await(t, first); err != nil {
		t.Fatal(err)
	}
}

func TestUnexpectedAck(t *testing.T) {
	client, broker := connected(t, Config{})
	result := startAsync(func() error { return client.Publish("camera/out", nil) })
	id := publishID(t, receive(t, broker, headerPublish|flagQoS1), "camera/out", nil)
	send(t, broker, headerSuback, 3, byte(id>>8), byte(id), 1)
	if err := await(t, result); err == nil || !strings.Contains(err.Error(), "unexpected acknowledgment") {
		t.Fatalf("Publish error: %v", err)
	}
	expectClosed(t, broker)
}

func TestPacketIDAfterPublishTimeout(t *testing.T) {
	client, broker := connected(t, Config{AckTimeout: 200 * time.Millisecond})
	client.mu.Lock()
	client.nextID = 65535
	client.mu.Unlock()
	first := startAsync(func() error { return client.Publish("camera/out", nil) })
	id := publishID(t, receive(t, broker, headerPublish|flagQoS1), "camera/out", nil)
	if id != 1 {
		t.Fatalf("wrapped packet ID %d, want 1", id)
	}
	if err := await(t, first); !errors.Is(err, ErrAckTimeout) {
		t.Fatalf("Publish error: %v", err)
	}

	client.mu.Lock()
	client.nextID = 65535
	client.mu.Unlock()
	second := startAsync(func() error { return client.Publish("camera/out", nil) })
	secondID := publishID(t, receive(t, broker, headerPublish|flagQoS1), "camera/out", nil)
	if secondID != 2 {
		t.Fatalf("packet ID %d after timeout, want 2", secondID)
	}
	sendPuback(t, broker, id) // Late ACK must not match the second publish.
	// A following PUBLISH proves the reader processed the late ACK first.
	send(t, broker, brokerPublish("camera/in", nil)...)
	if _, _, err := client.Read(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-second:
		t.Fatalf("late ACK completed the second publish: %v", err)
	default:
	}
	sendPuback(t, broker, secondID)
	if err := await(t, second); err != nil {
		t.Fatal(err)
	}

	client.mu.Lock()
	client.nextID = 65535
	client.mu.Unlock()
	third := startAsync(func() error { return client.Publish("camera/out", nil) })
	if got := publishID(t, receive(t, broker, headerPublish|flagQoS1), "camera/out", nil); got != id {
		t.Fatalf("packet ID %d was not released by its late ACK", id)
	}
	sendPuback(t, broker, id)
	if err := await(t, third); err != nil {
		t.Fatal(err)
	}
}

func TestPacketIDExhaustion(t *testing.T) {
	client, _ := connected(t, Config{})
	client.mu.Lock()
	for id := 1; id <= 65535; id++ {
		client.pending[uint16(id)] = pendingAck{kind: headerPuback}
	}
	client.mu.Unlock()
	if err := client.Publish("camera/out", nil); err == nil || !strings.Contains(err.Error(), "exhausted") {
		t.Fatalf("Publish error: %v", err)
	}
}

func TestReadPublish(t *testing.T) {
	client, broker := connected(t, Config{})
	send(t, broker, brokerPublish("camera/in", nil)...)
	send(t, broker, newPublishQoS1(1234, "camera/in", []byte{0, 255}).bytes()...)
	if body := receive(t, broker, headerPuback); !bytes.Equal(body, []byte{4, 210}) {
		t.Fatalf("PUBACK body %x", body)
	}
	for _, want := range [][]byte{nil, {0, 255}} {
		topic, payload, err := client.Read()
		if err != nil || topic != "camera/in" || !bytes.Equal(payload, want) {
			t.Fatalf("Read = %q, %x, %v; want camera/in, %x", topic, payload, err, want)
		}
	}
}

func TestKeepAlive(t *testing.T) {
	client, broker := connected(t, Config{
		KeepAlive:   20 * time.Millisecond,
		PingTimeout: 100 * time.Millisecond,
	})
	for range 3 {
		if body := receive(t, broker, headerPingreq); len(body) != 0 {
			t.Fatalf("nonempty PINGREQ: %x", body)
		}
		send(t, broker, headerPingresp, 0)
	}
	receive(t, broker, headerPingreq)
	result := startAsync(func() error {
		_, _, err := client.Read()
		return err
	})
	if err := await(t, result); err == nil || !strings.Contains(err.Error(), "PINGRESP timeout") {
		t.Fatalf("Read error: %v", err)
	}
	expectClosed(t, broker)
}

func TestClose(t *testing.T) {
	client, broker := connected(t, Config{})
	publishResult := startAsync(func() error { return client.Publish("camera/out", nil) })
	receive(t, broker, headerPublish|flagQoS1) // Leave the publish waiting for PUBACK.
	// Reading the packet can finish just before the writer releases its lock.
	client.writeLock <- struct{}{}
	<-client.writeLock
	read := startAsync(func() error {
		_, _, err := client.Read()
		return err
	})
	closed := startAsync(client.Close)
	alsoClosed := startAsync(client.Close)
	if body := receive(t, broker, headerDisconnect); len(body) != 0 {
		t.Fatalf("nonempty DISCONNECT: %x", body)
	}
	for _, result := range []<-chan error{closed, alsoClosed} {
		if err := await(t, result); err != nil {
			t.Fatal(err)
		}
	}
	for _, result := range []<-chan error{publishResult, read} {
		if err := await(t, result); !errors.Is(err, net.ErrClosed) {
			t.Fatalf("operation error: %v, want closed connection", err)
		}
	}
	expectClosed(t, broker)
}

func TestCloseWithBlockedWrite(t *testing.T) {
	client, broker := connected(t, Config{})
	publishResult := startAsync(func() error { return client.Publish("camera/out", []byte("payload")) })
	var header [1]byte
	if _, err := io.ReadFull(broker, header[:]); err != nil {
		t.Fatal(err)
	}
	// net.Pipe keeps the write blocked until the broker consumes the whole packet.
	if err := await(t, startAsync(client.Close)); err != nil {
		t.Fatal(err)
	}
	if err := await(t, publishResult); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("blocked publish error: %v, want closed connection", err)
	}
	expectClosed(t, broker)
}

func TestCloseWithUnresponsiveBroker(t *testing.T) {
	client, _ := connected(t, Config{})
	// The broker never reads DISCONNECT. Even the graceful close is bounded.
	if err := await(t, startAsync(client.Close)); err != nil {
		t.Fatal(err)
	}
}

func TestPublishWriteTimeoutClosesConnection(t *testing.T) {
	client, broker := connected(t, Config{AckTimeout: 50 * time.Millisecond})
	// The broker never reads PUBLISH, so the operation timeout must cap the write.
	err := await(t, startAsync(func() error { return client.Publish("camera/out", nil) }))
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Publish error: %v, want deadline exceeded", err)
	}
	expectClosed(t, broker)
	if _, _, err = client.Read(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Read after write timeout = %v, want deadline exceeded", err)
	}
}

func TestQueuedPublishTimeoutDoesNotWrite(t *testing.T) {
	client, broker := connected(t, Config{AckTimeout: 60 * time.Millisecond})
	client.writeLock <- struct{}{}
	locked := true
	defer func() {
		if locked {
			<-client.writeLock
		}
	}()
	result := startAsync(func() error { return client.Publish("camera/out", nil) })
	deadline := time.Now().Add(testDeadline)
	for {
		client.mu.Lock()
		pending := len(client.pending)
		client.mu.Unlock()
		if pending != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("publish did not register")
		}
		time.Sleep(time.Millisecond)
	}
	if err := await(t, result); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("queued Publish error: %v, want deadline exceeded", err)
	}
	<-client.writeLock
	locked = false
	if err := broker.SetReadDeadline(time.Now().Add(30 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	if _, err := broker.Read(b[:]); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("queued Publish wrote packet header %x: %v", b[0], err)
	}
	_ = broker.SetReadDeadline(time.Time{})

	next := startAsync(func() error { return client.Publish("camera/out", nil) })
	id := publishID(t, receive(t, broker, headerPublish|flagQoS1), "camera/out", nil)
	sendPuback(t, broker, id)
	if err := await(t, next); err != nil {
		t.Fatalf("Publish after queued timeout: %v", err)
	}
}

func TestMessageQueue(t *testing.T) {
	client, broker := connected(t, Config{})
	for range cap(client.messages) {
		send(t, broker, brokerPublish("camera/in", nil)...)
	}
	result := startAsync(func() error { return client.Publish("camera/out", nil) })
	id := publishID(t, receive(t, broker, headerPublish|flagQoS1), "camera/out", nil)
	sendPuback(t, broker, id)
	if err := await(t, result); err != nil {
		t.Fatal(err)
	}

	send(t, broker, newPublishQoS1(7, "camera/in", nil).bytes()...)
	expectClosed(t, broker) // Overflow closes the connection without ACKing the extra message.
	for range cap(client.messages) {
		if _, _, err := client.Read(); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := client.Read(); err == nil || !strings.Contains(err.Error(), "queue full") {
		t.Fatalf("Read error: %v", err)
	}
}

func TestPublishFromHandler(t *testing.T) {
	client, broker := connected(t, Config{})
	handler := startAsync(func() error {
		_, payload, err := client.Read()
		if err != nil {
			return err
		}
		if err = client.Publish("camera/out", payload); err != nil {
			return err
		}
		return client.Close()
	})
	send(t, broker, newPublishQoS1(7, "camera/in", []byte("response")).bytes()...)
	receive(t, broker, headerPuback)
	id := publishID(t, receive(t, broker, headerPublish|flagQoS1), "camera/out", []byte("response"))
	sendPuback(t, broker, id)
	receive(t, broker, headerDisconnect)
	if err := await(t, handler); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, broker)
}

func TestReadPropagatesPubackWriteError(t *testing.T) {
	conn, peer := net.Pipe()
	failure := errors.New("failed to write PUBACK")
	client := NewClient(failPubackConn{conn, failure})
	t.Cleanup(func() {
		_ = peer.Close()
		_ = client.Close()
	})
	if err := peer.SetDeadline(time.Now().Add(testDeadline)); err != nil {
		t.Fatal(err)
	}
	connected := startAsync(func() error { return client.Connect("camera", "", "") })
	receive(t, peer, headerConnect)
	send(t, peer, headerConnack, 2, 0, 0)
	if err := await(t, connected); err != nil {
		t.Fatal(err)
	}
	send(t, peer, newPublishQoS1(1, "camera/in", nil).bytes()...)
	expectClosed(t, peer)
	if _, _, err := client.Read(); !errors.Is(err, failure) {
		t.Fatalf("Read error: %v, want %v", err, failure)
	}
}

type failPubackConn struct {
	net.Conn
	err error
}

func (c failPubackConn) Write(b []byte) (int, error) {
	if b[0] == headerPuback {
		return 0, c.err
	}
	return c.Conn.Write(b)
}

func TestConnectTimeoutWhileWriting(t *testing.T) {
	client, broker := pipe(t, Config{ConnectTimeout: 50 * time.Millisecond})
	if err := await(t, startAsync(func() error { return client.Connect("camera", "", "") })); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Connect error: %v, want deadline exceeded", err)
	}
	expectClosed(t, broker)
}

func TestCloseDuringConnect(t *testing.T) {
	client, broker := pipe(t, Config{})
	result := startAsync(func() error { return client.Connect("camera", "", "") })
	receive(t, broker, headerConnect)
	if err := await(t, startAsync(client.Close)); err != nil {
		t.Fatal(err)
	}
	if err := await(t, result); err == nil {
		t.Fatal("Connect succeeded without CONNACK")
	}
	expectClosed(t, broker)
}

func TestMalformedPacket(t *testing.T) {
	oversized := &message{}
	oversized.writeByte(headerPublish)
	oversized.writeLen(maxPacketSize + 1)
	for _, tc := range []struct {
		name   string
		packet []byte
		want   string
	}{
		{"short topic length", []byte{headerPublish, 1, 0}, "truncated PUBLISH topic length"},
		{"short topic", []byte{headerPublish, 3, 0, 2, 'a'}, "truncated PUBLISH topic"},
		{"empty topic", []byte{headerPublish, 2, 0, 0}, "invalid PUBLISH topic"},
		{"short publish ID", []byte{headerPublish | flagQoS1, 4, 0, 1, 'a', 0}, "truncated PUBLISH packet identifier"},
		{"zero publish ID", []byte{headerPublish | flagQoS1, 5, 0, 1, 'a', 0, 0}, "zero PUBLISH packet identifier"},
		{"duplicate QoS 0", []byte{headerPublish | 8, 3, 0, 1, 'a'}, "unsupported PUBLISH flags"},
		{"QoS 2", []byte{headerPublish | 4, 5, 0, 1, 'a', 0, 1}, "unsupported PUBLISH flags"},
		{"short PUBACK", []byte{headerPuback, 1, 0}, "invalid acknowledgment length"},
		{"long PUBACK", []byte{headerPuback, 3, 0, 1, 0}, "invalid acknowledgment length"},
		{"zero ACK ID", []byte{headerSuback, 3, 0, 0, 1}, "zero acknowledgment packet identifier"},
		{"bad flags", []byte{headerPuback | 1, 2, 0, 1}, "unsupported packet header"},
		{"long PINGRESP", []byte{headerPingresp, 1, 0}, "invalid PINGRESP length"},
		{"oversized packet", oversized.bytes(), "packet exceeds size limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, broker := connected(t, Config{})
			send(t, broker, tc.packet...)
			expectClosed(t, broker)
			if _, _, err := client.Read(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Read error: %v, want %q", err, tc.want)
			}
		})
	}
}
