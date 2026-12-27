package tuya

import (
	"errors"
	"strings"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

type publishToken struct {
	mqtt.Token
	complete bool
	err      error
	timeout  time.Duration
}

func (t *publishToken) Wait() bool { panic("publish must not wait without a timeout") }
func (t *publishToken) WaitTimeout(timeout time.Duration) bool {
	t.timeout = timeout
	return t.complete
}
func (t *publishToken) Error() error { return t.err }

type publishClient struct {
	mqtt.Client
	tokens       []*publishToken
	disconnected bool
}

func (c *publishClient) Publish(string, byte, bool, interface{}) mqtt.Token {
	token := c.tokens[0]
	c.tokens = c.tokens[1:]
	return token
}
func (c *publishClient) Disconnect(uint) { c.disconnected = true }

func TestPublishTimeoutAllowsNextAttempt(t *testing.T) {
	stalled := &publishToken{}
	completed := &publishToken{complete: true}
	client := &publishClient{tokens: []*publishToken{stalled, completed}}
	conn := NewTuyaMqttClient("test-camera")
	conn.client = client
	{
		if err, want := conn.SendCandidate("candidate:test"), "timeout"; err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %v, want %v", err, want)
		}
		if err := conn.SendCandidate("candidate:retry"); err != nil {
			t.Fatal(err)
		}
	}
	if got := stalled.timeout; got <= 0 {
		t.Fatalf("stalled.timeout = %v, want > %v", got, 0)
	}
	if got := stalled.timeout; got > 30*time.Second {
		t.Fatalf("stalled.timeout = %v, want <= %v", got, 30*time.Second)
	}
}

func TestPublishReturnsBrokerError(t *testing.T) {
	brokerErr := errors.New("connection lost")
	token := &publishToken{complete: true, err: brokerErr}
	conn := NewTuyaMqttClient("test-camera")
	conn.client = &publishClient{tokens: []*publishToken{token}}
	if err, want := conn.SendCandidate("candidate:test"), brokerErr; !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func TestStopDisconnectsAfterPublishTimeout(t *testing.T) {
	client := &publishClient{tokens: []*publishToken{{}}}
	conn := NewTuyaMqttClient("test-camera")
	conn.client = client
	conn.Stop()
	if !(client.disconnected) {
		t.Fatalf("client.disconnected = false, want true")
	}
	if !(conn.closed) {
		t.Fatalf("conn.closed = false, want true")
	}
}
