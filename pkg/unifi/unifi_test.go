package unifi

import (
	"encoding/binary"
	"encoding/json"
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
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	retryDelay = 0
	os.Exit(m.Run())
}

const cameraPath = "/proxy/protect/integration/v1/cameras/camera1"

func voice(tag byte) []byte {
	return []byte{0xf8, 0x10, 0x20, tag}
}

type protect struct {
	*httptest.Server
	udp *net.UDPConn

	posts atomic.Int32

	mu          sync.Mutex
	camera      int
	hasSpeaker  bool
	session     any
	postStarted chan struct{}
	postRelease chan struct{}
	badReq      atomic.Bool
}

func newProtect(t *testing.T) *protect {
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = udp.Close() })

	p := &protect{
		udp:        udp,
		camera:     http.StatusOK,
		hasSpeaker: true,
		session: Session{
			URL:          "rtp://" + udp.LocalAddr().String(),
			Codec:        "opus",
			SamplingRate: 24000,
		},
	}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-KEY") != "test-api-key" || r.URL.RawQuery != "" {
			p.badReq.Store(true)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}

		p.mu.Lock()
		camStatus := p.camera
		hasSpeaker := p.hasSpeaker
		sess := p.session
		started := p.postStarted
		release := p.postRelease
		p.mu.Unlock()

		switch {
		case r.Method == "GET" && r.URL.Path == cameraPath:
			w.WriteHeader(camStatus)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"featureFlags": map[string]bool{"hasSpeaker": hasSpeaker},
			})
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
		require.False(t, p.badReq.Load(), "unexpected X-API-KEY or query string in Protect request")
	})
	return p
}

func (p *protect) setCamera(status int, hasSpeaker bool) {
	p.mu.Lock()
	p.camera = status
	p.hasSpeaker = hasSpeaker
	p.mu.Unlock()
}

func (p *protect) setSession(s any) {
	p.mu.Lock()
	p.session = s
	p.mu.Unlock()
}

func (p *protect) setPostGate(started, release chan struct{}) {
	p.mu.Lock()
	p.postStarted = started
	p.postRelease = release
	p.mu.Unlock()
}

func (p *protect) source() string {
	return "unifi:" + p.URL + "?camera_id=camera1&api_key=test-api-key"
}

func (p *protect) readRTP(t *testing.T) *rtp.Packet {
	t.Helper()
	_ = p.udp.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 2048)
	n, _, err := p.udp.ReadFromUDP(buf)
	require.NoError(t, err)
	var pkt rtp.Packet
	require.NoError(t, pkt.Unmarshal(buf[:n]))
	return &pkt
}

func TestDialAndPassiveViewing(t *testing.T) {
	p := newProtect(t)
	client, err := Dial(p.source())
	require.NoError(t, err)

	require.Len(t, client.Medias, 1)
	require.Equal(t, core.DirectionSendonly, client.Medias[0].Direction)
	require.Equal(t, core.CodecOpus, client.Medias[0].Codecs[0].Name)
	require.EqualValues(t, 48000, client.Medias[0].Codecs[0].ClockRate)
	require.EqualValues(t, 2, client.Medias[0].Codecs[0].Channels)
	require.EqualValues(t, 0, client.Medias[0].Codecs[1].Channels)

	_, err = client.GetTrack(nil, nil)
	require.ErrorIs(t, err, core.ErrCantGetTrack)

	// api_key is masked
	require.Contains(t, creds.SecretString(client.URL), "api_key=***")
	require.NotContains(t, creds.SecretString(client.URL), "test-api-key")

	done := make(chan error, 1)
	go func() { done <- client.Start() }()

	// Passive viewing: no POST until real RTP arrives
	time.Sleep(50 * time.Millisecond)
	require.EqualValues(t, 0, p.posts.Load())

	require.NoError(t, client.Stop())
	require.NoError(t, <-done)
	require.EqualValues(t, 0, p.posts.Load())

	// Camera without speaker exposes no media
	p.setCamera(http.StatusOK, false)
	noSpk, err := Dial(p.source())
	require.NoError(t, err)
	require.Empty(t, noSpk.Medias)
	require.NoError(t, noSpk.Stop())
}

