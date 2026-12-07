package webrtc

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	pion "github.com/pion/webrtc/v4"
)

// nackPeer is a go2rtc server connection (production API, production
// interceptors) plus a plain pion receiver that counts every RTP packet per
// sequence number. A sequence number seen more than once was retransmitted.
type nackPeer struct {
	track  *Track
	remote *pion.PeerConnection
	ssrc   uint32

	mu       sync.Mutex
	received map[uint16]int
	bytes    map[uint16]int
}

func newNackPeer(t *testing.T) *nackPeer {
	t.Helper()

	api, err := NewServerAPI("", "", &Filters{Loopback: true, Networks: []string{"udp4"}})
	if err != nil {
		t.Fatal(err)
	}
	pc, err := api.NewPeerConnection(pion.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	conn := NewConn(pc)
	t.Cleanup(func() { _ = conn.Close() })

	settings := pion.SettingEngine{}
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]pion.NetworkType{pion.NetworkTypeUDP4})
	// Retransmissions reuse the original sequence number; let them through so
	// they can be counted.
	settings.DisableSRTPReplayProtection(true)
	remote, err := pion.NewAPI(pion.WithSettingEngine(settings)).NewPeerConnection(pion.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = remote.Close() })

	p := &nackPeer{remote: remote, received: map[uint16]int{}, bytes: map[uint16]int{}}
	remote.OnTrack(func(track *pion.TrackRemote, _ *pion.RTPReceiver) {
		buf := make([]byte, 1500)
		for {
			n, _, readErr := track.Read(buf)
			if readErr != nil {
				return
			}
			var packet rtp.Packet
			if packet.Unmarshal(buf[:n]) != nil {
				continue
			}
			p.mu.Lock()
			p.received[packet.SequenceNumber]++
			p.bytes[packet.SequenceNumber] = n
			p.ssrc = packet.SSRC
			p.mu.Unlock()
		}
	})

	p.track = NewTrack("video")
	_, err = pc.AddTrack(p.track)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pc.CreateDataChannel("test", nil)
	if err != nil {
		t.Fatal(err)
	}

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := pion.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gathered
	if err := remote.SetRemoteDescription(*pc.LocalDescription()); err != nil {
		t.Fatal(err)
	}
	answer, err := remote.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered = pion.GatheringCompletePromise(remote)
	if err := remote.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	<-gathered
	if err := pc.SetRemoteDescription(*remote.LocalDescription()); err != nil {
		t.Fatal(err)
	}
	{
		check := func() bool {
			return pc.ConnectionState() == pion.PeerConnectionStateConnected
		}
		deadline := time.Now().Add(5 * time.Second)
		for !check() {
			if !time.Now().Before(deadline) {
				t.Fatalf("condition not met within %v", 5*time.Second)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	return p
}

// send writes count packets with the given payload size, paced so the
// loopback receive buffer does not drop originals, and waits until the
// receiver has seen all of them. Returns the sequence numbers.
func (p *nackPeer) send(t *testing.T, count, payloadSize int) []uint16 {
	t.Helper()
	payload := make([]byte, payloadSize)
	payload[0] = 0x65
	for i := 0; i < count; i++ {
		if err := p.track.WriteRTP(96, &rtp.Packet{
			Header:  rtp.Header{Version: 2, Timestamp: uint32(i) * 3000},
			Payload: payload,
		}); err != nil {
			t.Fatal(err)
		}
		if i%16 == 15 {
			time.Sleep(4 * time.Millisecond)
		}
	}
	{
		check := func() bool {
			p.mu.Lock()
			defer p.mu.Unlock()
			return len(p.received) >= count*95/100
		}
		deadline := time.Now().Add(3 * time.Second)
		for !check() {
			if !time.Now().Before(deadline) {
				t.Fatalf("condition not met within %v; %v", 3*time.Second, "receiver did not get the original packets")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	seqs := make([]uint16, 0, len(p.received))
	for seq := range p.received {
		seqs = append(seqs, seq)
	}
	// NackPairsFromSequenceNumbers expects ascending order (no wrap in these tests).
	slices.Sort(seqs)
	return seqs
}

func (p *nackPeer) nack(t *testing.T, seqs []uint16) {
	t.Helper()
	p.mu.Lock()
	ssrc := p.ssrc
	p.mu.Unlock()
	if err := p.remote.WriteRTCP([]rtcp.Packet{&rtcp.TransportLayerNack{
		SenderSSRC: 1, MediaSSRC: ssrc, Nacks: rtcp.NackPairsFromSequenceNumbers(seqs),
	}}); err != nil {
		t.Fatal(err)
	}
}

// resent returns retransmitted packets and bytes (every reception beyond the first).
func (p *nackPeer) resent() (packets, bytes int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for seq, n := range p.received {
		packets += n - 1
		bytes += (n - 1) * p.bytes[seq]
	}
	return
}

// A peer that NACKs its whole history every 10 ms must not get more
// retransmitted bytes than roughly what go2rtc itself sent. Without the limiter
// the pion responder answers every NACK in full (measured ~29 MB for 1.2 MB sent).
func TestNackFloodIsBudgeted(t *testing.T) {
	t.Parallel()

	p := newNackPeer(t)
	seqs := p.send(t, 1024, 1200)

	sentBytes := 0
	p.mu.Lock()
	for _, n := range p.bytes {
		sentBytes += n
	}
	p.mu.Unlock()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		p.nack(t, seqs)
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond) // let in-flight resends arrive

	resentPackets, resentBytes := p.resent()
	t.Logf("sent %d bytes, resent %d packets / %d bytes", sentBytes, resentPackets, resentBytes)

	// Budget: one window worth of own sending (capped at nackMaxResendBytesPerSec/2)
	// while the originals are inside the window, the floor afterwards.
	budget := sentBytes + 2*nackMinResendBytesPerWindow
	if got, want := resentBytes, budget*12/10; got > want {
		t.Fatalf("resentBytes = %v, want <= %v; %v", got, want, "retransmissions exceed the resend budget")
	}
	if got := resentPackets; got <= 0 {
		t.Fatalf("resentPackets = %v, want > %v; %v", got, 0, "flood test must still see some retransmissions")
	}
}

// Each sequence number is retransmitted at most nackMaxResendsPerSeq times,
// however often it is requested. Payloads are small so the byte budget
// (floor) is not what limits here.
func TestNackResendsPerSequenceAreLimited(t *testing.T) {
	t.Parallel()

	p := newNackPeer(t)
	seqs := p.send(t, 10, 100)

	for i := 0; i < 20; i++ {
		p.nack(t, seqs)
		// longer than the responder's own suppression interval (rtt + 5 ms)
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)

	p.mu.Lock()
	defer p.mu.Unlock()
	for _, seq := range seqs {
		resends := p.received[seq] - 1
		if got := resends; got > nackMaxResendsPerSeq {
			t.Fatalf("resends = %v, want <= %v; %s", got, nackMaxResendsPerSeq, fmt.Sprintf("seq %d resent too often", seq))
		}
		if got := resends; got < 1 {
			t.Fatalf("resends = %v, want >= %v; %s", got, 1, fmt.Sprintf("seq %d was never repaired", seq))
		}
	}
}

// The window budget must not overflow on 32-bit platforms (386, arm/v6,
// arm/v7, mipsle): 2 MiB/s * 500 ms computed in nanoseconds exceeds int32.
// A negative budget would drop every NACK. Run with GOARCH=386 to cover it.
func TestNackLimiterWindowBudgetFitsAllArchs(t *testing.T) {
	f := newNackLimiter(nackMaxResendBytesPerSec, nackMaxResendsPerSeq)
	i, err := f.NewInterceptor("")
	if err != nil {
		t.Fatal(err)
	}
	l := i.(*nackLimiter)
	if got := l.maxWindowBytes; got != nackMaxResendBytesPerSec/2 {
		t.Fatalf("l.maxWindowBytes = %v, want %v", got, nackMaxResendBytesPerSec/2)
	}
}
