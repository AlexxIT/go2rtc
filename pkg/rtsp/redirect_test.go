package rtsp

import (
	"bufio"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/stretchr/testify/require"
)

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
