package rtsp

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/pion/rtp"
)

func TestServerReusesSessionForTracks(t *testing.T) {
	peer, conn := net.Pipe()
	defer peer.Close()
	defer conn.Close()
	if err := peer.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	server := NewServer(conn)
	server.mode = core.ModePassiveConsumer
	codecs := []*core.Codec{
		{Name: core.CodecH264, ClockRate: 90000, PayloadType: 96},
		{Name: core.CodecPCMA, ClockRate: 8000, PayloadType: 8},
	}
	for _, codec := range codecs {
		media := &core.Media{Kind: core.GetKind(codec.Name), Direction: core.DirectionRecvonly, Codecs: []*core.Codec{codec}}
		track := core.NewReceiver(media, codec)
		if err := server.AddTrack(media, codec, track); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		for _, sender := range server.Senders {
			sender.Close()
		}
	}()
	done := make(chan error, 1)
	go func() { done <- server.Accept() }()
	reader := bufio.NewReader(peer)
	session := ""
	for i := range 2 {
		_, err := fmt.Fprintf(peer, "SETUP rtsp://camera.test/stream/trackID=%d RTSP/1.0\r\nCSeq: %d\r\nTransport: RTP/AVP/TCP;unicast;interleaved=%d-%d\r\nSession: %s\r\n\r\n", i, i+1, 2*i, 2*i+1, session)
		if err != nil {
			t.Fatal(err)
		}
		response, err := tcp.ReadResponse(reader)
		if err != nil {
			t.Fatal(err)
		}
		if got := response.StatusCode; got != 200 {
			t.Fatalf("response.StatusCode = %v, want %v", got, 200)
		}
		current, _, _ := strings.Cut(response.Header.Get("Session"), ";")
		if got := len(current); got == 0 {
			t.Fatalf("len(current) = %v, want nonzero, not %v", got, 0)
		}
		if i == 0 {
			session = current
		} else {
			if want, got := session, current; got != want {
				t.Fatalf("current = %q, want %q", got, want)
			}
		}
		if want, got := fmt.Sprintf("RTP/AVP/TCP;unicast;interleaved=%d-%d", 2*i, 2*i+1), response.Header.Get("Transport"); got != want {
			t.Fatalf("response.Header.Get(\"Transport\") = %q, want %q", got, want)
		}
	}
	_, err := fmt.Fprintf(peer, "PLAY rtsp://camera.test/stream RTSP/1.0\r\nCSeq: 3\r\nSession: %s\r\n\r\n", session)
	if err != nil {
		t.Fatal(err)
	}
	response, err := tcp.ReadResponse(reader)
	if err != nil {
		t.Fatal(err)
	}
	if got := response.StatusCode; got != 200 {
		t.Fatalf("response.StatusCode = %v, want %v", got, 200)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for i, sender := range server.Senders {
		sent := make(chan struct{})
		go func() {
			sender.Handler(&rtp.Packet{Header: rtp.Header{Version: 2, Marker: true, SequenceNumber: 1}, Payload: []byte{1, 2, 3}})
			close(sent)
		}()
		header := make([]byte, 4)
		_, err = io.ReadFull(reader, header)
		if err != nil {
			t.Fatal(err)
		}
		if got := header[0]; got != byte('$') {
			t.Fatalf("header[0] = %v, want %v", got, byte('$'))
		}
		if want, got := byte(2*i), header[1]; got != want {
			t.Fatalf("header[1] = %v, want %v", got, want)
		}
		payload := make([]byte, int(header[2])<<8|int(header[3]))
		_, err = io.ReadFull(reader, payload)
		if err != nil {
			t.Fatal(err)
		}
		packet := new(rtp.Packet)
		if err := packet.Unmarshal(payload); err != nil {
			t.Fatal(err)
		}
		if want, got := []byte{1, 2, 3}, packet.Payload; !bytes.Equal(got, want) {
			t.Fatalf("packet.Payload = %x, want %x", got, want)
		}
		<-sent
	}
}

func TestServerAnnounce(t *testing.T) {
	const header = "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n"
	const video = "m=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=control:trackID=0\r\n"
	const audio = "m=audio 0 RTP/AVP 8\r\na=control:trackID=1\r\n"
	const invalid = "m=audio 0 RTP/AVP\r\na=control:trackID=1\r\n"

	for _, tt := range []struct {
		name, medias string
		wantErr      bool
	}{
		{"missing formats", invalid, true},
		{"missing formats after valid media", video + invalid, true},
		{"valid media", video + audio, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			peer, conn := net.Pipe()
			defer peer.Close()
			defer conn.Close()
			if err := peer.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}

			server := NewServer(conn)
			done := make(chan error, 1)
			go func() { done <- server.Accept() }()

			body := header + tt.medias
			_, err := fmt.Fprintf(peer, "ANNOUNCE rtsp://camera.test/stream RTSP/1.0\r\nCSeq: 1\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
			if err != nil {
				t.Fatal(err)
			}

			if tt.wantErr {
				if err, want := <-done, "SDP media has no codecs"; err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("error = %v, want %v", err, want)
				}
				if got := len(server.Receivers); got != 0 {
					t.Fatalf("len(server.Receivers) = %v, want %v", got, 0)
				}
				if got := server.mode; got != 0 {
					t.Fatalf("server.mode = %v, want %v", got, 0)
				}
				return
			}

			reader := bufio.NewReader(peer)
			res, err := tcp.ReadResponse(reader)
			if err != nil {
				t.Fatal(err)
			}
			if got := res.StatusCode; got != 200 {
				t.Fatalf("res.StatusCode = %v, want %v", got, 200)
			}

			_, err = fmt.Fprint(peer, "RECORD rtsp://camera.test/stream RTSP/1.0\r\nCSeq: 2\r\n\r\n")
			if err != nil {
				t.Fatal(err)
			}
			res, err = tcp.ReadResponse(reader)
			if err != nil {
				t.Fatal(err)
			}
			if got := res.StatusCode; got != 200 {
				t.Fatalf("res.StatusCode = %v, want %v", got, 200)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}

			if got := server.mode; got != core.ModePassiveProducer {
				t.Fatalf("server.mode = %v, want %v", got, core.ModePassiveProducer)
			}
			if got := len(server.Receivers); got != 2 {
				t.Fatalf("len(server.Receivers) = %v, want %v", got, 2)
			}
			if got := server.Receivers[0].Codec.Name; got != core.CodecH264 {
				t.Fatalf("server.Receivers[0].Codec.Name = %q, want %q", got, core.CodecH264)
			}
			if got := server.Receivers[1].Codec.Name; got != core.CodecPCMA {
				t.Fatalf("server.Receivers[1].Codec.Name = %q, want %q", got, core.CodecPCMA)
			}
			if got := server.Receivers[0].ID; got != byte(0) {
				t.Fatalf("server.Receivers[0].ID = %v, want %v", got, byte(0))
			}
			if got := server.Receivers[1].ID; got != byte(2) {
				t.Fatalf("server.Receivers[1].ID = %v, want %v", got, byte(2))
			}
		})
	}
}

