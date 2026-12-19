package wyze

import (
	"errors"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/tutk"
)

// packetConn returns the queued packets, then a read error.
type packetConn struct {
	recordingConn
	packets []*tutk.Packet
}

func (p *packetConn) AVRecvFrameData() (*tutk.Packet, error) {
	if len(p.packets) == 0 {
		return nil, errors.New("deadline")
	}
	pkt := p.packets[0]
	p.packets = p.packets[1:]
	return pkt, nil
}

func TestProbeVerboseVideoOnly(t *testing.T) {
	sps := []byte{0, 0, 0, 1, 0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x47, 0xfe, 0xc8}
	tests := []struct {
		name     string
		hasAudio bool
	}{
		{"no audio support", false},
		{"no audio before deadline", true},
	}
	for _, tt := range tests {
		conn := &packetConn{packets: []*tutk.Packet{{Codec: tutk.CodecH264, Payload: sps}}}
		c := &Client{conn: conn, verbose: true, hasAudio: tt.hasAudio, hasIntercom: true}

		medias, err := probe(c, FrameSize360P)
		if err != nil {
			t.Fatalf("%s: err = %v", tt.name, err)
		}
		if len(medias) != 1 || medias[0].Kind != core.KindVideo {
			t.Fatalf("%s: medias = %v, want video only", tt.name, medias)
		}
	}
}

// deadlineConn records each deadline probe sets.
type deadlineConn struct {
	packetConn
	deadlines []time.Time
}

func (d *deadlineConn) SetDeadline(t time.Time) error {
	d.deadlines = append(d.deadlines, t)
	return nil
}

func TestProbeShortensAudioWaitAfterVideo(t *testing.T) {
	sps := []byte{0, 0, 0, 1, 0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x47, 0xfe, 0xc8}
	conn := &deadlineConn{packetConn: packetConn{packets: []*tutk.Packet{{Codec: tutk.CodecH264, Payload: sps}}}}
	c := &Client{conn: conn, hasAudio: true}

	start := time.Now()
	if _, err := probe(c, FrameSize360P); err != nil {
		t.Fatal(err)
	}
	// probe deadline, audio wait deadline, clear
	if len(conn.deadlines) != 3 {
		t.Fatalf("deadlines = %v, want 3", conn.deadlines)
	}
	if got := conn.deadlines[1].Sub(start); got < audioWaitTimeout || got > audioWaitTimeout+time.Second {
		t.Fatalf("audio wait = %v, want about %v", got, audioWaitTimeout)
	}
	if !conn.deadlines[2].IsZero() {
		t.Fatalf("last deadline = %v, want zero", conn.deadlines[2])
	}
}
