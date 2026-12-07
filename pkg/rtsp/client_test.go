package rtsp

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/AlexxIT/go2rtc/pkg/xnet/websocket"
	"github.com/stretchr/testify/require"
)

func TestDialInsecureTLS(t *testing.T) {
	s := httptest.NewTLSServer(nil)
	defer s.Close()

	uri := strings.Replace(s.URL, "https://", "rtspx://", 1) + "/stream"
	client := NewClient(uri)
	require.NoError(t, client.Dial())
	defer client.Close()

	require.Equal(t, strings.Replace(uri, "rtspx://", "rtsps://", 1), client.URL.String())
	require.Equal(t, uri, client.uri)
}

func TestTimeout(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		conn, peer := net.Pipe()
		defer conn.Close()
		defer peer.Close()

		started := time.Now()
		_, err := readResponse(conn, bufio.NewReader(conn))
		require.ErrorIs(t, err, os.ErrDeadlineExceeded)
		require.Equal(t, core.ConnDeadline, time.Since(started))
	})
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

const redirectSDP = "v=0\r\n" +
	"o=- 1 1 IN IP4 0.0.0.0\r\n" +
	"s=-\r\n" +
	"t=0 0\r\n" +
	"m=video 0 RTP/AVP 96\r\n" +
	"a=rtpmap:96 H264/90000\r\n"

// redirectServer answers every request with the response from reply and
// counts accepted connections.
func redirectServer(t *testing.T, reply func(addr, cseq string) string) (addr string, conns *atomic.Int32) {
	t.Helper()

	ln, err := net.Listen("tcp", "localhost:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	addr = ln.Addr().String()
	conns = new(atomic.Int32)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conns.Add(1)
			go func() {
				defer conn.Close()
				r := bufio.NewReader(conn)
				for {
					req, err := tcp.ReadRequest(r)
					if err != nil {
						return
					}
					res := reply(addr, req.Header.Get("CSeq"))
					if _, err = conn.Write([]byte(res)); err != nil {
						return
					}
				}
			}()
		}
	}()

	return
}

func TestRedirectLoop(t *testing.T) {
	addr, conns := redirectServer(t, func(addr, cseq string) string {
		return "RTSP/1.0 302 Found\r\nCSeq: " + cseq + "\r\nLocation: rtsp://" + addr + "/stream\r\n\r\n"
	})

	client := NewClient("rtsp://" + addr + "/stream")
	require.NoError(t, client.Dial())

	ch := make(chan error, 1)
	go func() { ch <- client.Describe() }()

	select {
	case err := <-ch:
		require.ErrorContains(t, err, "too many redirects")
	case <-time.After(5 * time.Second):
		t.Fatal("redirect loop is not limited")
	}

	// the first connection plus maxRedirects followed redirects
	require.Equal(t, int32(maxRedirects+1), conns.Load())
}

func TestRedirectOnce(t *testing.T) {
	target, _ := redirectServer(t, func(_, cseq string) string {
		return "RTSP/1.0 200 OK\r\nCSeq: " + cseq + "\r\nContent-Type: application/sdp\r\nContent-Length: " +
			strconv.Itoa(len(redirectSDP)) + "\r\n\r\n" + redirectSDP
	})
	source, _ := redirectServer(t, func(_, cseq string) string {
		return "RTSP/1.0 302 Found\r\nCSeq: " + cseq + "\r\nLocation: rtsp://" + target + "/other\r\n\r\n"
	})

	client := NewClient("rtsp://" + source + "/stream")
	require.NoError(t, client.Dial())
	require.NoError(t, client.Describe())
	require.Len(t, client.Medias, 1)
	require.Equal(t, target, client.URL.Host)
}

func TestRedirectOrigin(t *testing.T) {
	for _, tt := range []struct {
		origin   string
		location string
		want     bool
	}{
		// Same server.
		{"rtsp://127.0.0.1:0", "rtsp://127.0.0.1:0", true},

		// Different host or port.
		{"rtsp://127.0.0.2:0", "rtsp://127.0.0.1:0", false},
		{"rtsp://127.0.0.1:554", "rtsp://127.0.0.1:0", false},

		// TLS upgrade.
		{"rtsp://127.0.0.1:0", "rtsps://127.0.0.1:0", true},
		{"rtsp://127.0.0.1:0", "rtspx://127.0.0.1:0", true},

		// TLS downgrade.
		{"rtsps://127.0.0.1:0", "rtsp://127.0.0.1:0", false},
		{"rtspx://127.0.0.1:0", "rtsp://127.0.0.1:0", false},

		// Same TLS scheme.
		{"rtsps://127.0.0.1:0", "rtsps://127.0.0.1:0", true},
		{"rtspx://127.0.0.1:0", "rtspx://127.0.0.1:0", true},

		// Different TLS verification modes.
		{"rtsps://127.0.0.1:0", "rtspx://127.0.0.1:0", false},
		{"rtspx://127.0.0.1:0", "rtsps://127.0.0.1:0", false},
	} {
		t.Run(tt.origin+" -> "+tt.location, func(t *testing.T) {
			origin, err := url.Parse(tt.origin + "/stream")
			require.NoError(t, err)
			origin.User = url.UserPassword("user", "pass")

			client := NewClient(origin.String())
			client.auth = tcp.NewAuth(origin.User)

			origin.User = nil
			client.URL = origin

			conn, server := net.Pipe()
			defer conn.Close()
			defer server.Close()

			client.conn = conn
			client.reader = bufio.NewReader(conn)

			go func() {
				defer server.Close()

				if _, err := tcp.ReadRequest(bufio.NewReader(server)); err != nil {
					return
				}

				_, _ = fmt.Fprintf(server,
					"RTSP/1.0 302 Found\r\nLocation: %s/other\r\n\r\n",
					tt.location,
				)
			}()

			// Port zero is intentionally unreachable. Credentials are
			// already updated in client.uri before dialing the new server.
			require.Error(t, client.Options())

			u, err := url.Parse(client.uri)
			require.NoError(t, err)
			require.Equal(t, tt.want, u.User != nil)

			if tt.want {
				require.Equal(t, "user:pass", u.User.String())
			}
		})
	}
}

