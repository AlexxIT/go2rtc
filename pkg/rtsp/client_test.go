package rtsp

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/AlexxIT/go2rtc/pkg/xnet/websocket"
)

func TestDialInsecureTLS(t *testing.T) {
	s := httptest.NewTLSServer(nil)
	defer s.Close()

	uri := strings.Replace(s.URL, "https://", "rtspx://", 1) + "/stream"
	client := NewClient(uri)
	if err := client.Dial(); err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	if want, got := strings.Replace(uri, "rtspx://", "rtsps://", 1), client.URL.String(); got != want {
		t.Fatalf("client.URL.String() = %q, want %q", got, want)
	}
	if want, got := uri, client.uri; got != want {
		t.Fatalf("client.uri = %q, want %q", got, want)
	}
}

func TestTimeout(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		conn, peer := net.Pipe()
		defer conn.Close()
		defer peer.Close()

		started := time.Now()
		_, err := readResponse(conn, bufio.NewReader(conn))
		if err, want := err, os.ErrDeadlineExceeded; !errors.Is(err, want) {
			t.Fatalf("error = %v, want %v", err, want)
		}
		if got := time.Since(started); got != core.ConnDeadline {
			t.Fatalf("time.Since(started) = %v, want %v", got, core.ConnDeadline)
		}
	})
}

func TestMissedControl(t *testing.T) {
	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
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
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	err = client.Describe()
	if err != nil {
		t.Fatal(err)
	}
	if got := len(client.Medias); got != 3 {
		t.Fatalf("len(client.Medias) = %v, want %v", got, 3)
	}

	ch, err := client.SetupMedia(client.Medias[2])
	if err != nil {
		t.Fatal(err)
	}
	if want := ch; byte(4) != want {
		t.Fatalf("byte(4) = %v, want %v", byte(4), want)
	}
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
	if err != nil {
		t.Fatal(err)
	}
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
	if err := client.Dial(); err != nil {
		t.Fatal(err)
	}

	ch := make(chan error, 1)
	go func() { ch <- client.Describe() }()

	select {
	case err := <-ch:
		if err, want := err, "too many redirects"; err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %v, want %v", err, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("redirect loop is not limited")
	}

	// the first connection plus maxRedirects followed redirects
	if got := conns.Load(); got != int32(maxRedirects+1) {
		t.Fatalf("conns.Load() = %v, want %v", got, int32(maxRedirects+1))
	}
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
	if err := client.Dial(); err != nil {
		t.Fatal(err)
	}
	if err := client.Describe(); err != nil {
		t.Fatal(err)
	}
	if got := len(client.Medias); got != 1 {
		t.Fatalf("len(client.Medias) = %v, want %v", got, 1)
	}
	if want, got := target, client.URL.Host; got != want {
		t.Fatalf("client.URL.Host = %q, want %q", got, want)
	}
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
			if err != nil {
				t.Fatal(err)
			}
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
			if (client.Options()) == nil {
				t.Fatalf("expected an error from client.Options()")
			}

			u, err := url.Parse(client.uri)
			if err != nil {
				t.Fatal(err)
			}
			if want, got := tt.want, u.User != nil; got != want {
				t.Fatalf("u.User != nil = %v, want %v", got, want)
			}

			if tt.want {
				if got := u.User.String(); got != "user:pass" {
					t.Fatalf("u.User.String() = %q, want %q", got, "user:pass")
				}
			}
		})
	}
}

func TestVerifiedRTSPSRedirect(t *testing.T) {
	for _, target := range []string{"rtsp://cam", "rtspx://cam", "rtsps://other", "rtsps://user@cam:322"} {
		client := NewClient("rtsps://cam/live")
		client.TLSConfig = &tls.Config{}
		client.URL, _ = url.Parse(client.uri)
		conn, server := net.Pipe()
		client.conn = conn
		client.reader = bufio.NewReader(conn)
		go func() {
			defer server.Close()
			if _, err := tcp.ReadRequest(bufio.NewReader(server)); err == nil {
				_, _ = fmt.Fprintf(server, "RTSP/1.0 302 Found\r\nLocation: %s/other\r\n\r\n", target)
			}
		}()
		err := client.Options()
		_ = conn.Close()
		if err == nil || !strings.Contains(err.Error(), "cross-origin") {
			t.Fatalf("redirect to %s: %v", target, err)
		}
	}
}

