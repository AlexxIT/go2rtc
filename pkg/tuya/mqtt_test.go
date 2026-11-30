package tuya

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/mqtt"
	"github.com/AlexxIT/go2rtc/pkg/webrtc"
	pion "github.com/pion/webrtc/v4"
	"github.com/stretchr/testify/require"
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

func testMQTT(t *testing.T, timeout time.Duration) (*TuyaMqttClient, net.Conn) {
	t.Helper()
	conn, broker := net.Pipe()
	client := NewTuyaMqttClient("test-camera")
	client.publishTopic = "/av/moto/moto/u/test-camera"
	client.subscribeTopic = "/av/u/user"
	client.client = mqtt.NewClientWithConfig(conn, mqtt.Config{AckTimeout: timeout})
	t.Cleanup(func() {
		_ = broker.Close()
		client.Stop()
	})
	require.NoError(t, broker.SetDeadline(time.Now().Add(4*time.Second)))
	result := asyncMQTT(func() error { return client.client.Connect("client", "user", "pass") })
	readMQTTPacket(t, broker, packetConnect)
	writeMQTTPacket(t, broker, []byte{packetConnack, 2, 0, 0})
	require.NoError(t, waitMQTT(t, result))
	return client, broker
}

func testPuback(id uint16) []byte {
	return []byte{packetPuback, 2, byte(id >> 8), byte(id)}
}

func testPublish(topic string, payload []byte) []byte {
	body := []byte{byte(len(topic) >> 8), byte(len(topic))}
	body = append(body, topic...)
	body = append(body, payload...)
	packet := []byte{packetPublish}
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

func asyncMQTT(fn func() error) <-chan error {
	result := make(chan error, 1)
	go func() { result <- fn() }()
	return result
}

func waitMQTT(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("MQTT operation did not finish")
		return nil
	}
}

func readMQTTPacket(t *testing.T, broker net.Conn, want byte) []byte {
	t.Helper()
	var header [1]byte
	_, err := io.ReadFull(broker, header[:])
	require.NoError(t, err)
	require.Equal(t, want, header[0])
	n, err := readMQTTRemainingLength(broker)
	require.NoError(t, err)
	body := make([]byte, n)
	_, err = io.ReadFull(broker, body)
	require.NoError(t, err)
	return body
}

func readMQTTRemainingLength(r io.Reader) (int, error) {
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

func writeMQTTPacket(t *testing.T, broker net.Conn, packet []byte) {
	t.Helper()
	_, err := broker.Write(packet)
	require.NoError(t, err)
}

func readMQTTPublish(t *testing.T, broker net.Conn, topic string) (uint16, []byte) {
	t.Helper()
	body := readMQTTPacket(t, broker, packetPublish|packetQOS1)
	require.GreaterOrEqual(t, len(body), 4+len(topic))
	require.Equal(t, len(topic), int(binary.BigEndian.Uint16(body)))
	require.Equal(t, topic, string(body[2:2+len(topic)]))
	id := binary.BigEndian.Uint16(body[2+len(topic):])
	require.NotZero(t, id)
	return id, body[4+len(topic):]
}

func readSignal(t *testing.T, client *TuyaMqttClient, broker net.Conn, kind string) uint16 {
	t.Helper()
	id, payload := readMQTTPublish(t, broker, client.publishTopic)
	var msg MqttMessage
	require.NoError(t, json.Unmarshal(payload, &msg))
	require.Equal(t, kind, msg.Data.Header.Type)
	require.Equal(t, client.sessionId, msg.Data.Header.SessionID)
	return id
}

func TestPublishTimeoutAllowsNextAttempt(t *testing.T) {
	client, broker := testMQTT(t, 200*time.Millisecond)
	first := asyncMQTT(func() error { return client.SendCandidate("candidate:test") })
	firstID := readSignal(t, client, broker, "candidate")
	require.ErrorIs(t, waitMQTT(t, first), mqtt.ErrAckTimeout)

	retry := asyncMQTT(func() error { return client.SendCandidate("candidate:retry") })
	retryID := readSignal(t, client, broker, "candidate")
	require.NotEqual(t, firstID, retryID)
	writeMQTTPacket(t, broker, testPuback(retryID))
	require.NoError(t, waitMQTT(t, retry))
}

func TestPublishReturnsBrokerError(t *testing.T) {
	client, broker := testMQTT(t, time.Second)
	result := asyncMQTT(func() error { return client.SendCandidate("candidate:test") })
	readSignal(t, client, broker, "candidate")
	require.NoError(t, broker.Close())
	require.ErrorIs(t, waitMQTT(t, result), io.EOF)
}

func TestStopDisconnectsAfterPublishTimeout(t *testing.T) {
	client, broker := testMQTT(t, 200*time.Millisecond)
	result := asyncMQTT(func() error { return client.SendCandidate("candidate:test") })
	readSignal(t, client, broker, "candidate")
	require.ErrorIs(t, waitMQTT(t, result), mqtt.ErrAckTimeout)

	var shutdown sync.WaitGroup
	shutdown.Go(client.Stop)
	shutdown.Go(client.Stop)
	readSignal(t, client, broker, "disconnect")
	// Leave the camera disconnect publish without a PUBACK.
	require.Empty(t, readMQTTPacket(t, broker, packetDisconnect))
	shutdown.Wait()
	_, err := broker.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
	require.ErrorIs(t, client.SendCandidate("candidate:after-stop"), errMQTTStopped)
}

func TestMQTTConnectionLossBeforeHandlers(t *testing.T) {
	client, broker := testMQTT(t, time.Second)
	require.NoError(t, broker.Close())

	producer := &Client{}
	finished := make(chan error, 1)
	client.handleError = func(err error) { finished <- producer.Close(err) }
	go client.readLoop()
	require.ErrorIs(t, waitMQTT(t, asyncMQTT(producer.connected.Wait)), io.EOF)
	require.NoError(t, waitMQTT(t, finished))
	require.True(t, producer.closed.Load())
}

func TestMQTTConnectionLossStopsPlayback(t *testing.T) {
	client, broker := testMQTT(t, time.Second)
	pc, err := pion.NewPeerConnection(pion.Configuration{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pc.Close() })

	producer := &Client{
		api: &TuyaCloudApiClient{TuyaClient: TuyaClient{
			mqtt: client, httpClient: &http.Client{},
		}},
		conn: webrtc.NewConn(pc),
	}
	codec := &core.Codec{Name: core.CodecH264}
	media := &core.Media{Kind: core.KindVideo, Codecs: []*core.Codec{codec}}
	producer.conn.Receivers = append(producer.conn.Receivers, core.NewReceiver(media, codec))
	client.handleError = func(err error) { _ = producer.Close(err) }

	go client.readLoop()
	result := asyncMQTT(producer.Start)
	require.NoError(t, broker.Close())
	require.ErrorIs(t, waitMQTT(t, result), io.EOF)
	require.True(t, producer.closed.Load())
}

func TestMQTTStopReleasesSpeakerWait(t *testing.T) {
	client, broker := testMQTT(t, time.Second)
	go client.readLoop()
	reply := asyncMQTT(func() error { return client.SendSpeaker(1) })
	id := readSignal(t, client, broker, "speaker")
	writeMQTTPacket(t, broker, testPuback(id))
	stopped := asyncMQTT(func() error { client.Stop(); return nil })
	id = readSignal(t, client, broker, "disconnect")
	writeMQTTPacket(t, broker, testPuback(id))
	readMQTTPacket(t, broker, packetDisconnect)
	require.ErrorIs(t, waitMQTT(t, reply), errMQTTStopped)
	require.NoError(t, waitMQTT(t, stopped))
}

func TestMQTTRoutingAndStopFromHandler(t *testing.T) {
	client, broker := testMQTT(t, time.Second)
	routed := make(chan string, 3)
	unexpected := make(chan error, 1)
	client.handleError = func(err error) { unexpected <- err }
	client.handleCandidate = func(candidate CandidateFrame) {
		routed <- candidate.Candidate
		client.Stop()
	}
	finished := asyncMQTT(func() error { client.readLoop(); return nil })
	sendCandidate := func(topic, session, candidate string) {
		msg, err := json.Marshal(MqttMessage{Data: MqttFrame{
			Header:  MqttFrameHeader{Type: "candidate", SessionID: session},
			Message: json.RawMessage(candidate),
		}})
		require.NoError(t, err)
		writeMQTTPacket(t, broker, testPublish(topic, msg))
	}
	sendCandidate("smart/decrypt/in/test-camera", client.sessionId, "{\"candidate\":\"wrong topic\"}")
	sendCandidate(client.subscribeTopic, "other-session", "{\"candidate\":\"wrong session\"}")
	sendCandidate(client.subscribeTopic, client.sessionId, "{\"candidate\":\"a=candidate:good\\r\\n\"}")
	id := readSignal(t, client, broker, "disconnect")
	writeMQTTPacket(t, broker, testPuback(id))
	readMQTTPacket(t, broker, packetDisconnect)
	require.NoError(t, waitMQTT(t, finished))
	require.Len(t, routed, 1)
	require.Equal(t, "candidate:good", <-routed)
	require.Empty(t, unexpected)
}

func TestMQTTWakeUp(t *testing.T) {
	client, broker := testMQTT(t, time.Second)
	result := asyncMQTT(func() error { return client.WakeUp("123456789") })
	id, payload := readMQTTPublish(t, broker, "m/w/test-camera")
	require.Equal(t, []byte{0xcb, 0xf4, 0x39, 0x26}, payload)
	writeMQTTPacket(t, broker, testPuback(id))
	sub := readMQTTPacket(t, broker, packetSubscribe)
	want := "smart/decrypt/in/test-camera"
	require.Equal(t, len(want), int(binary.BigEndian.Uint16(sub[2:])))
	require.Equal(t, want+"\x01", string(sub[4:]))
	writeMQTTPacket(t, broker, []byte{packetSuback, 3, sub[0], sub[1], 1})
	require.NoError(t, waitMQTT(t, result))
}

func TestMQTTBroker(t *testing.T) {
	for _, tc := range []struct {
		url, address string
		secure       bool
	}{
		{"ssl://m1-cn.wgine.com:8883", "m1-cn.wgine.com:8883", true},
		{"mqtts://[::1]:8883", "[::1]:8883", true},
		{"tcp://localhost:1883", "localhost:1883", false},
		{"localhost:1883", "localhost:1883", false},
		{":1883", "127.0.0.1:1883", false},
	} {
		addr, secure, err := mqttBroker(tc.url)
		require.NoError(t, err)
		require.Equal(t, tc.address, addr)
		require.Equal(t, tc.secure, secure)
	}
	_, _, err := mqttBroker("wss://broker:443/mqtt")
	require.ErrorContains(t, err, "unsupported Tuya broker scheme")
	require.ErrorContains(t, NewTuyaMqttClient("test").Start(&MQTTConfig{
		SubscribeTopic: "/av/u/+",
	}, nil, 0), "unsupported Tuya subscription topic")
}