func TestRTSPRedirectDropsCredentials(t *testing.T) {
	listen := func() *net.TCPListener {
		ln, err := net.ListenTCP("tcp4", &net.TCPAddr{
			IP: net.IPv4(127, 0, 0, 1),
		})
		require.NoError(t, err)

		t.Cleanup(func() { _ = ln.Close() })
		require.NoError(t, ln.SetDeadline(time.Now().Add(5*time.Second)))

		return ln
	}

	first, second := listen(), listen()
	location := "rtsp://" + second.Addr().String() + "/stream"

	serve := func(ln *net.TCPListener, fn func(net.Conn) error) <-chan error {
		done := make(chan error, 1)

		go func() {
			conn, err := ln.Accept()
			if err == nil {
				defer conn.Close()

				err = conn.SetDeadline(time.Now().Add(5 * time.Second))
				if err == nil {
					err = fn(conn)
				}
			}

			done <- err
		}()

		return done
	}

	a := serve(first, func(conn net.Conn) error {
		r := bufio.NewReader(conn)

		if _, err := tcp.ReadRequest(r); err != nil {
			return err
		}

		res := &tcp.Response{
			Proto:  ProtoRTSP,
			Status: "401 Unauthorized",
			Header: map[string][]string{
				"Www-Authenticate": {`Basic realm="camera"`},
			},
		}
		if err := res.Write(conn); err != nil {
			return err
		}

		req, err := tcp.ReadRequest(r)
		if err != nil {
			return err
		}
		if req.Header.Get("Authorization") == "" {
			return fmt.Errorf("expected authentication at original origin")
		}

		// Location is not emitted by tcp.Response.Write.
		_, err = fmt.Fprintf(conn,
			"RTSP/1.0 302 Found\r\nLocation: %s\r\n\r\n",
			location,
		)
		return err
	})

	b := serve(second, func(conn net.Conn) error {
		req, err := tcp.ReadRequest(bufio.NewReader(conn))
		if err != nil {
			return err
		}
		if req.Header.Get("Authorization") != "" {
			return fmt.Errorf("authorization forwarded to another origin")
		}

		res := &tcp.Response{
			Proto:  ProtoRTSP,
			Status: "200 OK",
		}
		return res.Write(conn)
	})

	c := NewClient("rtsp://user:pass@" + first.Addr().String() + "/stream")
	require.NoError(t, c.Dial())
	defer func() { _ = c.conn.Close() }()

	require.NoError(t, c.Options())
	require.Equal(t, tcp.AuthNone, c.auth.Method)

	require.NoError(t, <-a)
	require.NoError(t, <-b)
}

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

func (c *udpSetupTestConn) Write(b []byte) (int, error) { return len(b), nil }

func (c *udpSetupTestConn) SetReadDeadline(time.Time) error { return nil }

func (c *udpSetupTestConn) SetWriteDeadline(time.Time) error { return nil }

func (c *udpSetupTestConn) Close() error { return nil }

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

func TestWebSocketTransport(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Sec-WebSocket-Protocol") != "binary" {
			http.Error(w, "expected binary subprotocol", http.StatusBadRequest)
			return
		}

		ws, err := websocket.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		_ = ws.SetDeadline(time.Now().Add(5 * time.Second))

		req, err := tcp.ReadRequest(bufio.NewReader(ws.BinaryStream()))
		if err != nil {
			t.Error(err)
			return
		}
		if req.Method != MethodOptions {
			t.Errorf("unexpected RTSP method: %s", req.Method)
			return
		}

		// RTSP message boundaries need not match WebSocket message boundaries.
		for _, part := range []string{
			"RTSP/1.0 200 OK\r\nCSeq: ",
			req.Header.Get("CSeq") + "\r\n\r\n",
		} {
			if err = ws.WriteMessage(websocket.BinaryMessage, []byte(part)); err != nil {
				t.Error(err)
				return
			}
		}
	}))
	defer server.Close()

	client := NewClient("rtsp://" + strings.TrimPrefix(server.URL, "http://") + "/stream")
	client.Transport = "ws://" + strings.TrimPrefix(server.URL, "http://")
	require.NoError(t, client.Dial())
	defer client.Close()

	require.Equal(t, "ws", client.Protocol)
	require.NoError(t, client.Options())
}
