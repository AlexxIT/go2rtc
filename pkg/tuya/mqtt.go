package tuya

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/mqtt"
)

const mqttConnectTimeout = 30 * time.Second

var errMQTTStopped = errors.New("mqtt: stopped")

type TuyaMqttClient struct {
	mu           sync.Mutex
	client       *mqtt.Client
	stopErr      error
	done         chan struct{}
	speakerMu    sync.Mutex
	speakerReply chan error

	publishTopic     string
	subscribeTopic   string
	auth             string
	iceServers       []ICEServer
	uid              string
	motoId           string
	deviceId         string
	sessionId        string
	webrtcVersion    int
	handleAnswer     func(answer AnswerFrame)
	handleCandidate  func(candidate CandidateFrame)
	handleDisconnect func()
	handleError      func(err error)
}

type MqttFrameHeader struct {
	Type          string `json:"type"`
	From          string `json:"from"`
	To            string `json:"to"`
	SubDevID      string `json:"sub_dev_id"`
	SessionID     string `json:"sessionid"`
	MotoID        string `json:"moto_id"`
	TransactionID string `json:"tid"`
}

type MqttFrame struct {
	Header  MqttFrameHeader `json:"header"`
	Message json.RawMessage `json:"msg"`
}

type OfferFrame struct {
	Mode              string      `json:"mode"`
	Sdp               string      `json:"sdp"`
	StreamType        int         `json:"stream_type"` // 0: mainStream(HD), 1: substream(SD)
	Auth              string      `json:"auth"`
	DatachannelEnable bool        `json:"datachannel_enable"` // true for HEVC, false for H264
	Token             []ICEServer `json:"token"`
}

type AnswerFrame struct {
	Mode string `json:"mode"`
	Sdp  string `json:"sdp"`
}

type CandidateFrame struct {
	Mode      string `json:"mode"`
	Candidate string `json:"candidate"`
}

type ResolutionFrame struct {
	Mode  string `json:"mode"`
	Value int    `json:"cmdValue"` // 0: HD, 1: SD
}

type SpeakerFrame struct {
	Mode  string `json:"mode"`
	Value int    `json:"cmdValue"` // 0: off, 1: on
}

type DisconnectFrame struct {
	Mode string `json:"mode"`
}

type MqttMessage struct {
	Protocol int       `json:"protocol"`
	Pv       string    `json:"pv"`
	T        int64     `json:"t"`
	Data     MqttFrame `json:"data"`
}

func NewTuyaMqttClient(deviceId string) *TuyaMqttClient {
	return &TuyaMqttClient{
		deviceId:  deviceId,
		sessionId: core.RandString(6, 62),
		done:      make(chan struct{}),
	}
}

func (c *TuyaMqttClient) Start(hubConfig *MQTTConfig, webrtcConfig *WebRTCConfig, webrtcVersion int) error {
	parts := strings.Split(hubConfig.SubscribeTopic, "/")
	if len(parts) < 4 || parts[3] == "" || strings.ContainsAny(hubConfig.SubscribeTopic, "+#") {
		return errors.New("mqtt: unsupported Tuya subscription topic")
	}
	address, secure, err := mqttBroker(hubConfig.Url)
	if err != nil {
		return err
	}
	conn, err := mqtt.Dial(address, secure, mqttConnectTimeout)
	if err != nil {
		return err
	}
	client := mqtt.NewClientWithConfig(conn, mqtt.Config{
		ConnectTimeout: mqttConnectTimeout,
		KeepAlive:      60 * time.Second,
		PingTimeout:    20 * time.Second,
		AckTimeout:     10 * time.Second,
	})

	c.mu.Lock()
	if c.stopErr != nil || c.client != nil {
		c.mu.Unlock()
		_ = client.Close()
		return errors.New("mqtt: Tuya client already started or stopped")
	}
	c.client = client
	c.webrtcVersion = webrtcVersion
	c.motoId = webrtcConfig.MotoID
	c.auth = webrtcConfig.Auth
	c.iceServers = webrtcConfig.P2PConfig.Ices

	c.publishTopic = hubConfig.PublishTopic
	c.subscribeTopic = hubConfig.SubscribeTopic

	c.publishTopic = strings.Replace(c.publishTopic, "moto_id", c.motoId, 1)
	c.publishTopic = strings.Replace(c.publishTopic, "{device_id}", c.deviceId, 1)

	c.uid = parts[3]
	c.mu.Unlock()

	if err = client.Connect(hubConfig.ClientID, hubConfig.Username, hubConfig.Password); err != nil {
		c.stop(err, false)
		return err
	}
	if err = client.Subscribe(c.subscribeTopic); err != nil {
		c.stop(err, false)
		return err
	}
	return nil
}