func TestDialErrorsAndTLS(t *testing.T) {
	for _, bad := range []string{
		"unifi:ftp://192.168.1.1?camera_id=c&api_key=k",
		"unifi:https://?camera_id=c&api_key=k",
		"unifi:https://user:pass@192.168.1.1?camera_id=c&api_key=k",
		"unifi:https://192.168.1.1?camera_id=c",
		"unifi:https://192.168.1.1?api_key=k",
	} {
		_, err := Dial(bad)
		require.Error(t, err, bad)
	}

	p := newProtect(t)
	p.setCamera(http.StatusUnauthorized, true)
	_, err := Dial(p.source())
	require.ErrorContains(t, err, "401")

	// Timeout on unresponsive Protect
	defer func(d time.Duration) { timeout = d }(timeout)
	timeout = 80 * time.Millisecond
	unblock := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-unblock
	}))
	defer func() {
		close(unblock)
		slow.Close()
	}()
	_, err = Dial("unifi:" + slow.URL + "?camera_id=camera1&api_key=test-api-key")
	require.Error(t, err)

	// Self-signed TLS accepted for IP address and httpx
	timeout = core.ConnDialTimeout
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"featureFlags":{"hasSpeaker":true}}`))
	}))
	defer tlsSrv.Close()

	c1, err := Dial("unifi:" + tlsSrv.URL + "?camera_id=camera1&api_key=test-api-key")
	require.NoError(t, err)
	require.NoError(t, c1.Stop())

	httpxURL := strings.Replace(tlsSrv.URL, "https://127.0.0.1", "httpx://localhost", 1)
	c2, err := Dial("unifi:" + httpxURL + "?camera_id=camera1&api_key=test-api-key")
	require.NoError(t, err)
	require.NoError(t, c2.Stop())
}

func TestTalkbackRTPForwardingAndReordering(t *testing.T) {
	p := newProtect(t)
	client, err := Dial(p.source())
	require.NoError(t, err)

	gotSession := make(chan Session, 1)
	client.OnSession = func(s *Session) { gotSession <- *s }

	done := make(chan error, 1)
	go func() { done <- client.Start() }()

	media := client.Medias[0]
	track := core.NewReceiver(media, media.Codecs[0])
	require.NoError(t, client.AddTrack(media, media.Codecs[0], track))

	// Empty keepalives and 3-byte WebRTC muted-track Opus silence frames must not trigger talkback
	track.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 111, SSRC: 100}})
	track.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 111, SSRC: 100}, Payload: []byte{0xf8, 0xff, 0xfe}})
	time.Sleep(30 * time.Millisecond)
	require.EqualValues(t, 0, p.posts.Load())

	// First real WebRTC Opus packet (PT=111 + RTP header extension)
	pkt1 := &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			PayloadType:    111,
			SequenceNumber: 42,
			Timestamp:      9600,
			SSRC:           0xdeadbeef,
		},
		Payload: voice(0x01),
	}
	require.NoError(t, pkt1.SetExtension(1, []byte{0x7f}))
	track.WriteRTP(pkt1)

	out1 := p.readRTP(t)
	require.EqualValues(t, opusPayloadType, out1.PayloadType)
	require.True(t, out1.Marker)
	require.False(t, out1.Extension, "WebRTC header extensions stripped")
	require.Equal(t, voice(0x01), out1.Payload)
	require.EqualValues(t, 1, p.posts.Load())
	sess := <-gotSession
	require.Equal(t, "opus", sess.Codec)

	// Duplicate and reordered (older) packets must be dropped cleanly without corrupting timestamps
	track.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 9600, SSRC: 0xdeadbeef}, Payload: voice(0xdd)})
	track.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 9600 - 960, SSRC: 0xdeadbeef}, Payload: voice(0xee)})

	// Next in-order packet: seq increments by 1 and timestamp advances by exact delta (960)
	track.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 9600 + 960, SSRC: 0xdeadbeef}, Payload: voice(0x02)})
	out2 := p.readRTP(t)
	require.Equal(t, out1.SSRC, out2.SSRC)
	require.Equal(t, out1.SequenceNumber+1, out2.SequenceNumber)
	require.Equal(t, out1.Timestamp+960, out2.Timestamp)
	require.False(t, out2.Marker)
	require.Equal(t, voice(0x02), out2.Payload)

	require.NoError(t, client.Stop())
	require.NoError(t, <-done)

	// AddTrack after Stop is rejected
	require.Error(t, client.AddTrack(media, media.Codecs[0], track))
}

func TestMultiClientArbitration(t *testing.T) {
	defer func(d time.Duration) { switchTimeout = d }(switchTimeout)
	switchTimeout = 150 * time.Millisecond

	p := newProtect(t)
	client, err := Dial(p.source())
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() { done <- client.Start() }()

	media := client.Medias[0]
	first := core.NewReceiver(media, media.Codecs[0])
	second := core.NewReceiver(media, media.Codecs[1])
	require.NoError(t, client.AddTrack(media, media.Codecs[0], first))
	require.NoError(t, client.AddTrack(media, media.Codecs[1], second))

	// First speaker claims the channel
	first.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 960, SSRC: 1}, Payload: voice(0x01)})
	out1 := p.readRTP(t)
	require.Equal(t, voice(0x01), out1.Payload)

	// While first is active, second speaker's packet is suppressed (no mixing)
	second.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 5000, SSRC: 2}, Payload: voice(0x02)})
	first.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 1920, SSRC: 1}, Payload: voice(0x03)})
	out2 := p.readRTP(t)
	require.Equal(t, voice(0x03), out2.Payload)

	// Even if first keeps sending 3-byte muted silence frames, second can take over after switchTimeout
	time.Sleep(switchTimeout + 30*time.Millisecond)
	first.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 2880, SSRC: 1}, Payload: []byte{0xf8, 0xff, 0xfe}})
	second.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 5960, SSRC: 2}, Payload: voice(0x04)})
	out3 := p.readRTP(t)
	require.Equal(t, out1.SSRC, out3.SSRC, "stable SSRC across speaker switches")
	require.Equal(t, out2.SequenceNumber+1, out3.SequenceNumber, "monotonic seq across speaker switches")
	require.True(t, out3.Marker)
	require.Equal(t, voice(0x04), out3.Payload)

	// Second disconnects; first is still attached and resumes after switchTimeout
	second.Close()
	time.Sleep(switchTimeout + 30*time.Millisecond)
	first.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 3840, SSRC: 1}, Payload: voice(0x05)})
	out4 := p.readRTP(t)
	require.Equal(t, out3.SequenceNumber+1, out4.SequenceNumber)
	require.Equal(t, voice(0x05), out4.Payload)
	require.EqualValues(t, 1, p.posts.Load(), "reused single talkback session")

	require.NoError(t, client.Stop())
	require.NoError(t, <-done)
}

func TestDrainStalePacketsDuringSessionOpen(t *testing.T) {
	p := newProtect(t)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	p.setPostGate(started, release)

	client, err := Dial(p.source())
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- client.Start() }()

	media := client.Medias[0]
	track := core.NewReceiver(media, media.Codecs[0])
	require.NoError(t, client.AddTrack(media, media.Codecs[0], track))

	// First packet triggers POST /talkback-session
	track.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 960, SSRC: 1}, Payload: voice(1)})
	<-started

	// Queue 4 more packets while POST is deterministically held open
	for i := byte(2); i <= 5; i++ {
		track.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: uint32(i) * 960, SSRC: 1}, Payload: voice(i)})
	}
	close(release)

	// Only the freshest packet should be emitted (no burst of stale frames)
	out := p.readRTP(t)
	require.Equal(t, voice(5), out.Payload)

	require.NoError(t, client.Stop())
	require.NoError(t, <-done)
}

func TestStopDuringInFlightPost(t *testing.T) {
	p := newProtect(t)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	p.setPostGate(started, release)

	client, err := Dial(p.source())
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- client.Start() }()

	media := client.Medias[0]
	track := core.NewReceiver(media, media.Codecs[0])
	require.NoError(t, client.AddTrack(media, media.Codecs[0], track))
	track.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 960, SSRC: 1}, Payload: voice(1)})
	<-started

	// Stop cancels the in-flight HTTP POST promptly
	require.NoError(t, client.Stop())
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Stop did not cancel in-flight POST /talkback-session")
	}
	close(release)
}

func TestUnconnectedUDPIgnoresPortUnreachable(t *testing.T) {
	tmp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	closedAddr := tmp.LocalAddr().String()
	require.NoError(t, tmp.Close())

	p := newProtect(t)
	p.setSession(Session{URL: "rtp://" + closedAddr, Codec: "opus", SamplingRate: 24000})

	client, err := Dial(p.source())
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- client.Start() }()

	media := client.Medias[0]
	track := core.NewReceiver(media, media.Codecs[0])
	require.NoError(t, client.AddTrack(media, media.Codecs[0], track))

	for i := 1; i <= 5; i++ {
		track.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: uint32(i) * 960, SSRC: 1}, Payload: voice(byte(i))})
		time.Sleep(10 * time.Millisecond)
	}

	select {
	case err := <-done:
		t.Fatalf("client exited unexpectedly on closed UDP port: %v", err)
	default:
	}

	require.NoError(t, client.Stop())
	require.NoError(t, <-done)
}

func TestConcurrentAddTrackAndStop(t *testing.T) {
	p := newProtect(t)
	client, err := Dial(p.source())
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- client.Start() }()

	media := client.Medias[0]
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tr := core.NewReceiver(media, media.Codecs[0])
			_ = client.AddTrack(media, media.Codecs[0], tr)
			tr.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 960, SSRC: 1}, Payload: voice(1)})
		}()
	}
	time.Sleep(5 * time.Millisecond)
	require.NoError(t, client.Stop())
	wg.Wait()
	require.NoError(t, <-done)
}

func TestIdleRefresh(t *testing.T) {
	defer func(d time.Duration) { idleTimeout = d }(idleTimeout)
	idleTimeout = 80 * time.Millisecond

	p := newProtect(t)
	client, err := Dial(p.source())
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- client.Start() }()

	media := client.Medias[0]
	track := core.NewReceiver(media, media.Codecs[0])
	require.NoError(t, client.AddTrack(media, media.Codecs[0], track))

	track.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 960, SSRC: 1}, Payload: voice(1)})
	_ = p.readRTP(t)
	require.EqualValues(t, 1, p.posts.Load())

	// Wait past idleTimeout -> socket closes and returns to standby
	time.Sleep(150 * time.Millisecond)

	// Next packet cleanly opens a fresh talkback session
	track.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 1920, SSRC: 1}, Payload: voice(2)})
	out := p.readRTP(t)
	require.Equal(t, voice(2), out.Payload)
	require.EqualValues(t, 2, p.posts.Load())

	require.NoError(t, client.Stop())
	require.NoError(t, <-done)
}

func TestRequestDoesNotFollowRedirect(t *testing.T) {
	var leaked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer other.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer srv.Close()

	_, err := Dial("unifi:" + srv.URL + "?camera_id=cam1&api_key=secret-key")
	require.Error(t, err)
	require.EqualValues(t, 0, leaked.Load())
}

func TestTalkbackAddrValidation(t *testing.T) {
	addr, err := TalkbackAddr("rtp://192.168.1.1:7004")
	require.NoError(t, err)
	require.Equal(t, "192.168.1.1:7004", addr)

	addr, err = TalkbackAddr("rtp://[fd00::1]:7004/")
	require.NoError(t, err)
	require.Equal(t, "[fd00::1]:7004", addr)

	for _, bad := range []string{
		"",
		"udp://192.168.1.1:7004",
		"rtp://192.168.1.1:7004?localport=7004",
		"rtp://user:pass@192.168.1.1:7004",
		"rtp://192.168.1.1:7004/path",
		"rtp://192.168.1.1:7004#frag",
		"rtp://192.168.1.1",
		"rtp://192.168.1.1:0",
		"rtp://192.168.1.1:70000",
		"rtp://:7004",
		"rtp://0.0.0.0:7004",
		"rtp://[::]:7004",
	} {
		_, err := TalkbackAddr(bad)
		require.Error(t, err, bad)
	}
}

func TestTalkbackSessionErrorsAndRetryDelay(t *testing.T) {
	p := newProtect(t)
	p.setSession(Session{URL: "rtp://127.0.0.1:7004", Codec: "aac", SamplingRate: 16000})
	client, err := Dial(p.source())
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() { done <- client.Start() }()

	media := client.Medias[0]
	track := core.NewReceiver(media, media.Codecs[0])
	require.NoError(t, client.AddTrack(media, media.Codecs[0], track))
	track.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 960}, Payload: voice(1)})

	err = <-done
	require.EqualError(t, err, "unifi: unsupported talkback codec: aac")
	require.NoError(t, client.Stop())

	// Session URL is never registered as a secret
	p2 := newProtect(t)
	sessionURL := "rtp://" + p2.udp.LocalAddr().String()
	c2, err := Dial(p2.source())
	require.NoError(t, err)
	d2 := make(chan error, 1)
	go func() { d2 <- c2.Start() }()
	m2 := c2.Medias[0]
	t2 := core.NewReceiver(m2, m2.Codecs[0])
	require.NoError(t, c2.AddTrack(m2, m2.Codecs[0], t2))
	t2.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 960}, Payload: voice(1)})
	_ = p2.readRTP(t)
	require.Equal(t, sessionURL, creds.SecretString(sessionURL))
	require.NoError(t, c2.Stop())
	require.NoError(t, <-d2)

	// Stop() interrupts retryDelay immediately
	defer func(d time.Duration) { retryDelay = d }(retryDelay)
	retryDelay = time.Hour
	p3 := newProtect(t)
	p3.setSession(Session{URL: "", Codec: "opus"})
	c3, err := Dial(p3.source())
	require.NoError(t, err)
	d3 := make(chan error, 1)
	go func() { d3 <- c3.Start() }()
	m3 := c3.Medias[0]
	t3 := core.NewReceiver(m3, m3.Codecs[0])
	require.NoError(t, c3.AddTrack(m3, m3.Codecs[0], t3))
	t3.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 960}, Payload: voice(1)})
	time.Sleep(40 * time.Millisecond)
	require.NoError(t, c3.Stop())
	select {
	case err := <-d3:
		require.EqualError(t, err, "unifi: talkback url required")
	case <-time.After(time.Second):
		t.Fatal("Stop did not cancel retryDelay")
	}

	// Verify RTP wire header exact byte layout
	retryDelay = 0
	p4 := newProtect(t)
	c4, err := Dial(p4.source())
	require.NoError(t, err)
	d4 := make(chan error, 1)
	go func() { d4 <- c4.Start() }()
	m4 := c4.Medias[0]
	t4 := core.NewReceiver(m4, m4.Codecs[0])
	require.NoError(t, c4.AddTrack(m4, m4.Codecs[0], t4))
	t4.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 960}, Payload: voice(0xaa)})
	_ = p4.udp.SetReadDeadline(time.Now().Add(time.Second))
	raw := make([]byte, 64)
	n, _, err := p4.udp.ReadFromUDP(raw)
	require.NoError(t, err)
	require.Equal(t, 16, n)
	require.Equal(t, byte(0x80), raw[0])
	require.Equal(t, byte(0x80|opusPayloadType), raw[1])
	require.Equal(t, uint32(960), binary.BigEndian.Uint32(raw[4:8]))
	require.Equal(t, voice(0xaa), raw[12:16])
	require.NoError(t, c4.Stop())
	require.NoError(t, <-d4)
}
