package homekit

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
	"github.com/AlexxIT/go2rtc/pkg/homekit"
	"github.com/AlexxIT/go2rtc/pkg/mpegts"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/AlexxIT/go2rtc/pkg/srtp"
	"github.com/pion/rtp"
)

// First packet of a synthetic 500 Hz mono test tone, 16 kHz libopus VoIP,
// 16 kbps, frame durations 20 and 60 ms. No camera or speech recordings.
const tone20 = "48822e5d6c7e40e60000074c06d0005ba61e0dadd48af9b7540457da8fe6136e7d097244e5f6d1ff058a4c8222c3a9dd9fb5d073ba5fa369c3d052110e3a9020"
const tone60 = "58e08b975b1f9267800001d357f6ef4c0b5306979728a62c9896d91e28b82da053e16a05e9a57a4af43f6860facee0e3667373cd2cb9d1fea8cded6571f5fcffe93a2ded3cc7391a8fbb0c16a52ff9e189666450fca13510c7bdbf368e9382bebadce38cc9c1d681c964b1f9f14cd3fa086ef1d947e724a804f9cbdc04b2d35e83dcce038f37a360ba906b467d69878cf3b32d617936d57b726e14576efebcbca0ffe193f15ae0"

func TestSpeakerOptInAndMute(t *testing.T) {
	s := &server{accessory: camera.NewAccessory("test", "test", "test", "1", "1")}
	view := &controllerView{server: s}
	mic := s.accessory.GetService("112").GetCharacter("11A").IID
	for _, source := range []string{"rtsp://fake", "tapo://fake#media=video", "tapo://fake#backchannel=0", "tapo://fake"} {
		if s.enableSpeaker([]string{source}) || s.accessory.GetService("113") != nil {
			t.Fatal("unexpected speaker")
		}
	}
	if !s.enableSpeaker([]string{"tapo://fake#backchannel=1"}) {
		t.Fatal("missing speaker")
	}
	iid := s.speaker.muteIID
	if mic == iid || s.accessory.GetService("112").GetCharacter("11A").IID != mic {
		t.Fatal("changed microphone")
	}
	view.SetCharacteristic(nil, 1, mic, true)
	if view.GetCharacteristic(nil, 1, iid) != false {
		t.Fatal("microphone controls speaker")
	}
	view.SetCharacteristic(nil, 1, iid, true)
	if view.GetCharacteristic(nil, 1, iid) != true || s.GetAccessories(nil)[0].GetCharacterByID(iid).Value != true {
		t.Fatal("mute not reflected")
	}
	view.SetCharacteristic(nil, 1, iid, nil) // event subscription, no value
	if view.GetCharacteristic(nil, 1, iid) != true {
		t.Fatal("subscription changed mute")
	}
	view.SetCharacteristic(nil, 1, iid, float64(0))
	if view.GetCharacteristic(nil, 1, iid) != false {
		t.Fatal("failed to unmute")
	}
}

type localConn struct{ net.Conn }

