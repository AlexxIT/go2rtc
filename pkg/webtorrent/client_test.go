package webtorrent

import (
	"testing"

	pion "github.com/pion/webrtc/v4"
)

func TestNewClientClosesPeerConnectionOnError(t *testing.T) {
	pc, err := pion.NewPeerConnection(pion.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()

	if _, err = NewClient("ws://localhost:invalid", "12345678", "1234", pc); err == nil {
		t.Fatal("expected tracker error")
	}
	if state := pc.ConnectionState(); state != pion.PeerConnectionStateClosed {
		t.Fatalf("peer connection state = %s, want closed", state)
	}
}