func TestRTSPRedirectDropsCredentials(t *testing.T) {
	listen := func() *net.TCPListener {
		ln, err := net.ListenTCP("tcp4", &net.TCPAddr{
			IP: net.IPv4(127, 0, 0, 1),
		})
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = ln.Close() })
		if err := ln.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}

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
	if err := c.Dial(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.conn.Close() }()

	if err := c.Options(); err != nil {
		t.Fatal(err)
	}
	if got := c.auth.Method; got != tcp.AuthNone {
		t.Fatalf("c.auth.Method = %v, want %v", got, tcp.AuthNone)
	}

	if err := <-a; err != nil {
		t.Fatal(err)
	}
	if err := <-b; err != nil {
		t.Fatal(err)
	}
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
		if err := client.Close(); err != nil {
			t.Fatal(err)
		}

		addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9}
		for _, conn := range conns {
			_, err := conn.WriteToUDP([]byte{1}, addr)
			if err, want := err, net.ErrClosed; !errors.Is(err, want) {
				t.Fatalf("error = %v, want %v", err, want)
			}
		}
	})

	video := &core.Media{ID: "trackID=0"}
	audio := &core.Media{ID: "trackID=1"}

	for range 2 {
		_, err := client.SetupMedia(video)
		if err, want := err, os.ErrDeadlineExceeded; !errors.Is(err, want) {
			t.Fatalf("error = %v, want %v", err, want)
		}
		if got := len(client.udpConn); got != 0 {
			t.Fatalf("len(client.udpConn) = %v, want %v", got, 0)
		}
		if got := len(client.udpAddr); got != 0 {
			t.Fatalf("len(client.udpAddr) = %v, want %v", got, 0)
		}
	}

	wire.response.Reset("RTSP/1.0 200 OK\r\nSession: 1\r\nTransport: RTP/AVP/UDP;unicast;client_port=5000-5001\r\n\r\n")
	ch, err := client.SetupMedia(video)
	if err != nil {
		t.Fatal(err)
	}
	if got := ch; got != byte(0) {
		t.Fatalf("ch = %v, want %v", got, byte(0))
	}
	if got := len(client.udpConn); got != 2 {
		t.Fatalf("len(client.udpConn) = %v, want %v", got, 2)
	}
	if want, got := []*net.UDPAddr{nil, nil}, client.udpAddr; !reflect.DeepEqual(got, want) {
		t.Fatalf("client.udpAddr = %v, want %v", got, want)
	}

	_, err = client.WriteToUDP([]byte{1}, ch)
	if err == nil {
		t.Fatal("WriteToUDP succeeded without a destination")
	}
	client.Keyframe = KeyframePLI
	client.keyframeSSRC.Store(1)
	if err := client.requestKeyframeRTCP(); err != nil {
		t.Fatal(err)
	}

	// The next track must retain its own RTP and RTCP addresses.
	rtp, rtcp, err := ListenUDPPair()
	if err != nil {
		t.Fatal(err)
	}
	defer rtp.Close()
	defer rtcp.Close()

	port1 := rtp.LocalAddr().(*net.UDPAddr).Port
	port2 := rtcp.LocalAddr().(*net.UDPAddr).Port

	wire.response.Reset(fmt.Sprintf("RTSP/1.0 200 OK\r\nSession: 1\r\nTransport: RTP/AVP/UDP;unicast;server_port=%d-%d;ssrc=1234\r\n\r\n", port1, port2))
	ch, err = client.SetupMedia(audio)
	if err != nil {
		t.Fatal(err)
	}
	if got := ch; got != byte(2) {
		t.Fatalf("ch = %v, want %v", got, byte(2))
	}
	if got := len(client.udpConn); got != 4 {
		t.Fatalf("len(client.udpConn) = %v, want %v", got, 4)
	}
	if got := len(client.udpAddr); got != 4 {
		t.Fatalf("len(client.udpAddr) = %v, want %v", got, 4)
	}
	if want, got := port1, client.udpAddr[2].Port; got != want {
		t.Fatalf("client.udpAddr[2].Port = %v, want %v", got, want)
	}
	if want, got := port2, client.udpAddr[3].Port; got != want {
		t.Fatalf("client.udpAddr[3].Port = %v, want %v", got, want)
	}

	for i, peer := range []*net.UDPConn{rtp, rtcp} {
		if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, 16)

		n, addr, err := peer.ReadFromUDP(b)
		if err != nil {
			t.Fatal(err)
		}
		if got := n; got != 4 {
			t.Fatalf("n = %v, want %v", got, 4)
		} // NAT hole punch
		if want, got := client.udpConn[int(ch)+i].LocalAddr().(*net.UDPAddr).Port, addr.Port; got != want {
			t.Fatalf("addr.Port = %v, want %v", got, want)
		}

		payload := []byte{byte(i), 0x42}
		_, err = client.WriteToUDP(payload, ch+byte(i))
		if err != nil {
			t.Fatal(err)
		}

		n, _, err = peer.ReadFromUDP(b)
		if err != nil {
			t.Fatal(err)
		}
		if want, got := payload, b[:n]; !((got == nil) == (want == nil) && bytes.Equal(got, want)) {
			t.Fatalf("b[:n] = %x, want %x", got, want)
		}
	}

	_, err = client.WriteToUDP([]byte{1}, 99)
	if err == nil {
		t.Fatal("WriteToUDP accepted an invalid channel")
	}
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
	if err := client.Dial(); err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	if got := client.Protocol; got != "ws" {
		t.Fatalf("client.Protocol = %q, want %q", got, "ws")
	}
	if err := client.Options(); err != nil {
		t.Fatal(err)
	}
}
