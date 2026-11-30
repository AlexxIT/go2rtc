package iot

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net"
	"net/rpc"
	"os"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/mqtt"
)

const (
	packetConnect    = 0x10
	packetConnack    = 0x20
	packetPublish    = 0x30
	packetPuback     = 0x40
	packetSubscribe  = 0x82
	packetSuback     = 0x90
	packetDisconnect = 0xE0
	packetQOS1       = 0x02
)

func TestRPCOverMQTT(t *testing.T) {
	conn, broker := net.Pipe()
	defer broker.Close()
	codec := &Codec{mqtt: mqtt.NewClient(conn), devKey: "test-key", devTopic: "test-device"}
	defer codec.Close()
	if err := broker.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}

	start := make(chan error, 1)
	go func() {
		err := codec.mqtt.Connect("client", "user", "pass")
		if err == nil {
			err = codec.mqtt.Subscribe("rr/m/o/" + codec.devTopic)
		}
		start <- err
	}()
	readPacket(t, broker, packetConnect)
	writePacket(t, broker, []byte{packetConnack, 2, 0, 0})
	sub := readPacket(t, broker, packetSubscribe)
	if !bytes.Equal(sub[2:], []byte("\x00\x12rr/m/o/test-device\x01")) {
		t.Fatalf("unexpected subscription: %x", sub)
	}
	writePacket(t, broker, []byte{packetSuback, 3, sub[0], sub[1], 1})
	if err := waitResult(t, start); err != nil {
		t.Fatal(err)
	}

	client := &Client{rpc.NewClientWithCodec(codec)}
	result := make(chan error, 1)
	var ok bool
	go func() { result <- client.Call("test_method", nil, &ok) }()
	id := readRequest(t, broker, codec, 0)
	payload := codec.Encrypt([]byte("{\"dps\":{\"102\":\"{\\\"id\\\":0,\\\"result\\\":[\\\"ok\\\"]}\"}}"), 1, 2, 3)
	binary.BigEndian.PutUint16(payload[15:], 102)
	binary.BigEndian.PutUint32(payload[len(payload)-4:], crc32.ChecksumIEEE(payload[:len(payload)-4]))
	writePacket(t, broker, testPublishQOS1(42, "rr/m/o/"+codec.devTopic, payload))
	if ack := readPacket(t, broker, packetPuback); !bytes.Equal(ack, []byte{0, 42}) {
		t.Fatalf("unexpected response ACK: %x", ack)
	}
	select {
	case err := <-result:
		t.Fatalf("RPC completed before request PUBACK: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	writePacket(t, broker, testPuback(id))
	if err := waitResult(t, result); err != nil || !ok {
		t.Fatalf("RPC result: %v, %v", ok, err)
	}

	go func() { result <- client.call("test_method", nil, nil, 50*time.Millisecond) }()
	readRequest(t, broker, codec, 1) // Leave WriteRequest waiting for PUBACK.
	readPacket(t, broker, packetDisconnect)
	if err := waitResult(t, result); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("missing response: %v", err)
	}
}

func readRequest(t *testing.T, broker net.Conn, codec *Codec, seq uint64) uint16 {
	t.Helper()
	body := readPacket(t, broker, packetPublish|packetQOS1)
	size := int(binary.BigEndian.Uint16(body))
	if got := string(body[2 : 2+size]); got != "rr/m/i/"+codec.devTopic {
		t.Fatalf("unexpected publish topic %q", got)
	}
	payload := body[4+size:]
	if proto := binary.BigEndian.Uint16(payload[15:]); proto != 101 {
		t.Fatalf("unexpected request protocol %d", proto)
	}
	key := codec.key(binary.BigEndian.Uint32(payload[11:]))
	plain := decryptECB(payload[19:len(payload)-4], key)
	var msg dps
	if err := json.Unmarshal(plain, &msg); err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("{\"id\":%d,\"method\":\"test_method\",\"params\":[]}", seq); msg.Dps.Req != want {
		t.Fatalf("request payload %s, want %s", msg.Dps.Req, want)
	}
	return binary.BigEndian.Uint16(body[2+size:])
}

func readPacket(t *testing.T, conn net.Conn, header byte) []byte {
	t.Helper()
	var h [1]byte
	if _, err := io.ReadFull(conn, h[:]); err != nil || h[0] != header {
		t.Fatalf("packet header %x, want %x: %v", h[0], header, err)
	}
	n, err := readRemainingLength(conn)
	if err != nil {
		t.Fatal(err)
	}
	body := make([]byte, n)
	if _, err = io.ReadFull(conn, body); err != nil {
		t.Fatal(err)
	}
	return body
}

func readRemainingLength(r io.Reader) (int, error) {
	var size, multiplier int
	multiplier = 1
	for range 4 {
		var b [1]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return 0, err
		}
		size += int(b[0]&0x7f) * multiplier
		if b[0]&0x80 == 0 {
			return size, nil
		}
		multiplier *= 128
	}
	return 0, errors.New("malformed remaining length")
}

func testPuback(id uint16) []byte {
	return []byte{packetPuback, 2, byte(id >> 8), byte(id)}
}

func testPublishQOS1(id uint16, topic string, payload []byte) []byte {
	body := []byte{byte(len(topic) >> 8), byte(len(topic))}
	body = append(body, topic...)
	body = append(body, byte(id>>8), byte(id))
	body = append(body, payload...)
	packet := []byte{packetPublish | packetQOS1}
	remaining := len(body)
	for {
		b := byte(remaining % 128)
		remaining /= 128
		if remaining != 0 {
			b |= 0x80
		}
		packet = append(packet, b)
		if remaining == 0 {
			break
		}
	}
	return append(packet, body...)
}

func writePacket(t *testing.T, conn net.Conn, packet []byte) {
	t.Helper()
	if _, err := conn.Write(packet); err != nil {
		t.Fatal(err)
	}
}

func waitResult(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("RPC operation did not finish")
		return nil
	}
}
