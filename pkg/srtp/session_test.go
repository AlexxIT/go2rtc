package srtp

import (
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

func testSession(ssrc uint32) *Session {
	endpoint := func(ssrc uint32) *Endpoint {
		return &Endpoint{
			Addr: "127.0.0.1", Port: 9, SSRC: ssrc,
			MasterKey: []byte(strings.Repeat("k", 16)), MasterSalt: []byte(strings.Repeat("s", 14)),
		}
	}
	return &Session{Local: endpoint(ssrc), Remote: endpoint(ssrc + 1), PayloadType: 110}
}

// Audio, its sender reports and the replies to the camera reports come from
// different goroutines. Run it with the race detector.
func TestConcurrentWrite(t *testing.T) {
	server := NewServer("127.0.0.1:0")
	session := testSession(1) // zero interval - report before every packet
	if err := server.AddSession(session); err != nil {
		t.Fatal(err)
	}
	defer server.DelSession(session)

	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			for i := range uint16(200) {
				_, _ = session.WriteRTP(&rtp.Packet{Header: rtp.Header{SequenceNumber: i}})
			}
		})
		wg.Go(func() {
			for range 200 {
				_, _ = session.WriteRTCP(&rtcp.ReceiverReport{SSRC: 1})
			}
		})
	}
	wg.Wait()
}

func TestAddSessionBusyPort(t *testing.T) {
	busy, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()

	if NewServer(busy.LocalAddr().String()).AddSession(testSession(1)) == nil {
		t.Fatal("busy port must be an error")
	}
}
