package homekit

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/hap"
	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
	"github.com/AlexxIT/go2rtc/pkg/hap/tlv8"
	"github.com/AlexxIT/go2rtc/pkg/srtp"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	pion "github.com/pion/srtp/v3"
)

const (
	fakeKey  = "0123456789abcdef"
	fakeSalt = "0123456789abcd"

	fakeVideoSSRC = 1001
	fakeAudioSSRC = 1002
)

var hd = camera.VideoCodecAttributes{Width: 1280, Height: 720, Framerate: 30}

func noErr(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func equal(t testing.TB, want, got any) {
	t.Helper()
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

type fakePacket struct {
	rtp.Packet
	at time.Time
}

// fakeCamera has two stream services and a speaker. Like a real one, it refuses
// wrong commands with a successful HTTP status and drops repeated audio packets.
type fakeCamera struct {
	status [2]byte
	sizes  [2][]camera.VideoCodecAttributes
	codec  byte
	key    string // for the audio

	udp net.PacketConn

	mu       sync.Mutex
	req      camera.SetupEndpointsRequest
	selected camera.SelectedStreamConfiguration
	commands []byte // only accepted commands
	audio    []fakePacket
}

func newFakeCamera(t testing.TB) *fakeCamera {
	udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
	noErr(t, err)
	t.Cleanup(func() { _ = udp.Close() })
	return &fakeCamera{
		udp: udp, codec: camera.AudioCodecTypeAACELD, key: fakeKey,
		sizes: [2][]camera.VideoCodecAttributes{{hd}, {hd}},
	}
}

func (f *fakeCamera) accessory() *hap.Accessory {
	acc := &hap.Accessory{AID: 1, Services: []*hap.Service{{Type: typeSpeaker, IID: 300}}}
	for i := range f.status {
		iid := uint64(i+1) * 100
		char := func(id uint64, typ string, v any) *hap.Character {
			value, _ := tlv8.MarshalBase64(v)
			return &hap.Character{Type: typ, IID: iid + id, Format: "tlv8", Value: value}
		}
		acc.Services = append(acc.Services, &hap.Service{Type: "110", IID: iid, Characters: []*hap.Character{
			char(1, camera.TypeStreamingStatus, camera.StreamingStatus{Status: f.status[i]}),
			char(2, camera.TypeSupportedVideoStreamConfiguration, camera.SupportedVideoStreamConfiguration{
				Codecs: []camera.VideoCodecConfiguration{{
					CodecParams: []camera.VideoCodecParameters{{ProfileID: []byte{1}, Level: []byte{2}}},
					VideoAttrs:  f.sizes[i],
				}},
			}),
			char(3, camera.TypeSupportedAudioStreamConfiguration, camera.SupportedAudioStreamConfiguration{
				Codecs: []camera.AudioCodecConfiguration{{
					CodecType: f.codec,
					CodecParams: []camera.AudioCodecParameters{
						{Channels: 1, SampleRate: []byte{camera.AudioCodecSampleRate16Khz}},
					},
				}},
			}),
			char(4, camera.TypeSetupEndpoints, struct{}{}),
			char(5, camera.TypeSelectedStreamConfiguration, struct{}{}),
		}})
	}
	return acc
}

func (f *fakeCamera) serve(conn net.Conn) {
	rd := bufio.NewReader(conn)
	for {
		req, err := http.ReadRequest(rd)
		if err != nil {
			return
		}

		var v any
		code := http.StatusOK
		if req.URL.Path == hap.PathAccessories {
			v = hap.JSONAccessories{Value: []*hap.Accessory{f.accessory()}}
		} else if req.Method == "GET" {
			v = hap.JSONCharacters{Value: []hap.JSONCharacter{{AID: 1, Value: f.endpoints()}}}
		} else {
			var body hap.JSONCharacters
			_ = json.NewDecoder(req.Body).Decode(&body)
			char := body.Value[0]
			time.Sleep(20 * time.Millisecond) // first receive all audio sent before the command
			if f.write(char.IID, char.Value.(string)) {
				code = http.StatusNoContent
			} else {
				code = http.StatusMultiStatus
				v = hap.JSONCharacters{Value: []hap.JSONCharacter{{AID: 1, IID: char.IID, Status: -70410}}}
			}
		}

		var body []byte
		if v != nil {
			body, _ = json.Marshal(v)
		}
		res := http.Response{
			StatusCode: code, ProtoMajor: 1, ProtoMinor: 1,
			ContentLength: int64(len(body)), Body: io.NopCloser(strings.NewReader(string(body))),
		}
		if res.Write(conn) != nil {
			return
		}
	}
}

func (f *fakeCamera) endpoints() string {
	f.mu.Lock()
	defer f.mu.Unlock()

	port := uint16(f.udp.LocalAddr().(*net.UDPAddr).Port)
	value, _ := tlv8.MarshalBase64(camera.SetupEndpointsResponse{
		SessionID:   f.req.SessionID,
		Address:     camera.Address{IPAddr: "127.0.0.1", VideoRTPPort: port, AudioRTPPort: port},
		VideoCrypto: camera.SRTPCryptoSuite{MasterKey: fakeKey, MasterSalt: fakeSalt},
		AudioCrypto: camera.SRTPCryptoSuite{MasterKey: f.key, MasterSalt: fakeSalt},
		VideoSSRC:   fakeVideoSSRC, AudioSSRC: fakeAudioSSRC,
	})
	return value
}

// write returns false if the camera refuses the value.
func (f *fakeCamera) write(iid uint64, value string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	if iid%100 == 4 {
		return tlv8.UnmarshalBase64(value, &f.req) == nil
	}

	var conf camera.SelectedStreamConfiguration
	if tlv8.UnmarshalBase64(value, &conf) != nil || conf.Control.SessionID != f.req.SessionID {
		return false
	}

	switch conf.Control.Command {
	case camera.SessionCommandStart:
		if !slices.Contains(f.sizes[iid/100-1], conf.VideoCodec.VideoAttrs[0]) {
			return false
		}
		f.selected = conf
		go f.receive(f.req)
		go f.send(f.req)
	case camera.SessionCommandEnd:
		// only the control field is allowed
		if raw, _ := base64.StdEncoding.DecodeString(value); len(raw) != 2+int(raw[1]) {
			return false
		}
	}
	f.commands = append(f.commands, conf.Control.Command)
	return true
}

func (f *fakeCamera) ended() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.commands, camera.SessionCommandEnd)
}

