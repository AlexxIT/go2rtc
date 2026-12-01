package rtsp

import (
	"fmt"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/stretchr/testify/require"
)

func TestTimeout(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "localhost:0")
	require.Nil(t, err)
	defer ln.Close()

	client := NewClient("rtsp://" + ln.Addr().String() + "/stream")
	client.Backchannel = true

	err = client.Dial()
	require.Nil(t, err)
	defer client.Close()

	peer, err := ln.Accept()
	require.Nil(t, err)
	defer peer.Close()

	err = client.Describe()
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)
}

func TestMissedControl(t *testing.T) {
	ln, err := net.Listen("tcp", "localhost:0")
	require.Nil(t, err)
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		b := make([]byte, 8192)
		for {
			n, err := conn.Read(b)
			if err != nil {
				// the client conn is closed after the test ended (ex. by GC),
				// failing here would panic in a later test
				return
			}

			req := string(b[:n])

			switch req[:4] {
			case "DESC":
				_, _ = conn.Write([]byte(`RTSP/1.0 200 OK
Cseq: 1
Content-Length: 495
Content-Type: application/sdp

v=0
o=- 1 1 IN IP4 0.0.0.0
s=go2rtc/1.2.0
c=IN IP4 0.0.0.0
t=0 0
m=audio 0 RTP/AVP 96
a=rtpmap:96 MPEG4-GENERIC/48000/2
a=fmtp:96 profile-level-id=1;mode=AAC-hbr;sizelength=13;indexlength=3;indexdeltalength=3; config=119056E500
m=audio 0 RTP/AVP 97
a=rtpmap:97 OPUS/48000/2
a=fmtp:97 sprop-stereo=1
m=video 0 RTP/AVP 98
a=rtpmap:98 H264/90000
a=fmtp:98 packetization-mode=1; sprop-parameter-sets=Z2QAKaw0yAeAIn5cBagICAoAAAfQAAE4gdDAAjhAACOEF3lxoYAEcIAARwgu8uFA,aO48MAA=; profile-level-id=640029
`))

			case "SETU":
				_, _ = conn.Write([]byte(`RTSP/1.0 200 OK
Transport: RTP/AVP/TCP;unicast;interleaved=4-5
Cseq: 3
Session: 1

`))

			case "TEAR":
				return // client.Close()

			default:
				t.Fail()
			}
		}
	}()

	client := NewClient("rtsp://" + ln.Addr().String() + "/stream")
	client.Backchannel = true

	err = client.Dial()
	require.Nil(t, err)
	defer client.Close()

	err = client.Describe()
	require.Nil(t, err)
	require.Len(t, client.Medias, 3)

	ch, err := client.SetupMedia(client.Medias[2])
	require.Nil(t, err)
	require.Equal(t, ch, byte(4))
}

func TestSetupMediaUDPTimeoutRetriesAndMixedServerPorts(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	var setups atomic.Int32
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		buf := make([]byte, 8192)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			req := string(buf[:n])
			cseq := "1"
			for _, line := range strings.Split(req, "\r\n") {
				if strings.HasPrefix(strings.ToLower(line), "cseq:") {
					cseq = strings.TrimSpace(line[5:])
					break
				}
			}

			switch {
			case strings.HasPrefix(req, "SETU"):
				count := setups.Add(1)
				if count <= 6 {
					// Simulate 6 i/o timeouts on initial SETUP attempts.
					continue
				}
				if count == 7 {
					// 7th attempt succeeds without server_port (OpenIPC-style).
					_, _ = fmt.Fprintf(conn, "RTSP/1.0 200 OK\r\nCseq: %s\r\nSession: 1\r\nTransport: RTP/AVP/UDP;unicast;client_port=5000-5001\r\n\r\n", cseq)
				} else {
					// Second track succeeds with server_port, triggering hole-punch WriteToUDP.
					_, _ = fmt.Fprintf(conn, "RTSP/1.0 200 OK\r\nCseq: %s\r\nSession: 1\r\nTransport: RTP/AVP/UDP;unicast;client_port=5002-5003;server_port=40000-40001;ssrc=1234\r\n\r\n", cseq)
				}
			case strings.HasPrefix(req, "TEAR"):
				return
			}
		}
	}()

	client := NewClient("rtsp://" + ln.Addr().String() + "/stream")
	client.Transport = "udp"
	client.Timeout = 1
	require.NoError(t, client.Dial())
	defer client.Close()

	video := &core.Media{ID: "trackID=0"}
	audio := &core.Media{ID: "trackID=1"}

	for i := 0; i < 6; i++ {
		_, err = client.SetupMedia(video)
		require.ErrorIs(t, err, os.ErrDeadlineExceeded)
	}
	require.Empty(t, client.udpConn)
	require.Empty(t, client.udpAddr)

	ch0, err := client.SetupMedia(video)
	require.NoError(t, err)
	require.Equal(t, byte(0), ch0)
	require.Len(t, client.udpConn, 2)
	require.Len(t, client.udpAddr, 2)
	require.Nil(t, client.udpAddr[0])

	_, err = client.WriteToUDP([]byte{0x80}, ch0)
	require.Error(t, err)

	ch1, err := client.SetupMedia(audio)
	require.NoError(t, err)
	require.Equal(t, byte(2), ch1)
	require.Len(t, client.udpConn, 4)
	require.Len(t, client.udpAddr, 4)
	require.NotNil(t, client.udpAddr[2])
	require.NotNil(t, client.udpAddr[3])

	_, err = client.WriteToUDP([]byte{0x80}, byte(99))
	require.Error(t, err)
}
