package unifi

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/creds"
	"github.com/pion/rtp"
)

func TestMain(m *testing.M) {
	retryDelay = 0
	os.Exit(m.Run())
}

const cameraPath = "/proxy/protect/integration/v1/cameras/camera1"

func voice(tag byte) []byte { return []byte{0xf8, 0x10, 0x20, tag} }

func sendVoice(tr *core.Receiver, ts, ssrc uint32, tag byte) {
	tr.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: ts, SSRC: ssrc}, Payload: voice(tag)})
}

func noErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func eq[T comparable](t *testing.T, want, got T) {
	t.Helper()
	if got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
}

type protect struct {
	*httptest.Server
	udp         *net.UDPConn
	posts       atomic.Int32
	badReq      atomic.Bool
	mu          sync.Mutex
	camera      int
	hasSpeaker  bool
	session     any
	postStarted chan struct{}
	postRelease chan struct{}
}

func newProtect(t *testing.T) *protect {
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	noErr(t, err)
	t.Cleanup(func() { _ = udp.Close() })

	p := &protect{
		udp: udp, camera: http.StatusOK, hasSpeaker: true,
		session: Session{URL: "rtp://" + udp.LocalAddr().String(), Codec: "opus", SamplingRate: 24000},
	}
	p.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-KEY") != "test-api-key" || r.URL.RawQuery != "" {
			p.badReq.Store(true)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		p.mu.Lock()
		camStatus, hasSpeaker, sess, started, release := p.camera, p.hasSpeaker, p.session, p.postStarted, p.postRelease
		p.mu.Unlock()

		switch {
		case r.Method == "GET" && r.URL.Path == cameraPath:
			w.WriteHeader(camStatus)
			_ = json.NewEncoder(w).Encode(map[string]any{"featureFlags": map[string]bool{"hasSpeaker": hasSpeaker}})
		case r.Method == "POST" && r.URL.Path == cameraPath+"/talkback-session":
			if started != nil {
				select {
				case started <- struct{}{}:
				default:
				}
			}
			if release != nil {
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
			p.posts.Add(1)
			_ = json.NewEncoder(w).Encode(sess)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(func() {
		p.Close()
		if p.badReq.Load() {
			t.Fatal("unexpected X-API-KEY or query string")
		}
	})
	return p
}

func (p *protect) source() string {
	return "unifi://" + strings.TrimPrefix(p.URL, "https://") + "/camera1?api_key=test-api-key"
}
func (p *protect) setSession(s any) { p.mu.Lock(); p.session = s; p.mu.Unlock() }

func (p *protect) readRaw(t *testing.T) []byte {
	t.Helper()
	_ = p.udp.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 2048)
	n, _, err := p.udp.ReadFromUDP(buf)
	noErr(t, err)
	return buf[:n]
}

func (p *protect) readRTP(t *testing.T) *rtp.Packet {
	t.Helper()
	var pkt rtp.Packet
	noErr(t, pkt.Unmarshal(p.readRaw(t)))
	return &pkt
}

func startTalker(t *testing.T, p *protect) (*Client, *core.Receiver, chan error) {
	t.Helper()
	c, err := Dial(p.source())
	noErr(t, err)
	done := make(chan error, 1)
	go func() { done <- c.Start() }()
	m := c.Medias[0]
	tr := core.NewReceiver(m, m.Codecs[0])
	noErr(t, c.AddTrack(m, m.Codecs[0], tr))
	return c, tr, done
}

func TestDialAndPassiveViewing(t *testing.T) {
	p := newProtect(t)
	c, err := Dial(p.source())
	noErr(t, err)

	eq(t, 1, len(c.Medias))
	eq(t, core.DirectionSendonly, c.Medias[0].Direction)
	eq(t, core.CodecOpus, c.Medias[0].Codecs[0].Name)
	eq(t, uint32(48000), c.Medias[0].Codecs[0].ClockRate)
	eq(t, uint8(2), c.Medias[0].Codecs[0].Channels)
	eq(t, uint8(0), c.Medias[0].Codecs[1].Channels)
	if _, err = c.GetTrack(nil, nil); !errors.Is(err, core.ErrCantGetTrack) {
		t.Fatalf("GetTrack err = %v", err)
	}
	if s := creds.SecretString(c.URL); !strings.Contains(s, "api_key=***") || strings.Contains(s, "test-api-key") {
		t.Fatalf("unmasked URL: %s", s)
	}

	done := make(chan error, 1)
	go func() { done <- c.Start() }()
	time.Sleep(40 * time.Millisecond)
	eq(t, int32(0), p.posts.Load())
	noErr(t, c.Stop())
	noErr(t, <-done)

	p.mu.Lock()
	p.hasSpeaker = false
	p.mu.Unlock()
	noSpk, err := Dial(p.source())
	noErr(t, err)
	eq(t, 0, len(noSpk.Medias))
	noErr(t, noSpk.Stop())
}

func TestDialErrorsTLSAndRedirects(t *testing.T) {
	p := newProtect(t)
	p.mu.Lock()
	p.camera = http.StatusUnauthorized
	p.mu.Unlock()
	if _, err := Dial(p.source()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v, want 401", err)
	}

	// Timeout on unresponsive Protect
	defer func(d time.Duration) { timeout = d }(timeout)
	timeout = 80 * time.Millisecond
	unblock := make(chan struct{})
	slow := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-unblock }))
	defer func() { close(unblock); slow.Close() }()
	if _, err := Dial("unifi://" + strings.TrimPrefix(slow.URL, "https://") + "/camera1?api_key=test-api-key"); err == nil {
		t.Fatal("expected timeout error")
	}

	// Self-signed TLS accepted for IP address, rejected for hostname
	timeout = core.ConnDialTimeout
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"featureFlags":{"hasSpeaker":true}}`))
	}))
	defer tlsSrv.Close()
	c, err := Dial("unifi://" + strings.TrimPrefix(tlsSrv.URL, "https://") + "/camera1?api_key=test-api-key")
	noErr(t, err)
	noErr(t, c.Stop())
	if _, err := Dial("unifi://" + strings.Replace(strings.TrimPrefix(tlsSrv.URL, "https://"), "127.0.0.1", "localhost", 1) + "/camera1?api_key=test-api-key"); err == nil {
		t.Fatal("expected TLS error for self-signed hostname")
	}

	// Redirects must not be followed (X-API-KEY never leaks to another host)
	var leaked atomic.Int32
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { leaked.Add(1) }))
	defer other.Close()
	redir := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer redir.Close()
	if _, err := Dial("unifi://" + strings.TrimPrefix(redir.URL, "https://") + "/cam1?api_key=secret-key"); err == nil {
		t.Fatal("expected redirect error")
	}
	eq(t, int32(0), leaked.Load())
}

func TestRTPForwardingReorderingAndWireLayout(t *testing.T) {
	p := newProtect(t)
	sessionURL := "rtp://" + p.udp.LocalAddr().String()
	c, tr, done := startTalker(t, p)

	gotSession := make(chan Session, 1)
	c.OnSession = func(s *Session) { gotSession <- *s }

	// Empty keepalives and 3-byte muted-track silence frames must not trigger talkback
	tr.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 111, SSRC: 100}})
	tr.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 111, SSRC: 100}, Payload: []byte{0xf8, 0xff, 0xfe}})
	time.Sleep(30 * time.Millisecond)
	eq(t, int32(0), p.posts.Load())

	// First real WebRTC packet (PT=111 + RTP header extension)
	pkt1 := &rtp.Packet{
		Header:  rtp.Header{Version: 2, PayloadType: 111, SequenceNumber: 42, Timestamp: 9600, SSRC: 0xdeadbeef},
		Payload: voice(0x01),
	}
	noErr(t, pkt1.SetExtension(1, []byte{0x7f}))
	tr.WriteRTP(pkt1)

	raw := p.readRaw(t)
	eq(t, 16, len(raw))
	eq(t, byte(0x80), raw[0]) // V=2, X=0 (WebRTC extensions stripped)
	eq(t, byte(0x80|opusPayloadType), raw[1])
	eq(t, uint32(9600), binary.BigEndian.Uint32(raw[4:8]))
	if !bytes.Equal(raw[12:16], voice(0x01)) {
		t.Fatalf("payload = %x", raw[12:16])
	}
	eq(t, "opus", (<-gotSession).Codec)
	eq(t, sessionURL, creds.SecretString(sessionURL)) // session URL is never registered as a secret

	var out1 rtp.Packet
	noErr(t, out1.Unmarshal(raw))

	// Duplicate and reordered packets dropped without advancing timestamps
	sendVoice(tr, 9600, 0xdeadbeef, 0xdd)
	sendVoice(tr, 9600-960, 0xdeadbeef, 0xee)

	sendVoice(tr, 9600+960, 0xdeadbeef, 0x02)
	out2 := p.readRTP(t)
	eq(t, out1.SSRC, out2.SSRC)
	eq(t, out1.SequenceNumber+1, out2.SequenceNumber)
	eq(t, out1.Timestamp+960, out2.Timestamp)
	eq(t, false, out2.Marker)
	if !bytes.Equal(out2.Payload, voice(0x02)) {
		t.Fatalf("payload = %x", out2.Payload)
	}

	noErr(t, c.Stop())
	noErr(t, <-done)
	if err := c.AddTrack(c.Medias[0], c.Medias[0].Codecs[0], tr); err == nil {
		t.Fatal("expected error adding track after Stop")
	}
}

func TestMultiClientArbitration(t *testing.T) {
	defer func(d time.Duration) { switchTimeout = d }(switchTimeout)
	switchTimeout = 150 * time.Millisecond

	p := newProtect(t)
	c, first, done := startTalker(t, p)
	m := c.Medias[0]
	second := core.NewReceiver(m, m.Codecs[1])
	noErr(t, c.AddTrack(m, m.Codecs[1], second))

	sendVoice(first, 960, 1, 0x01)
	out1 := p.readRTP(t)
	sendVoice(second, 5000, 2, 0x02) // suppressed while first is active
	sendVoice(first, 1920, 1, 0x03)
	out2 := p.readRTP(t)
	if !bytes.Equal(out2.Payload, voice(0x03)) {
		t.Fatalf("expected first speaker payload, got %x", out2.Payload)
	}

	// Muted 3-byte silence from first does not block handoff after switchTimeout
	time.Sleep(switchTimeout + 30*time.Millisecond)
	first.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 2880, SSRC: 1}, Payload: []byte{0xf8, 0xff, 0xfe}})
	sendVoice(second, 5960, 2, 0x04)
	out3 := p.readRTP(t)
	eq(t, out1.SSRC, out3.SSRC)
	eq(t, out2.SequenceNumber+1, out3.SequenceNumber)
	eq(t, true, out3.Marker)
	if !bytes.Equal(out3.Payload, voice(0x04)) {
		t.Fatalf("expected second speaker payload, got %x", out3.Payload)
	}

	// Second disconnects; first remains attached and resumes cleanly
	second.Close()
	time.Sleep(switchTimeout + 30*time.Millisecond)
	sendVoice(first, 3840, 1, 0x05)
	out4 := p.readRTP(t)
	eq(t, out3.SequenceNumber+1, out4.SequenceNumber)
	if !bytes.Equal(out4.Payload, voice(0x05)) {
		t.Fatalf("expected resumed first speaker payload, got %x", out4.Payload)
	}
	eq(t, int32(1), p.posts.Load())

	noErr(t, c.Stop())
	noErr(t, <-done)
}

func TestSessionLifecycleAndResilience(t *testing.T) {
	// Stale packets queued during an in-flight POST drain to the newest frame
	p := newProtect(t)
	started, release := make(chan struct{}, 1), make(chan struct{})
	p.mu.Lock()
	p.postStarted, p.postRelease = started, release
	p.mu.Unlock()
	c, tr, done := startTalker(t, p)
	sendVoice(tr, 960, 1, 1)
	<-started
	for i := byte(2); i <= 5; i++ {
		sendVoice(tr, uint32(i)*960, 1, i)
	}
	close(release)
	if got := p.readRTP(t).Payload; !bytes.Equal(got, voice(5)) {
		t.Fatalf("drained payload = %x, want %x", got, voice(5))
	}
	noErr(t, c.Stop())
	noErr(t, <-done)

	// Stop cancels an in-flight POST promptly
	p2 := newProtect(t)
	s2, r2 := make(chan struct{}, 1), make(chan struct{})
	p2.mu.Lock()
	p2.postStarted, p2.postRelease = s2, r2
	p2.mu.Unlock()
	c2, tr2, done2 := startTalker(t, p2)
	sendVoice(tr2, 960, 1, 1)
	<-s2
	noErr(t, c2.Stop())
	select {
	case <-done2:
	case <-time.After(time.Second):
		t.Fatal("Stop did not cancel in-flight POST")
	}
	close(r2)

	// Idle refresh reopens session after silence
	defer func(d time.Duration) { idleTimeout = d }(idleTimeout)
	idleTimeout = 80 * time.Millisecond
	p3 := newProtect(t)
	c3, tr3, done3 := startTalker(t, p3)
	sendVoice(tr3, 960, 1, 1)
	_ = p3.readRTP(t)
	time.Sleep(150 * time.Millisecond)
	sendVoice(tr3, 1920, 1, 2)
	_ = p3.readRTP(t)
	eq(t, int32(2), p3.posts.Load())
	noErr(t, c3.Stop())
	noErr(t, <-done3)

	// Unconnected UDP ignores ICMP port-unreachable + concurrent AddTrack/Stop under -race
	tmp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	noErr(t, err)
	closedAddr := tmp.LocalAddr().String()
	noErr(t, tmp.Close())

	p4 := newProtect(t)
	p4.setSession(Session{URL: "rtp://" + closedAddr, Codec: "opus", SamplingRate: 24000})
	c4, tr4, done4 := startTalker(t, p4)
	var wg sync.WaitGroup
	for i := 1; i <= 5; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r := core.NewReceiver(c4.Medias[0], c4.Medias[0].Codecs[0])
			_ = c4.AddTrack(c4.Medias[0], c4.Medias[0].Codecs[0], r)
			sendVoice(tr4, uint32(i)*960, 1, byte(i))
		}(i)
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case err := <-done4:
		t.Fatalf("unexpected exit on closed UDP port: %v", err)
	default:
	}
	noErr(t, c4.Stop())
	wg.Wait()
	noErr(t, <-done4)
}

func TestTalkbackAddrAndSessionErrors(t *testing.T) {
	addr, err := TalkbackAddr("rtp://192.168.1.1:7004")
	noErr(t, err)
	eq(t, "192.168.1.1:7004", addr)
	addr, err = TalkbackAddr("udp://192.168.1.1:7004")
	noErr(t, err)
	eq(t, "192.168.1.1:7004", addr)
	addr, err = TalkbackAddr("rtp://[fd00::1]:7004/")
	noErr(t, err)
	eq(t, "[fd00::1]:7004", addr)

	for _, bad := range []string{
		"", "tcp://192.168.1.1:7004", "http://192.168.1.1:7004", "rtp://192.168.1.1:7004?localport=7004",
		"rtp://user:pass@192.168.1.1:7004", "rtp://192.168.1.1:7004/path",
		"rtp://192.168.1.1:7004#frag", "rtp://192.168.1.1", "rtp://192.168.1.1:0",
		"rtp://192.168.1.1:70000", "rtp://:7004", "rtp://0.0.0.0:7004", "rtp://[::]:7004",
	} {
		if _, err := TalkbackAddr(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}

	// Unsupported codec (vorbis)
	p := newProtect(t)
	p.setSession(Session{URL: "udp://127.0.0.1:7004", Codec: "vorbis", SamplingRate: 16000})
	c, tr, done := startTalker(t, p)
	sendVoice(tr, 960, 0, 1)
	if err := <-done; err == nil || err.Error() != "unifi: unsupported talkback codec: vorbis" {
		t.Fatalf("err = %v", err)
	}
	noErr(t, c.Stop())

	// Opus session rejects udp:// URL
	pUDP := newProtect(t)
	pUDP.setSession(Session{URL: "udp://127.0.0.1:7004", Codec: "opus", SamplingRate: 24000})
	cUDP, trUDP, doneUDP := startTalker(t, pUDP)
	sendVoice(trUDP, 960, 0, 1)
	if err := <-doneUDP; err == nil || err.Error() != "unifi: unsupported talkback url" {
		t.Fatalf("err = %v", err)
	}
	noErr(t, cUDP.Stop())

	// Opus track hitting an AAC session suggests &audio=aac
	pAAC := newProtect(t)
	pAAC.setSession(Session{URL: "udp://127.0.0.1:7004", Codec: "aac", SamplingRate: 22050})
	cAAC, trAAC, doneAAC := startTalker(t, pAAC)
	sendVoice(trAAC, 960, 0, 1)
	if err := <-doneAAC; err == nil || !strings.Contains(err.Error(), "&audio=aac") {
		t.Fatalf("err = %v, want hint about &audio=aac", err)
	}
	noErr(t, cAAC.Stop())

	defer func(d time.Duration) { retryDelay = d }(retryDelay)
	retryDelay = time.Hour
	p2 := newProtect(t)
	p2.setSession(Session{URL: "", Codec: "opus"})
	c2, tr2, done2 := startTalker(t, p2)
	sendVoice(tr2, 960, 0, 1)
	time.Sleep(40 * time.Millisecond)
	noErr(t, c2.Stop())
	select {
	case err := <-done2:
		if err == nil || err.Error() != "unifi: talkback url required" {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Stop did not cancel retryDelay")
	}
}
