package webrtc

import (
	"encoding/json"
	"testing"

	"github.com/AlexxIT/go2rtc/internal/api/ws"
	pion "github.com/pion/webrtc/v4"
)

func TestWebRTCAPIv1(t *testing.T) {
	raw := `{"type":"webrtc/offer","value":"v=0\n..."}`
	msg := new(ws.Message)
	err := json.Unmarshal([]byte(raw), msg)
	if err != nil {
		t.Fatal(err)
	}

	if got := msg.String(); got != "v=0\n..." {
		t.Fatalf("message = %q, want %q", got, "v=0\n...")
	}
}

func TestWebRTCAPIv2(t *testing.T) {
	raw := `{"type":"webrtc","value":{"type":"offer","sdp":"v=0\n...","ice_servers":[{"urls":["stun:stun.l.google.com:19302"]}]}}`
	msg := new(ws.Message)
	err := json.Unmarshal([]byte(raw), msg)
	if err != nil {
		t.Fatal(err)
	}

	var offer struct {
		Type       string           `json:"type"`
		SDP        string           `json:"sdp"`
		ICEServers []pion.ICEServer `json:"ice_servers"`
	}
	err = msg.Unmarshal(&offer)
	if err != nil {
		t.Fatal(err)
	}

	if offer.Type != "offer" {
		t.Fatalf("offer type = %q, want offer", offer.Type)
	}
	if offer.SDP != "v=0\n..." {
		t.Fatalf("SDP = %q, want %q", offer.SDP, "v=0\n...")
	}
	if len(offer.ICEServers) == 0 || len(offer.ICEServers[0].URLs) == 0 {
		t.Fatal("missing ICE server URL")
	}
	if got := offer.ICEServers[0].URLs[0]; got != "stun:stun.l.google.com:19302" {
		t.Fatalf("ICE server URL = %q, want stun:stun.l.google.com:19302", got)
	}
}
