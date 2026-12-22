package rtsp

import (
	"bufio"
	"net"
	"strconv"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/rtsp"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
)

const testSDP = "v=0\r\n" +
	"o=- 1 1 IN IP4 0.0.0.0\r\n" +
	"s=test\r\n" +
	"c=IN IP4 0.0.0.0\r\n" +
	"t=0 0\r\n" +
	"m=video 0 RTP/AVP 96\r\n" +
	"a=rtpmap:96 H264/90000\r\n" +
	"a=control:trackID=0\r\n"

func TestBackchannelOption(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				r := bufio.NewReader(conn)
				for {
					req, err := tcp.ReadRequest(r)
					if err != nil {
						return
					}
					res := "RTSP/1.0 200 OK\r\nCSeq: " + req.Header.Get("CSeq") + "\r\n" +
						"Content-Type: application/sdp\r\nContent-Length: " + strconv.Itoa(len(testSDP)) + "\r\n\r\n" + testSDP
					if _, err = conn.Write([]byte(res)); err != nil {
						return
					}
				}
			}()
		}
	}()

	for _, tt := range []struct {
		query               string
		backchannel, noPlay bool
	}{
		{"", true, false},
		{"#backchannel=1", true, false},
		{"#backchannel=0", false, false},
		{"#backchannel=noplay", true, true},
	} {
		t.Run(tt.query, func(t *testing.T) {
			prod, err := rtspHandler("rtsp://" + ln.Addr().String() + "/stream" + tt.query)
			if err != nil {
				t.Fatal(err)
			}
			conn := prod.(*rtsp.Conn)
			defer conn.Close()

			if conn.Backchannel != tt.backchannel || conn.NoPlay != tt.noPlay {
				t.Fatalf("Backchannel = %t, NoPlay = %t, want %t, %t", conn.Backchannel, conn.NoPlay, tt.backchannel, tt.noPlay)
			}
		})
	}
}

func TestRTSPLocation(t *testing.T) {
	oldPort := Port
	Port = "18554"
	t.Cleanup(func() { Port = oldPort })

	for _, tt := range []struct {
		source string
		want   string
	}{
		{"rtsp:camera", "rtsp://127.0.0.1:18554/camera"},
		{"rtsp:test/camera", "rtsp://127.0.0.1:18554/test%2Fcamera"},
		{"rtsp:test%2Fcamera", "rtsp://127.0.0.1:18554/test%252Fcamera"},
		{"rtsp:camera#backchannel=0", "rtsp://127.0.0.1:18554/camera#backchannel=0"},
		{"rtsp://example.com/stream", ""},
		{"rtsp://example.com/stream#backchannel=0", ""},
		{"rtsp:", ""},
	} {
		t.Run(tt.source, func(t *testing.T) {
			got, err := rtspLocation(tt.source)
			if err != nil || got != tt.want {
				t.Fatalf("location = %q, error = %v, want %q", got, err, tt.want)
			}
		})
	}
}