func mqttBroker(rawURL string) (address string, secure bool, err error) {
	if strings.HasPrefix(rawURL, ":") {
		rawURL = "127.0.0.1" + rawURL
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "tcp://" + rawURL
	}
	broker, err := url.Parse(rawURL)
	if err != nil {
		return "", false, err
	}
	if broker.Hostname() == "" || broker.Port() == "" {
		return "", false, errors.New("mqtt: Tuya broker must specify a host and port")
	}
	switch broker.Scheme {
	case "mqtt", "tcp":
		return broker.Host, false, nil
	case "ssl", "tls", "mqtts", "mqtt+ssl", "tcps":
		return broker.Host, true, nil
	default:
		return "", false, fmt.Errorf("mqtt: unsupported Tuya broker scheme %q", broker.Scheme)
	}
}

func (c *TuyaMqttClient) connection() (*mqtt.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopErr != nil {
		return nil, c.stopErr
	}
	if c.client == nil {
		return nil, errors.New("mqtt: Tuya client not connected")
	}
	return c.client, nil
}

func (c *TuyaMqttClient) Stop() {
	c.stop(errMQTTStopped, true)
}

func (c *TuyaMqttClient) stop(err error, disconnect bool) bool {
	c.mu.Lock()
	if c.stopErr != nil {
		c.mu.Unlock()
		return false
	}
	c.stopErr = err
	close(c.done)
	client := c.client
	c.mu.Unlock()

	if client != nil {
		if disconnect {
			sent := make(chan struct{})
			go func() {
				defer close(sent)
				_ = c.publish(client, "disconnect", 302, "", DisconnectFrame{Mode: "webrtc"})
			}()
			timer := time.NewTimer(100 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-sent:
			case <-timer.C:
			}
		}
		_ = client.Close()
	}
	return true
}

// WakeUp sends a wake-up signal to battery-powered cameras (LowPower mode).
// The camera wakes up and starts responding immediately - we don't wait for dps[149].
// Note: LowPower cameras sleep after ~3 minutes of inactivity.
func (c *TuyaMqttClient) WakeUp(localKey string) error {
	client, err := c.connection()
	if err != nil {
		return err
	}
	var payload [4]byte
	binary.BigEndian.PutUint32(payload[:], crc32.ChecksumIEEE([]byte(localKey)))
	if err = client.Publish("m/w/"+c.deviceId, payload[:]); err != nil {
		return fmt.Errorf("failed to publish wake-up message: %w", err)
	}
	// Keep the low-power subscription. The DPS 149 update does not gate signaling.
	if err = client.Subscribe("smart/decrypt/in/" + c.deviceId); err != nil {
		return fmt.Errorf("failed to subscribe to lowPower topic: %w", err)
	}

	return nil
}

func (c *TuyaMqttClient) SendOffer(sdp string, streamResolution string, streamType int, isHEVC bool) error {
	// Map Skill StreamType to MQTT stream_type values
	// streamType comes from GetStreamType() and uses Skill StreamType values:
	// - mainStream = 2 (HD)
	// - substream = 4 (SD)
	//
	// But MQTT expects mapped stream_type values:
	// - mainStream (2) → stream_type: 0
	// - substream (4) → stream_type: 1

	mqttStreamType := streamType
	switch streamType {
	case 2:
		mqttStreamType = 0 // mainStream (HD)
	case 4:
		mqttStreamType = 1 // substream (SD)
	}

	return c.sendMqttMessage("offer", 302, "", OfferFrame{
		Mode:              "webrtc",
		Sdp:               sdp,
		StreamType:        mqttStreamType,
		Auth:              c.auth,
		DatachannelEnable: isHEVC, // must be true for HEVC
		Token:             c.iceServers,
	})
}

func (c *TuyaMqttClient) SendCandidate(candidate string) error {
	return c.sendMqttMessage("candidate", 302, "", CandidateFrame{
		Mode:      "webrtc",
		Candidate: candidate,
	})
}

func (c *TuyaMqttClient) SendResolution(resolution int) error {
	// Check if camera supports clarity switching
	isClaritySupported := (c.webrtcVersion & (1 << 5)) != 0
	if !isClaritySupported {
		return nil
	}

	return c.sendMqttMessage("resolution", 312, "", ResolutionFrame{
		Mode:  "webrtc",
		Value: resolution, // 0: HD, 1: SD
	})
}

func (c *TuyaMqttClient) SendSpeaker(speaker int) error {
	c.speakerMu.Lock()
	defer c.speakerMu.Unlock()

	reply := make(chan error, 1)
	c.mu.Lock()
	c.speakerReply = reply
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.speakerReply = nil
		c.mu.Unlock()
	}()

	if err := c.sendMqttMessage("speaker", 312, "", SpeakerFrame{
		Mode:  "webrtc",
		Value: speaker, // 0: off, 1: on
	}); err != nil {
		return err
	}

	var err error
	select {
	case err = <-reply:
	case <-c.done:
		err = c.stopErr
	}
	if err != nil {
		return fmt.Errorf("speaker wait failed: %w", err)
	}

	return nil
}