// A keyframe requested on DESCRIBE is lost: the server drops packets until
// SETUP. The server requests it after PLAY, only for a configured video track.
func TestServerKeyframeOnPlay(t *testing.T) {
	tests := []struct {
		name  string
		setup []int // SETUP track IDs, nil - the client closes after DESCRIBE
		want  int32
	}{
		{name: "describe only", want: 0},
		{name: "audio only", setup: []int{1}, want: 0},
		{name: "video", setup: []int{0}, want: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peer, conn := net.Pipe()
				defer peer.Close()
				defer conn.Close()

				var requests atomic.Int32
				server := NewServer(conn)
				server.mode = core.ModePassiveConsumer
				server.Listen(func(msg any) {
					if msg != MethodDescribe {
						return
					}
					// add tracks of a running source, as streams.AddConsumer does
					codecs := []*core.Codec{
						{Name: core.CodecH264, ClockRate: 90000, PayloadType: 96},
						{Name: core.CodecPCMA, ClockRate: 8000, PayloadType: 8},
					}
					for _, codec := range codecs {
						media := &core.Media{Kind: core.GetKind(codec.Name), Direction: core.DirectionSendonly, Codecs: []*core.Codec{codec}}
						track := core.NewReceiver(media, codec)
						track.OnKeyframe(func() {
							if !server.playOK.Load() {
								t.Error("keyframe requested before PLAY")
							}
							requests.Add(1)
						})
						if err := server.AddTrack(media, codec, track); err != nil {
							t.Error(err)
						}
						if media.Kind == core.KindVideo {
							server.DeferKeyframe(media, track)
						}
					}
				})
				defer func() {
					for _, sender := range server.Senders {
						sender.Close()
					}
				}()

				done := make(chan error, 1)
				go func() { done <- server.Accept() }()

				reader := bufio.NewReader(peer)
				request := func(format string, args ...any) *tcp.Response {
					t.Helper()
					if _, err := fmt.Fprintf(peer, format, args...); err != nil {
						t.Fatal(err)
					}
					response, err := tcp.ReadResponse(reader)
					if err != nil {
						t.Fatal(err)
					}
					if got := response.StatusCode; got != 200 {
						t.Fatalf("response.StatusCode = %v, want %v", got, 200)
					}
					return response
				}

				request("DESCRIBE rtsp://camera.test/stream RTSP/1.0\r\nCSeq: 1\r\n\r\n")
				var session string
				for i, id := range test.setup {
					response := request("SETUP rtsp://camera.test/stream/trackID=%d RTSP/1.0\r\nCSeq: %d\r\nTransport: RTP/AVP/TCP;unicast;interleaved=%d-%d\r\nSession: %s\r\n\r\n", id, i+2, 2*id, 2*id+1, session)
					session, _, _ = strings.Cut(response.Header.Get("Session"), ";")
				}

				synctest.Wait()
				if got := requests.Load(); got != 0 {
					t.Fatalf("keyframe requests before PLAY = %d, want 0", got)
				}

				if test.setup != nil {
					request("PLAY rtsp://camera.test/stream RTSP/1.0\r\nCSeq: 9\r\nSession: %s\r\n\r\n", session)
					if err := <-done; err != nil {
						t.Fatal(err)
					}
				} else {
					_ = peer.Close()
					<-done
				}

				synctest.Wait()
				if got := requests.Load(); got != test.want {
					t.Fatalf("keyframe requests = %d, want %d", got, test.want)
				}
			})
		})
	}
}
