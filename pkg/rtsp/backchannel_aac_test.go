package rtsp

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
)

func TestAACBackchannel(t *testing.T) {
	// The camera requires AAC-LC/16000, while the browser sends PCMU/8000.
	sdp := strings.Replace(backchannelSDP,
		"m=audio 0 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000",
		"m=audio 0 RTP/AVP 97\r\na=rtpmap:97 MPEG4-GENERIC/16000/1\r\na=fmtp:97 "+aac.FMTP+"1408", 1)

	for _, separate := range []bool{false, true} {
		name := "main"
		if separate {
			name = "separate"
		}
		t.Run(name, func(t *testing.T) {
			cam := newFakeCameraWithSDP(t, -1, sdp)
			defer cam.ln.Close()
			client := NewClient("rtsp://" + cam.ln.Addr().String() + "/stream")
			client.Backchannel = true
			if err := client.Dial(); err != nil {
				t.Fatal(err)
			}
			defer client.Stop()
			if err := client.Describe(); err != nil {
				t.Fatal(err)
			}
			video, audio := client.Medias[0], client.Medias[1]
			if _, err := client.GetTrack(video, video.Codecs[0]); err != nil {
				t.Fatal(err)
			}

			if separate {
				go func() { _ = client.Start() }()
				if got := waitPlayed(t, cam); got != 0 {
					t.Fatalf("initial PLAY session = %d", got)
				}
			}

			src := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000, PayloadType: 0}
			dst := transcode.MatchCodec(audio, src)
			if dst == nil || dst.Name != core.CodecAAC || dst.ClockRate != 16000 || dst.PayloadType != 97 {
				t.Fatalf("unexpected backchannel codec: %v", dst)
			}
			decoder, err := aac.NewDecoder(aac.LCConfig(dst))
			if err != nil {
				t.Fatal(err)
			}

			mic := core.NewReceiver(nil, src)
			if err := client.AddTrack(audio, dst, mic); err != nil {
				t.Fatal(err)
			}
			wantSession := 1
			if !separate {
				wantSession = 0
				go func() { _ = client.Start() }()
			}
			if got := waitPlayed(t, cam); got != wantSession {
				t.Fatalf("PLAY session = %d, want %d", got, wantSession)
			}

			// Check real RTP on the camera side, including the AU header and
			// decoded sample count. Each input packet contains 20 ms of G.711.
			var prev rtp.Packet
			var count int
			for seq := range uint16(200) {
				mic.Input(&rtp.Packet{
					Header:  rtp.Header{Version: 2, Marker: true, SequenceNumber: seq},
					Payload: bytes.Repeat([]byte{0xff}, 160),
				})
				select {
				case frame := <-cam.rtp:
					var p rtp.Packet
					if err := p.Unmarshal(frame.data); err != nil {
						t.Fatal(err)
					}
					if frame.session != wantSession || frame.channel != fakeBackchannelChannel ||
						p.PayloadType != 97 || !p.Marker || p.SSRC == 0 {
						t.Fatalf("unexpected RTP: session=%d channel=%d header=%+v", frame.session, frame.channel, p.Header)
					}
					if len(p.Payload) < 4 || binary.BigEndian.Uint16(p.Payload) != 16 ||
						int(binary.BigEndian.Uint16(p.Payload[2:])>>3) != len(p.Payload)-4 {
						t.Fatal("invalid AAC AU header")
					}
					samples, err := decoder.Decode(nil, p.Payload[4:])
					if err != nil || len(samples) != aac.AUTime {
						t.Fatalf("invalid AAC access unit: %v", err)
					}
					if count != 0 {
						if p.Timestamp-prev.Timestamp != aac.AUTime || p.SequenceNumber-prev.SequenceNumber != 1 || p.SSRC != prev.SSRC {
							t.Fatal("invalid AAC RTP clock or sequence")
						}
						return
					}
					prev = p
					count++
				case <-time.After(20 * time.Millisecond):
				}
			}
			t.Fatal("AAC backchannel RTP timeout")
		})
	}
}