func (c *TuyaMqttClient) SendDisconnect() error {
	return c.sendMqttMessage("disconnect", 302, "", DisconnectFrame{
		Mode: "webrtc",
	})
}

// Start the application reader after all WebRTC handlers are installed. The
// native reader already handles ACKs, queues publishes and records errors.
func (c *TuyaMqttClient) readLoop() {
	client, err := c.connection()
	if err != nil {
		return
	}
	for {
		topic, payload, err := client.Read()
		if err != nil {
			// End this signaling session so a fresh producer can start a new one.
			if c.stop(err, false) {
				c.onError(err)
			}
			return
		}
		select {
		case <-c.done:
			return
		default:
		}
		if topic == c.subscribeTopic {
			c.onMessage(payload)
		}
	}
}

func (c *TuyaMqttClient) onMessage(payload []byte) {
	var rmqtt MqttMessage
	if err := json.Unmarshal(payload, &rmqtt); err != nil {
		c.onError(err)
		return
	}

	// Filter by session ID to prevent processing messages from other sessions
	if rmqtt.Data.Header.SessionID != c.sessionId {
		return
	}

	switch rmqtt.Data.Header.Type {
	case "answer":
		c.onMqttAnswer(&rmqtt)
	case "candidate":
		c.onMqttCandidate(&rmqtt)
	case "disconnect":
		c.onMqttDisconnect()
	case "speaker":
		c.onMqttSpeaker(&rmqtt)
	}
}

func (c *TuyaMqttClient) onMqttAnswer(msg *MqttMessage) {
	var answerFrame AnswerFrame
	if err := json.Unmarshal(msg.Data.Message, &answerFrame); err != nil {
		c.onError(err)
		return
	}

	c.onAnswer(answerFrame)
}

func (c *TuyaMqttClient) onMqttCandidate(msg *MqttMessage) {
	var candidateFrame CandidateFrame
	if err := json.Unmarshal(msg.Data.Message, &candidateFrame); err != nil {
		c.onError(err)
		return
	}

	// fix candidates
	candidateFrame.Candidate = strings.TrimPrefix(candidateFrame.Candidate, "a=")
	candidateFrame.Candidate = strings.TrimSuffix(candidateFrame.Candidate, "\r\n")

	c.onCandidate(candidateFrame)
}

func (c *TuyaMqttClient) onMqttDisconnect() {
	if c.stop(errors.New("mqtt: disconnect"), false) && c.handleDisconnect != nil {
		c.handleDisconnect()
	}
}

func (c *TuyaMqttClient) onMqttSpeaker(msg *MqttMessage) {
	var speakerResponse struct {
		ResCode int `json:"resCode"`
	}

	var err error
	if json.Unmarshal(msg.Data.Message, &speakerResponse) == nil && speakerResponse.ResCode != 0 {
		err = fmt.Errorf("speaker failed with resCode: %d", speakerResponse.ResCode)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.speakerReply != nil {
		select {
		case c.speakerReply <- err:
		default:
		}
	}
}

func (c *TuyaMqttClient) onAnswer(answer AnswerFrame) {
	if c.handleAnswer != nil {
		c.handleAnswer(answer)
	}
}

func (c *TuyaMqttClient) onCandidate(candidate CandidateFrame) {
	if c.handleCandidate != nil {
		c.handleCandidate(candidate)
	}
}

func (c *TuyaMqttClient) onError(err error) {
	if c.handleError != nil {
		c.handleError(err)
	}
}

func (c *TuyaMqttClient) sendMqttMessage(messageType string, protocol int, transactionID string, data any) error {
	client, err := c.connection()
	if err != nil {
		return err
	}
	return c.publish(client, messageType, protocol, transactionID, data)
}

func (c *TuyaMqttClient) publish(client *mqtt.Client, messageType string, protocol int, transactionID string, data any) error {
	jsonMessage, err := json.Marshal(data)
	if err != nil {
		return err
	}

	msg := &MqttMessage{
		Protocol: protocol,
		Pv:       "2.2",
		T:        time.Now().Unix(),
		Data: MqttFrame{
			Header: MqttFrameHeader{
				Type:          messageType,
				From:          c.uid,
				To:            c.deviceId,
				SessionID:     c.sessionId,
				MotoID:        c.motoId,
				TransactionID: transactionID,
			},
			Message: jsonMessage,
		},
	}

	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}

	if err = client.Publish(c.publishTopic, payload); errors.Is(err, mqtt.ErrAckTimeout) {
		return fmt.Errorf("mqtt: timeout publishing %s: %w", messageType, err)
	}
	return err
}