// send sends video and sender reports. The client replies to them from another
// goroutine than the audio, so the race detector can check the locks.
func (f *fakeCamera) send(req camera.SetupEndpointsRequest) {
	ctx, _ := pion.CreateContext([]byte(fakeKey), []byte(fakeSalt), pion.ProtectionProfileAes128CmHmacSha1_80)
	addr := &net.UDPAddr{IP: net.ParseIP(req.Address.IPAddr), Port: int(req.Address.VideoRTPPort)}

	for seq := uint16(0); !f.ended(); seq++ {
		b, _ := (&rtp.Packet{
			Header:  rtp.Header{Version: 2, PayloadType: 99, SequenceNumber: seq, SSRC: fakeVideoSSRC},
			Payload: []byte{1, 2, 3},
		}).Marshal()
		b, _ = ctx.EncryptRTP(nil, b, nil)
		if _, err := f.udp.WriteTo(b, addr); err != nil {
			return
		}

		b, _ = (&rtcp.SenderReport{SSRC: fakeAudioSSRC}).Marshal()
		b, _ = ctx.EncryptRTCP(nil, b, nil)
		_, _ = f.udp.WriteTo(b, addr)

		time.Sleep(5 * time.Millisecond)
	}
}

func (f *fakeCamera) receive(req camera.SetupEndpointsRequest) {
	ctx, _ := pion.CreateContext(
		[]byte(req.AudioCrypto.MasterKey), []byte(req.AudioCrypto.MasterSalt),
		pion.ProtectionProfileAes128CmHmacSha1_80, pion.SRTPReplayProtection(64),
	)
	buf := make([]byte, 2048)
	for {
		n, _, err := f.udp.ReadFrom(buf)
		if err != nil {
			return
		}
		p := fakePacket{at: time.Now()}
		// RTCP and repeated packets are errors
		if b, err := ctx.DecryptRTP(nil, buf[:n], nil); err == nil && p.Unmarshal(b) == nil {
			f.mu.Lock()
			f.audio = append(f.audio, p)
			f.mu.Unlock()
		}
	}
}

