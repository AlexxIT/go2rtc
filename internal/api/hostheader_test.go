package api

import (
	"bufio"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// What an iPhone sends to a carried-over accessory whose instance name has a
// space: net/http refuses it as is (the control), and serves it through the
// listener wrapper.
func TestHomeKitHostHeader(t *testing.T) {
	const req = "POST /pair-verify HTTP/1.1\r\nHost: Hallway\\0320CCD._hap._tcp.local\r\n" +
		"Content-Length: 2\r\nContent-Type: application/pairing+tlv8\r\n\r\nok"

	status := func(wrap bool) string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		if wrap {
			ln = hostEscapeListener{ln}
		}
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, "Hallway%200CCD._hap._tcp.local", r.Host)
		})}
		go func() { _ = srv.Serve(ln) }()
		defer srv.Close()

		conn, err := net.Dial("tcp", ln.Addr().String())
		require.NoError(t, err)
		defer conn.Close()
		_, err = conn.Write([]byte(req))
		require.NoError(t, err)
		line, err := bufio.NewReader(conn).ReadString('\n')
		require.NoError(t, err)
		return strings.TrimSpace(line)
	}

	require.Contains(t, status(false), "400")
	require.Equal(t, "HTTP/1.1 200 OK", status(true))
}

// Bytes that are not a request line pass untouched.
func TestHostEscapesLeaveFramesAlone(t *testing.T) {
	frame := []byte{0x20, 0x00, 'H', 'o', 's', 't', ':', ' ', '\\', '0', '3', '2'}
	require.Nil(t, rewriteHostEscapes(frame))
}

// Every DNS escape becomes a percent escape of the same byte, so the name can
// be decoded again, and a literal '%' is escaped too.
func TestHostEscapesBecomePercentEscapes(t *testing.T) {
	for in, want := range map[string]string{
		`Hallway\0320CCD._hap._tcp.local`: "Hallway%200CCD._hap._tcp.local",
		`Kid\'s\ Room._hap._tcp.local`:    "Kid%27s%20Room._hap._tcp.local",
		`Living\.Room._hap._tcp.local`:    "Living%2ERoom._hap._tcp.local",
		`Caf\195\169._hap._tcp.local`:     "Caf%C3%A9._hap._tcp.local",
		`100\037\ Fan._hap._tcp.local`:    "100%25%20Fan._hap._tcp.local",
		`50%\ Fan._hap._tcp.local`:        "50%25%20Fan._hap._tcp.local",
		"go2rtc.local:1984":               "go2rtc.local:1984",
	} {
		req := "GET / HTTP/1.1\r\nHost: " + in + "\r\n\r\n"
		out := rewriteHostEscapes([]byte(req))
		if out == nil {
			out = []byte(req)
		}
		require.Equal(t, "GET / HTTP/1.1\r\nHost: "+want+"\r\n\r\n", string(out), in)
	}
}

// A rewrite longer than the caller's buffer is returned over the next reads.
func TestHostEscapesLongerThanBuffer(t *testing.T) {
	const req = "GET / HTTP/1.1\r\nHost: Kid\\'s\\'\\'._hap._tcp.local\r\n\r\n"
	client, server := net.Pipe()
	go func() { _, _ = client.Write([]byte(req)); _ = client.Close() }()

	conn := &hostEscapeConn{Conn: server}
	var got []byte
	p := make([]byte, len(req))
	for {
		n, err := conn.Read(p)
		got = append(got, p[:n]...)
		if err != nil {
			break
		}
	}
	require.Equal(t, "GET / HTTP/1.1\r\nHost: Kid%27s%27%27._hap._tcp.local\r\n\r\n", string(got))
}
