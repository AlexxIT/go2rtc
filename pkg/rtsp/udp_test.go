package rtsp

import (
	"bufio"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/stretchr/testify/require"
)

// udpSetupTestConn simulates RTSP replies and read timeouts without waiting.
type udpSetupTestConn struct {
	net.Conn
	response strings.Reader
}

func (c *udpSetupTestConn) Read(b []byte) (int, error) {
	if c.response.Len() == 0 {
		return 0, os.ErrDeadlineExceeded
	}
	return c.response.Read(b)
}

func (c *udpSetupTestConn) Write(b []byte) (int, error)      { return len(b), nil }
func (c *udpSetupTestConn) SetReadDeadline(time.Time) error  { return nil }
func (c *udpSetupTestConn) SetWriteDeadline(time.Time) error { return nil }
func (c *udpSetupTestConn) Close() error                     { return nil }

func (c *udpSetupTestConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 554}
}

func TestSetupMediaUDP(t *testing.T) {
	wire := &udpSetupTestConn{}
	client := NewClient("rtsp://127.0.0.1/stream")
	client.Transport = "udp"
	client.URL, _ = url.Parse(client.uri)
	client.auth = tcp.NewAuth(nil)
	client.conn = wire
	client.reader = bufio.NewReader(wire)

	t.Cleanup(func() {
		conns := client.udpConn
		require.NoError(t, client.Close())

		addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9}
		for _, conn := range conns {
			_, err := conn.WriteToUDP([]byte{1}, addr)
			require.ErrorIs(t, err, net.ErrClosed)
		}
	})

	video := &core.Media{ID: "trackID=0"}
	audio := &core.Media{ID: "trackID=1"}

	for range 2 {
		_, err := client.SetupMedia(video)
		require.ErrorIs(t, err, os.ErrDeadlineExceeded)
		require.Empty(t, client.udpConn)
		require.Empty(t, client.udpAddr)
	}

	wire.response.Reset("RTSP/1.0 200 OK\r\nSession: 1\r\nTransport: RTP/AVP/UDP;unicast;client_port=5000-5001\r\n\r\n")
	ch, err := client.SetupMedia(video)
	require.NoError(t, err)
	require.Equal(t, byte(0), ch)
	require.Len(t, client.udpConn, 2)
	require.Equal(t, []*net.UDPAddr{nil, nil}, client.udpAddr)

	_, err = client.WriteToUDP([]byte{1}, ch)
	require.Error(t, err)
	client.Keyframe = KeyframePLI
	client.keyframeSSRC.Store(1)
	require.NoError(t, client.requestKeyframeRTCP())

	// The next track must retain its own RTP and RTCP addresses.
	rtp, rtcp, err := ListenUDPPair()
	require.NoError(t, err)
	defer rtp.Close()
	defer rtcp.Close()

	port1 := rtp.LocalAddr().(*net.UDPAddr).Port
	port2 := rtcp.LocalAddr().(*net.UDPAddr).Port

	wire.response.Reset(fmt.Sprintf("RTSP/1.0 200 OK\r\nSession: 1\r\nTransport: RTP/AVP/UDP;unicast;server_port=%d-%d;ssrc=1234\r\n\r\n", port1, port2))
	ch, err = client.SetupMedia(audio)
	require.NoError(t, err)
	require.Equal(t, byte(2), ch)
	require.Len(t, client.udpConn, 4)
	require.Len(t, client.udpAddr, 4)
	require.Equal(t, port1, client.udpAddr[2].Port)
	require.Equal(t, port2, client.udpAddr[3].Port)

	for i, peer := range []*net.UDPConn{rtp, rtcp} {
		require.NoError(t, peer.SetReadDeadline(time.Now().Add(time.Second)))
		b := make([]byte, 16)

		n, addr, err := peer.ReadFromUDP(b)
		require.NoError(t, err)
		require.Equal(t, 4, n) // NAT hole punch
		require.Equal(t, client.udpConn[int(ch)+i].LocalAddr().(*net.UDPAddr).Port, addr.Port)

		payload := []byte{byte(i), 0x42}
		_, err = client.WriteToUDP(payload, ch+byte(i))
		require.NoError(t, err)

		n, _, err = peer.ReadFromUDP(b)
		require.NoError(t, err)
		require.Equal(t, payload, b[:n])
	}

	_, err = client.WriteToUDP([]byte{1}, 99)
	require.Error(t, err)
}
