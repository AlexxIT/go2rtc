package api

import (
	"bytes"
	"fmt"
	"net"
)

// A HomeKit controller puts the accessory's DNS-SD instance name in the Host
// header with DNS escapes ("Hallway\0320CCD._hap._tcp.local"), and net/http
// answers a backslash in Host with 400 before any handler runs. So the Host
// line of each plaintext request on the API listener has every DNS escape
// rewritten to a percent escape of the same byte ("Hallway%200CCD"), which the
// handler can decode back to the instance name. A HAP frame after pair-verify
// starts with its little-endian length (at most 1024), so it is never mistaken
// for a request line.

type hostEscapeListener struct{ net.Listener }

func (l hostEscapeListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &hostEscapeConn{Conn: conn}, nil
}

type hostEscapeConn struct {
	net.Conn
	pending []byte // rewritten bytes that did not fit the last Read
}

func (c *hostEscapeConn) Read(p []byte) (int, error) {
	if len(c.pending) > 0 {
		n := copy(p, c.pending)
		c.pending = c.pending[n:]
		return n, nil
	}
	n, err := c.Conn.Read(p)
	if n > 0 {
		if out := rewriteHostEscapes(p[:n]); out != nil {
			n = copy(p, out)
			c.pending = out[n:]
		}
	}
	return n, err
}

// rewriteHostEscapes returns b with the DNS escapes of its Host line rewritten,
// or nil when there is nothing to rewrite.
func rewriteHostEscapes(b []byte) []byte {
	if !bytes.HasPrefix(b, []byte("POST ")) && !bytes.HasPrefix(b, []byte("GET ")) && !bytes.HasPrefix(b, []byte("PUT ")) {
		return nil
	}
	i := bytes.Index(b, []byte("\r\nHost: "))
	if i < 0 {
		return nil
	}
	start := i + len("\r\nHost: ")
	end := bytes.Index(b[start:], []byte("\r\n"))
	if end < 0 || bytes.IndexByte(b[start:start+end], '\\') < 0 {
		return nil
	}
	end += start

	out := make([]byte, 0, len(b)+end-start)
	out = append(out, b[:start]...)
	for host := b[start:end]; len(host) > 0; {
		c := host[0]
		host = host[1:]
		switch {
		case c == '\\' && len(host) >= 3 && isDigit(host[0]) && isDigit(host[1]) && isDigit(host[2]):
			c = (host[0]-'0')*100 + (host[1]-'0')*10 + (host[2] - '0')
			host = host[3:]
		case c == '\\' && len(host) > 0:
			c = host[0]
			host = host[1:]
		case c != '%':
			out = append(out, c)
			continue
		}
		out = fmt.Appendf(out, "%%%02X", c)
	}
	return append(out, b[end:]...)
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }
