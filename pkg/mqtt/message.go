package mqtt

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// MQTT carries RPC and signaling here. Cap allocations before reading bodies.
const maxPacketSize = 1 << 20
const maxRemainingLength = 1<<28 - 1

type message struct {
	b   []byte
	err error
}

// MQTT 3.1.1 packet headers.
const (
	headerConnect    = 0x10
	headerConnack    = 0x20
	headerPublish    = 0x30
	headerPuback     = 0x40
	headerSubscribe  = 0x82
	headerSuback     = 0x90
	headerPingreq    = 0xC0
	headerPingresp   = 0xD0
	headerDisconnect = 0xE0
	flagQoS1         = 0x02
)

func (m *message) writeByte(b byte) {
	m.b = append(m.b, b)
}

func (m *message) writeBytes(b []byte) {
	m.b = append(m.b, b...)
}

func (m *message) writeUint16(i uint16) {
	m.b = append(m.b, byte(i>>8), byte(i))
}

func (m *message) writeLen(i int) {
	if i == 0 {
		m.writeByte(0)
		return
	}
	if i < 0 || i > maxRemainingLength {
		m.err = errors.New("mqtt: invalid remaining length")
		return
	}
	for i > 0 {
		b := byte(i % 128)
		if i /= 128; i > 0 {
			b |= 0x80
		}
		m.writeByte(b)
	}
}

func (m *message) writeString(s string) {
	if len(s) > 65535 {
		m.err = errors.New("mqtt: string exceeds 65535 bytes")
		return
	}
	m.writeUint16(uint16(len(s)))
	m.b = append(m.b, s...)
}

func (m *message) bytes() []byte {
	return m.b
}

const (
	flagCleanSession = 0x02
	flagUsername     = 0x80
	flagPassword     = 0x40
)

func newConnect(clientID, username, password string, keepAlive uint16) *message {
	if !validString(clientID) || !validString(username) || len(password) > 65535 {
		return &message{err: errors.New("mqtt: invalid CONNECT string")}
	}
	if username == "" && password != "" {
		return &message{err: errors.New("mqtt: password requires a username")}
	}

	size := 12 + len(clientID)
	flags := byte(flagCleanSession)
	if username != "" {
		flags |= flagUsername | flagPassword
		size += 4 + len(username) + len(password)
	}
	m := &message{}
	m.writeByte(headerConnect)
	m.writeLen(size)

	m.writeString("MQTT")
	m.writeByte(4) // MQTT version
	m.writeByte(flags)
	m.writeUint16(keepAlive)

	m.writeString(clientID)
	if username != "" {
		m.writeString(username)
		m.writeString(password)
	}
	return m
}

func newSubscribe(mid uint16, topic string) *message {
	if mid == 0 || topic == "" || !validString(topic) {
		return &message{err: errors.New("mqtt: invalid SUBSCRIBE")}
	}
	m := &message{}
	m.writeByte(headerSubscribe)
	m.writeLen(5 + len(topic))

	m.writeUint16(mid)
	m.writeString(topic)
	m.writeByte(1)
	return m
}

func newPublishQoS1(mid uint16, topic string, payload []byte) *message {
	if mid == 0 {
		return &message{err: errors.New("mqtt: zero PUBLISH packet identifier")}
	}
	if !validTopic(topic) {
		return &message{err: errors.New("mqtt: invalid PUBLISH topic")}
	}
	size := 4 + len(topic)
	if len(payload) > maxRemainingLength-size {
		return &message{err: errors.New("mqtt: PUBLISH exceeds maximum remaining length")}
	}
	m := &message{}
	m.writeByte(headerPublish | flagQoS1)
	m.writeLen(size + len(payload))

	m.writeString(topic)
	m.writeUint16(mid)
	m.writeBytes(payload)
	return m
}

func newPuback(mid uint16) *message {
	if mid == 0 {
		return &message{err: errors.New("mqtt: zero PUBACK packet identifier")}
	}
	return &message{b: []byte{headerPuback, 2, byte(mid >> 8), byte(mid)}}
}

func validString(s string) bool {
	return len(s) <= 65535 && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func validTopic(s string) bool {
	return s != "" && validString(s) && !strings.ContainsAny(s, "+#")
}

func readLen(r io.Reader) (uint32, error) {
	var i uint32
	for n := 0; n < 4; n++ {
		var b [1]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return 0, err
		}
		i += uint32(b[0]&0x7F) << (7 * n)
		if b[0]&0x80 == 0 {
			return i, nil
		}
	}
	return 0, errors.New("mqtt: malformed remaining length")
}

func readPacket(r io.Reader) (byte, []byte, error) {
	var header [1]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	size, err := readLen(r)
	if err != nil {
		return 0, nil, err
	}
	if size > maxPacketSize {
		return 0, nil, errors.New("packet exceeds size limit")
	}
	body := make([]byte, size)
	if _, err = io.ReadFull(r, body); err != nil {
		return 0, nil, err
	}
	return header[0], body, nil
}

func checkConnack(header byte, body []byte) error {
	if header != headerConnack || len(body) != 2 || body[0] != 0 {
		return errors.New("invalid CONNACK for clean session")
	}
	switch body[1] {
	case 0:
		return nil
	case 1:
		return errors.New("broker rejected MQTT protocol version")
	case 2:
		return errors.New("broker rejected client identifier")
	case 3:
		return errors.New("broker unavailable")
	case 4:
		return errors.New("broker rejected username or password")
	case 5:
		return errors.New("broker refused authorization")
	default:
		return fmt.Errorf("invalid CONNACK return code %d", body[1])
	}
}

func decodeAck(header byte, body []byte) (uint16, bool, error) {
	size := 2
	if header == headerSuback {
		size = 3 // The client sends one topic per SUBSCRIBE.
	}
	if len(body) != size {
		return 0, false, fmt.Errorf("invalid acknowledgment length for %#x", header)
	}
	id := binary.BigEndian.Uint16(body)
	if id == 0 {
		return 0, false, errors.New("zero acknowledgment packet identifier")
	}
	if header == headerSuback {
		switch body[2] {
		case 0, 1:
		case 0x80:
			return id, true, nil
		default:
			return 0, false, fmt.Errorf("invalid SUBACK return code %#x", body[2])
		}
	}
	return id, false, nil
}

func decodePublish(header byte, body []byte) (incoming, uint16, error) {
	qos := (header >> 1) & 3
	if qos > 1 || qos == 0 && header&0x08 != 0 {
		return incoming{}, 0, errors.New("invalid or unsupported PUBLISH flags")
	}
	if len(body) < 2 {
		return incoming{}, 0, errors.New("truncated PUBLISH topic length")
	}
	size := int(binary.BigEndian.Uint16(body))
	body = body[2:]
	if size > len(body) {
		return incoming{}, 0, errors.New("truncated PUBLISH topic")
	}
	topic := string(body[:size])
	if !validTopic(topic) {
		return incoming{}, 0, errors.New("invalid PUBLISH topic")
	}
	body = body[size:]
	var id uint16
	if qos == 1 {
		if len(body) < 2 {
			return incoming{}, 0, errors.New("truncated PUBLISH packet identifier")
		}
		id = binary.BigEndian.Uint16(body)
		if id == 0 {
			return incoming{}, 0, errors.New("zero PUBLISH packet identifier")
		}
		body = body[2:]
	}
	return incoming{topic, body}, id, nil
}
