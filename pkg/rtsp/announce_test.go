package rtsp

import (
	"bufio"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/stretchr/testify/require"
)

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
			require.NoError(t, peer.SetDeadline(time.Now().Add(5*time.Second)))

			server := NewServer(conn)
			done := make(chan error, 1)
			go func() { done <- server.Accept() }()

			body := header + tt.medias
			_, err := fmt.Fprintf(peer, "ANNOUNCE rtsp://camera.test/stream RTSP/1.0\r\nCSeq: 1\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
			require.NoError(t, err)

			if tt.wantErr {
				require.ErrorContains(t, <-done, "SDP media has no codecs")
				require.Empty(t, server.Receivers)
				require.Zero(t, server.mode)
				return
			}

			reader := bufio.NewReader(peer)
			res, err := tcp.ReadResponse(reader)
			require.NoError(t, err)
			require.Equal(t, 200, res.StatusCode)

			_, err = fmt.Fprint(peer, "RECORD rtsp://camera.test/stream RTSP/1.0\r\nCSeq: 2\r\n\r\n")
			require.NoError(t, err)
			res, err = tcp.ReadResponse(reader)
			require.NoError(t, err)
			require.Equal(t, 200, res.StatusCode)
			require.NoError(t, <-done)

			require.Equal(t, core.ModePassiveProducer, server.mode)
			require.Len(t, server.Receivers, 2)
			require.Equal(t, core.CodecH264, server.Receivers[0].Codec.Name)
			require.Equal(t, core.CodecPCMA, server.Receivers[1].Codec.Name)
			require.Equal(t, byte(0), server.Receivers[0].ID)
			require.Equal(t, byte(2), server.Receivers[1].ID)
		})
	}
}