func (f *fakeCamera) received() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.audio)
}

func (f *fakeCamera) waitAudio(t testing.TB, n int) {
	t.Helper()
	for range 500 {
		if f.received() >= n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("got %d packets, want %d", f.received(), n)
}

// client returns a client connected without mDNS and pairing.
func (f *fakeCamera) client(t testing.TB) *Client {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	noErr(t, err)
	defer ln.Close()
	conn, err := net.Dial("tcp4", ln.Addr().String())
	noErr(t, err)
	srv, err := ln.Accept()
	noErr(t, err)
	go f.serve(srv)
	t.Cleanup(func() { _ = conn.Close(); _ = srv.Close() })

	hc := &hap.Client{DeviceAddress: ln.Addr().String(), Conn: conn}
	// only the pairing creates the private reader
	rd := reflect.ValueOf(hc).Elem().FieldByName("reader")
	*(**bufio.Reader)(unsafe.Pointer(rd.UnsafeAddr())) = bufio.NewReader(conn)

	udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
	noErr(t, err)
	_ = udp.Close()

	return &Client{Connection: core.Connection{Transport: hc}, hap: hc, srtp: srtp.NewServer(udp.LocalAddr().String())}
}

// start returns after the first video packet or after an error.
func start(t testing.TB, c *Client) error {
	t.Helper()
	video := make(chan struct{}, 1)
	for _, media := range c.GetMedias()[:2] {
		track, err := c.GetTrack(media, media.Codecs[0])
		noErr(t, err)
		if media.Kind == core.KindVideo {
			track.AppendChild(&core.Node{Input: func(*core.Packet) {
				select {
				case video <- struct{}{}:
				default:
				}
			}})
		}
	}
	done := make(chan error, 1)
	go func() { done <- c.Start() }()
	select {
	case <-video:
		return nil
	case err := <-done:
		if err == nil {
			t.Fatal("no video")
		}
		return err
	}
}

func eldTrack() *core.Receiver {
	return core.NewReceiver(nil, &core.Codec{
		Name: core.CodecAAC, ClockRate: 16000, Channels: 1,
		FmtpLine: aac.FMTP + "f8f03000", PayloadType: core.PayloadTypeRAW,
	})
}

func play(track *core.Receiver, frames int) {
	for i := range frames { // all at once
		track.Input(&rtp.Packet{Payload: []byte{0xAA, byte(i)}})
	}
}

func TestBackchannel(t *testing.T) {
	f := newFakeCamera(t)
	c := f.client(t)
	first := eldTrack()
	noErr(t, c.AddTrack(nil, nil, first)) // before start
	noErr(t, start(t, c))

	const frames = 10
	play(first, frames)
	f.waitAudio(t, frames)

	// RTP source with two frames in each packet
	second := eldTrack()
	second.Codec.PayloadType = 97
	noErr(t, c.AddTrack(nil, nil, second))
	for i := byte(0); i < frames; i += 2 {
		second.Input(&rtp.Packet{
			Header:  rtp.Header{Version: 2},
			Payload: []byte{0, 32, 0, 2 << 3, 0, 2 << 3, 0xAA, i, 0xAA, i + 1},
		})
	}
	f.waitAudio(t, 2*frames)
	noErr(t, c.Stop())

	f.mu.Lock()
	defer f.mu.Unlock()
	equal(t, []byte{camera.SessionCommandStart, camera.SessionCommandEnd}, f.commands)
	equal(t, []byte{camera.RTPTimeAACELD16}, f.selected.AudioCodec.CodecParams[0].RTPTime)
	for i, p := range f.audio {
		equal(t, uint8(110), p.PayloadType)
		equal(t, uint16(i), p.SequenceNumber)
		equal(t, uint32(i*480), p.Timestamp)
		equal(t, []byte{0, 16, 0, 2 << 3, 0xAA, byte(i % frames)}, p.Payload)
	}
	if d := f.audio[frames-1].at.Sub(f.audio[0].at); d < (frames-2)*talkFrame {
		t.Fatalf("audio is not sent in real time: %v", d)
	}
}

func TestBackchannelManyClips(t *testing.T) {
	f := newFakeCamera(t)
	c := f.client(t)
	noErr(t, start(t, c))

	var goroutines int
	for i := 1; i <= 20; i++ {
		// the source is not closed, same as after the end of the file
		track := eldTrack()
		noErr(t, c.AddTrack(nil, nil, track))
		play(track, 2)
		f.waitAudio(t, 2*i)
		equal(t, 1, len(c.Senders))
		if i == 1 {
			goroutines = runtime.NumGoroutine()
		}
	}
	time.Sleep(50 * time.Millisecond)
	if n := runtime.NumGoroutine(); n > goroutines {
		t.Fatalf("%d goroutines after the first clip, %d after the last one", goroutines, n)
	}
	noErr(t, c.Stop())

	f.mu.Lock()
	defer f.mu.Unlock()
	for i, p := range f.audio {
		equal(t, uint16(i), p.SequenceNumber)
	}
}

func TestBackchannelInterrupt(t *testing.T) {
	f := newFakeCamera(t)
	c := f.client(t)
	noErr(t, start(t, c))

	first := eldTrack()
	noErr(t, c.AddTrack(nil, nil, first))
	play(first, 50) // 1.5 seconds
	f.waitAudio(t, 3)

	second := eldTrack()
	noErr(t, c.AddTrack(nil, nil, second))
	const frames = 5
	for range frames {
		second.Input(&rtp.Packet{Payload: []byte{0xBB, 0}})
	}
	f.waitAudio(t, 3+frames)
	time.Sleep(100 * time.Millisecond)
	noErr(t, c.Stop())

	f.mu.Lock()
	defer f.mu.Unlock()
	for i, p := range f.audio {
		equal(t, uint16(i), p.SequenceNumber)
		// all frames of the second clip go together at the end
		equal(t, i >= len(f.audio)-frames, p.Payload[4] == 0xBB)
	}
}

func TestBackchannelStop(t *testing.T) {
	f := newFakeCamera(t)
	c := f.client(t)
	noErr(t, start(t, c))
	track := eldTrack()
	noErr(t, c.AddTrack(nil, nil, track))

	// another camera keeps the shared socket open
	endpoint := &srtp.Endpoint{Addr: "127.0.0.1", MasterKey: []byte(fakeKey), MasterSalt: []byte(fakeSalt)}
	other := &srtp.Session{Local: endpoint, Remote: endpoint}
	noErr(t, c.srtp.AddSession(other))
	defer c.srtp.DelSession(other)

	play(track, 50) // 1.5 seconds
	f.waitAudio(t, 3)
	noErr(t, c.Stop())
	equal(t, true, f.ended())

	sent := f.received()
	time.Sleep(100 * time.Millisecond)
	equal(t, sent, f.received())
	equal(t, true, sent < 25)
}

func TestBackchannelUnused(t *testing.T) {
	f := newFakeCamera(t)
	c := f.client(t)
	noErr(t, start(t, c))
	noErr(t, c.Stop())
	equal(t, false, f.ended()) // only closes the connection
	equal(t, 0, f.received())
}

func TestBackchannelCodec(t *testing.T) {
	c := &Client{}
	for _, fmtp := range []string{"", aac.FMTP + "1408", aac.FMTP + "F8F02000"} { // unknown, AAC-LC, 512 samples
		track := eldTrack()
		track.Codec.FmtpLine = fmtp
		if c.AddTrack(nil, nil, track) == nil {
			t.Fatalf("wrong codec is accepted: %s", fmtp)
		}
	}
}

func TestBackchannelOtherCodec(t *testing.T) {
	f := newFakeCamera(t)
	f.codec = camera.AudioCodecTypeOpus
	c := f.client(t)
	equal(t, 3, len(c.GetMedias())) // no backchannel
	noErr(t, start(t, c))
	if c.AddTrack(nil, nil, eldTrack()) == nil {
		t.Fatal("stream with Opus can't accept AAC-ELD")
	}
	noErr(t, c.Stop())
}

func TestFreeServiceResolution(t *testing.T) {
	size := func(w, h uint16) camera.VideoCodecAttributes {
		return camera.VideoCodecAttributes{Width: w, Height: h, Framerate: 30}
	}

	for _, test := range []struct {
		firstStatus byte
		maxWidth    int
		want        camera.VideoCodecAttributes
	}{
		{camera.StreamingStatusAvailable, 1280, size(1280, 960)},
		{camera.StreamingStatusInUse, 1280, size(1280, 720)},
		{camera.StreamingStatusInUse, 640, size(640, 480)},
		{camera.StreamingStatusInUse, 0, size(1280, 720)},
	} {
		f := newFakeCamera(t)
		f.status[0] = test.firstStatus
		f.sizes[0] = []camera.VideoCodecAttributes{size(1920, 1080), hd, size(1280, 960), size(640, 480)}
		f.sizes[1] = []camera.VideoCodecAttributes{size(640, 480), hd, size(320, 180)}
		c := f.client(t)
		c.MaxWidth = test.maxWidth
		noErr(t, start(t, c))
		noErr(t, c.Stop())
		equal(t, test.want, f.selected.VideoCodec.VideoAttrs[0])
	}
}

func TestStartRefused(t *testing.T) {
	f := newFakeCamera(t)
	f.sizes[0] = []camera.VideoCodecAttributes{{Width: 1920, Height: 1080, Framerate: 30}}
	c := f.client(t)
	c.MaxWidth = 1280 // the camera has nothing for this limit
	err := start(t, c)
	if err == nil || !strings.Contains(err.Error(), "-70410") {
		t.Fatalf("got %v, want the camera status", err)
	}
	noErr(t, c.Stop())
}

func TestAudioSessionError(t *testing.T) {
	f := newFakeCamera(t)
	f.key = "short"
	c := f.client(t)
	if start(t, c) == nil {
		t.Fatal("wrong audio key should be an error")
	}

	// the video session is removed, so the port is free even before the stop
	port := c.srtp.Port()
	conn, err := net.ListenPacket("udp4", (&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}).String())
	noErr(t, err)
	_ = conn.Close()
	noErr(t, c.Stop())
}

func TestPortBusy(t *testing.T) {
	busy, err := net.ListenPacket("udp4", "127.0.0.1:0")
	noErr(t, err)
	defer busy.Close()

	c := newFakeCamera(t).client(t)
	c.srtp = srtp.NewServer(busy.LocalAddr().String())
	track := eldTrack()
	noErr(t, c.AddTrack(nil, nil, track))
	if start(t, c) == nil {
		t.Fatal("busy port should be an error")
	}
	play(track, 1) // should be ignored
	noErr(t, c.Stop())
}
