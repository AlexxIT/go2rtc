package tutk

import (
	"encoding/hex"
	"testing"
)

// Messages of a Wyze Pan v1 (TUTK/23 SDK 3.1.10.242) from
// IDisposable/docker-wyze-bridge#203.
const (
	panLoginReply = "0402170a4800000008041200c1bd00000c000000c1bdd3327dbef218" +
		"00210a00100000000000000000000000240000004107c98f" +
		"00000000000100010000000004000000fb071f0000000000000000000000030001000000"
	panCounters = "0402170a2400020008041200c1bd00000c000000c1bdd3327dbef218" +
		"09000a0001000000ffffffffffff0000000000000e191f77"
)

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestUseSession25(t *testing.T) {
	newReply := unhex(t, panLoginReply)
	oldReply := append([]byte(nil), newReply...)
	oldReply[29] = 0x14

	for _, tt := range []struct {
		name  string
		ver   byte
		login []byte
		want  bool
	}{
		{"old login reply", 18, oldReply, false},
		{"new login reply below version 25", 23, newReply, true},
		{"version 25", 25, oldReply, true},
		{"short reply", 23, nil, false},
	} {
		if got := useSession25(tt.ver, tt.login); got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestSession25CountersOfSDK3110(t *testing.T) {
	s := NewSession25(discardConn{}, make([]byte, 8))
	_ = s.SendIOCtrl(0x100, []byte("HL"))

	c := &Conn{session: s}
	msg := unhex(t, panCounters)
	if c.handleMsg(msg) != msgCounters {
		t.Error("counters with no command received must not be an ack")
	}
	msg[28+12], msg[28+13] = 0, 0 // the camera received command 0
	if c.handleMsg(msg) != msgCommandAck {
		t.Error("counters that include our command must be the ack")
	}
}

// A 0a08 message has 16 bytes (AlexxIT/go2rtc#2248).
func TestSession25Answers0A08(t *testing.T) {
	s := NewSession25(discardConn{}, make([]byte, 8))
	if got := s.SessionRead(0, unhex(t, "0a080a000000f8b6941f320001000000")); got != msgUnknown0a08 {
		t.Errorf("SessionRead = %d, want msgUnknown0a08", got)
	}
}

func TestSession25FrameInfoSize(t *testing.T) {
	for _, tt := range []struct {
		chunks, marker byte
		want           int
	}{
		{1, 0x20, 32}, {5, 0x28, 40}, {5, 0x30, 48},
		{0x29, 0x28, 32}, // chunk 40 of 41
		{1, 0, 32},
	} {
		s := NewSession25(discardConn{}, make([]byte, 8))
		cmd := make([]byte, cmdHdrSize25+100)
		cmd[0], cmd[1] = 0x07, 0x01
		cmd[12], cmd[14] = tt.chunks, tt.marker
		// Only a frame of one chunk completes here.
		if tt.chunks == 1 {
			if got := s.SessionRead(0, cmd); got != msgMediaFrame {
				t.Errorf("SessionRead = %d", got)
			} else if pkt := <-s.rawPkt; len(pkt[0]) != tt.want || len(pkt[1]) != 100-tt.want {
				t.Errorf("info %d payload %d", len(pkt[0]), len(pkt[1]))
			}
		}
		if got := frameInfoSize25(cmd[8:]); got != tt.want {
			t.Errorf("chunks %d marker %#x: got %d, want %d", tt.chunks, tt.marker, got, tt.want)
		}
	}
}
