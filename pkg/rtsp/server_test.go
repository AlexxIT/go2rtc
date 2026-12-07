package rtsp

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/pion/rtp"
	"github.com/stretchr/testify/require"
)

func TestServerReusesSessionForTracks(t *testing.T) {
	peer, conn := net.Pipe()
	defer peer.Close()
	defer conn.Close()
	require.NoError(t, peer.SetDeadline(time.Now().Add(5*time.Second)))
	server := NewServer(conn)
	server.mode = core.ModePassiveConsumer
	codecs := []*core.Codec{
		{Name: core.CodecH264, ClockRate: 90000, PayloadType: 96},
		{Name: core.CodecPCMA, ClockRate: 8000, PayloadType: 8},
	}
	for _, codec := range codecs {
		media := &core.Media{Kind: core.GetKind(codec.Name), Direction: core.DirectionRecvonly, Codecs: []*core.Codec{codec}}
		track := core.NewReceiver(media, codec)
		require.NoError(t, server.AddTrack(media, codec, track))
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
		require.NoError(t, err)
		response, err := tcp.ReadResponse(reader)
		require.NoError(t, err)
		require.Equal(t, 200, response.StatusCode)
		current, _, _ := strings.Cut(response.Header.Get("Session"), ";")
		require.NotEmpty(t, current)
		if i == 0 {
			session = current
		} else {
			require.Equal(t, session, current)
		}
		require.Equal(t, fmt.Sprintf("RTP/AVP/TCP;unicast;interleaved=%d-%d", 2*i, 2*i+1), response.Header.Get("Transport"))
	}
	_, err := fmt.Fprintf(peer, "PLAY rtsp://camera.test/stream RTSP/1.0\r\nCSeq: 3\r\nSession: %s\r\n\r\n", session)
	require.NoError(t, err)
	response, err := tcp.ReadResponse(reader)
	require.NoError(t, err)
	require.Equal(t, 200, response.StatusCode)
	require.NoError(t, <-done)
	for i, sender := range server.Senders {
		sent := make(chan struct{})
		go func() {
			sender.Handler(&rtp.Packet{Header: rtp.Header{Version: 2, Marker: true, SequenceNumber: 1}, Payload: []byte{1, 2, 3}})
			close(sent)
		}()
		header := make([]byte, 4)
		_, err = io.ReadFull(reader, header)
		require.NoError(t, err)
		require.Equal(t, byte('$'), header[0])
		require.Equal(t, byte(2*i), header[1])
		payload := make([]byte, int(header[2])<<8|int(header[3]))
		_, err = io.ReadFull(reader, payload)
		require.NoError(t, err)
		packet := new(rtp.Packet)
		require.NoError(t, packet.Unmarshal(payload))
		require.Equal(t, []byte{1, 2, 3}, packet.Payload)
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