func (localConn) LocalAddr() net.Addr    { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (c localConn) RemoteAddr() net.Addr { return c.LocalAddr() }

// Exercise the normal SRTP sender/receiver and the actual Tapo client against
// a loopback-only camera. No app pairing or physical speaker is involved.
func TestTalkbackLoopback(t *testing.T) {
	for _, ms := range []int{20, 60} {
		t.Run(strconv.Itoa(ms), func(t *testing.T) {
			ln, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			s := &server{accessory: camera.NewAccessory("test", "test", "test", "1", "1")}
			if !s.enableSpeaker([]string{"tapo://admin:dummy@" + ln.Addr().String() + "#backchannel=1"}) {
				t.Fatal("no speaker")
			}
			local := srtp.NewServer("127.0.0.1:0")
			remote := srtp.NewServer("127.0.0.1:0")
			c := homekit.NewConsumer(localConn{}, local)
			c.Talkback = s.speaker.start()
			defer c.Stop()
			keys := camera.SRTPCryptoSuite{MasterKey: strings.Repeat("x", 16), MasterSalt: strings.Repeat("y", 14)}
			c.SetOffer(&camera.SetupEndpointsRequest{SessionID: "trial", Address: camera.Address{IPAddr: "127.0.0.1"}, AudioCrypto: keys, VideoCrypto: keys})
			answer := c.GetAnswer()
			pt := byte(110)
			if ms == 60 {
				pt = 111
			}
			conf := camera.SelectedStreamConfiguration{
				Control:    camera.SessionControl{SessionID: "trial", Command: camera.SessionCommandStart},
				VideoCodec: camera.VideoCodecConfiguration{RTPParams: []camera.RTPParams{{SSRC: 21, PayloadType: 99}}},
				AudioCodec: camera.AudioCodecConfiguration{
					CodecType:   camera.AudioCodecTypeOpus,
					CodecParams: []camera.AudioCodecParameters{{Channels: 1, RTPTime: []byte{byte(ms)}}},
					RTPParams:   []camera.RTPParams{{SSRC: 22, PayloadType: pt}},
				},
			}
			if !c.SetConfig(&conf) {
				t.Fatal("setup")
			}
			peer := &srtp.Session{
				Local:        &srtp.Endpoint{Addr: "127.0.0.1", SSRC: 22, MasterKey: []byte(keys.MasterKey), MasterSalt: []byte(keys.MasterSalt)},
				Remote:       &srtp.Endpoint{Addr: "127.0.0.1", Port: uint16(local.Port()), SSRC: answer.AudioSSRC, MasterKey: []byte(answer.AudioCrypto.MasterKey), MasterSalt: []byte(answer.AudioCrypto.MasterSalt)},
				PayloadType:  pt,
				RTCPInterval: time.Minute,
			}
			remote.AddSession(peer)
			defer remote.DelSession(peer)
			data, _ := hex.DecodeString(map[int]string{20: tone20, 60: tone60}[ms])
			for i := 0; i < 2; i++ {
				pkt := &rtp.Packet{Header: rtp.Header{SequenceNumber: uint16(i + 1), Timestamp: uint32(i * ms * 16), Marker: i == 0}, Payload: data}
				if n, err := peer.WriteRTP(pkt); err != nil || n == 0 {
					t.Fatalf("send: %v", err)
				}
			}
			_ = ln.(*net.TCPListener).SetDeadline(time.Now().Add(2 * time.Second))
			wire, err := ln.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer wire.Close()
			_ = wire.SetDeadline(time.Now().Add(2 * time.Second))
			rd := bufio.NewReader(wire)
			for _, reply := range []string{"401 Unauthorized\r\nWWW-Authenticate: Digest realm=\"local\", nonce=\"test\", qop=\"auth\"", "200 OK"} {
				if _, err = http.ReadRequest(rd); err != nil {
					t.Fatal(err)
				}
				fmt.Fprintf(wire, "HTTP/1.1 %s\r\nContent-Length: 0\r\n\r\n", reply)
			}
			if body := readPart(t, rd, "application/json"); !bytes.Contains(body, []byte(`"talk"`)) {
				t.Fatal("unexpected preview")
			}
			fmt.Fprint(wire, "----device-stream-boundary--\r\nContent-Type: application/json\r\n\r\n{\"params\":{\"session_id\":\"test\"}}\r\n----device-stream-boundary----\r\n")
			demux := mpegts.NewDemuxer()
			for i := -1; i < 2; i++ {
				b := readPart(t, rd, "audio/mp2t")
				pkt, err := demux.ReadPacket(bytes.NewReader(b))
				if err != nil {
					t.Fatal(err)
				}
				if i < 0 {
					continue
				}
				if pkt.PayloadType != mpegts.StreamTypePCMATapo || len(pkt.Payload) != ms*8 || pkt.Timestamp != uint32(i*ms*90) {
					t.Fatalf("bad packet type=%d samples=%d timestamp=%d", pkt.PayloadType, len(pkt.Payload), pkt.Timestamp)
				}
				peak := 0
				for _, b := range pkt.Payload {
					peak = max(peak, int(pcm.PCMAtoPCM(b)))
				}
				if peak < 500 {
					t.Fatalf("unexpected silence, peak=%d", peak)
				}
			}
			_ = c.Stop()
			if local.GetSession(21) != nil || local.GetSession(22) != nil {
				t.Fatal("SRTP sessions retained")
			}
			if _, err = rd.ReadByte(); err != io.EOF {
				t.Fatalf("talk session still open: %v", err)
			}
		})
	}
}

func readPart(t *testing.T, rd *bufio.Reader, kind string) []byte {
	t.Helper()
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			continue
		}
		if line != "----client-stream-boundary--\r\n" {
			t.Fatal("missing boundary")
		}
		break
	}
	header, err := textproto.NewReader(rd).ReadMIMEHeader()
	if err != nil || header.Get("Content-Type") != kind {
		t.Fatalf("part: %v %v", header, err)
	}
	if kind == "audio/mp2t" && header.Get("X-Session-Id") != "test" {
		t.Fatal("missing session")
	}
	size, _ := strconv.Atoi(header.Get("Content-Length"))
	data := make([]byte, size)
	if _, err = io.ReadFull(rd, data); err != nil {
		t.Fatal(err)
	}
	return data
}

type fakeSpeaker struct {
	wrote  chan struct{}
	closed chan struct{}
}

func (f *fakeSpeaker) WritePCMA(_ []byte) error { f.wrote <- struct{}{}; return nil }
func (f *fakeSpeaker) Close() error             { close(f.closed); return nil }

func TestTalkbackDelayedOpen(t *testing.T) {
	tone, _ := hex.DecodeString(tone20)
	for _, action := range []string{"mute-unmute", "suspend-resume", "stop"} {
		t.Run(action, func(t *testing.T) {
			opened, ready := make(chan struct{}), make(chan struct{})
			fake := &fakeSpeaker{make(chan struct{}, 1), make(chan struct{})}
			s := &speaker{open: func() (speakerOutput, error) { close(opened); <-ready; return fake, nil }}
			talk := s.start()
			defer talk.Close()
			talk.WriteOpus(tone)
			select {
			case <-opened:
			case <-time.After(2 * time.Second):
				t.Fatal("no connection")
			}
			if s.busy.TryLock() {
				t.Fatal("second speaker allowed")
			}
			switch action {
			case "mute-unmute":
				s.setMuted(true)
				talk.WriteOpus(tone)
				s.setMuted(false)
			case "suspend-resume":
				talk.Pause(true)
				talk.WriteOpus(tone)
				talk.Pause(false)
			case "stop":
				talk.Close()
				talk.WriteOpus(tone)
			}
			close(ready)
			select {
			case <-fake.closed:
			case <-time.After(2 * time.Second):
				t.Fatal("talk not released")
			}
			if len(fake.wrote) != 0 {
				t.Fatal("stale audio leaked")
			}
		})
	}
}

func TestTalkbackIdle(t *testing.T) {
	fake := &fakeSpeaker{make(chan struct{}, 1), make(chan struct{})}
	s := &speaker{open: func() (speakerOutput, error) { return fake, nil }}
	talk := s.start()
	defer talk.Close()
	tone, _ := hex.DecodeString(tone20)
	talk.WriteOpus(tone)
	select {
	case <-fake.wrote:
	case <-time.After(time.Second):
		t.Fatal("no audio")
	}
	select {
	case <-fake.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("idle connection not closed")
	}
}
