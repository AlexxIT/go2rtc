package xnet

import (
	"bufio"
	"context"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

// maxRedirects limits the number of consecutive redirects,
// matching the default behavior of net/http.
const maxRedirects = 10

// Client sends HTTP/1.1 requests on dedicated connections. The zero value
// uses the default connection and exchange timeouts.
// A negative timeout disables that limit, but does not disable context
// cancellation or deadlines set by the caller.
type Client struct {
	// DialTimeout covers DNS resolution, TCP connect and TLS handshake.
	DialTimeout time.Duration

	// HandshakeTimeout limits network I/O during each HTTP exchange, including
	// draining intermediate responses. Authentication retries and redirects
	// receive a fresh timeout. The final response body is not limited.
	HandshakeTimeout time.Duration
}

// DefaultClient is the client used by Do and Open.
var DefaultClient = &Client{}

// Do sends an HTTP/1.1 request using DefaultClient.
func Do(req *http.Request) (*http.Response, error) {
	return DefaultClient.Do(req)
}

// Open calls DefaultClient.Open.
func Open(req *http.Request) (*http.Response, net.Conn, error) {
	return DefaultClient.Open(req)
}

// Do sends an HTTP/1.1 request on a dedicated connection, reusing it for
// authentication and same-origin redirects when possible.
// Closing the response body closes the connection.
func (c *Client) Do(req *http.Request) (*http.Response, error) {
	res, _, err := c.Open(req)
	return res, err
}

// Open is like Do but also returns the underlying connection, including
// any bytes buffered while reading the response headers.
// Use either the response body or the connection for reading, not both.
func (c *Client) Open(req *http.Request) (*http.Response, net.Conn, error) {
	if req == nil || req.URL == nil {
		return nil, nil, errors.New("http: missing request URL")
	}

	// Redirects and authentication must not modify the caller's request.
	req = req.Clone(req.Context())
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	if req.Method == "" {
		req.Method = http.MethodGet
	}

	var res *http.Response
	var hc *httpConn
	var err error

	// Follow redirects before returning ownership of the final connection.
redirects:
	for i := 0; ; i++ {
		res, hc, err = c.doRequest(req, hc)
		if err != nil {
			return nil, nil, err
		}

		location := res.Header.Get("Location")
		if location == "" {
			break redirects
		}

		method := req.Method
		switch res.StatusCode {
		case 301, 302, 303:
			// Follow net/http behavior: redirect to GET, except for HEAD.
			if method != http.MethodGet && method != http.MethodHead {
				method = http.MethodGet
			}
		case 307, 308:
			// Preserve the original method and body. Do not follow the redirect
			// if the request body cannot be replayed.
			if hasBody(req) && req.GetBody == nil {
				break redirects
			}
		default:
			break redirects
		}

		if i == maxRedirects-1 {
			_ = hc.Close()
			return nil, nil, errors.New("http: too many redirects")
		}

		// Resolve relative redirects against the current request URL.
		u, err := req.URL.Parse(location)
		if err != nil {
			_ = hc.Close()
			return nil, nil, err
		}

		next := req.Clone(req.Context())
		next.URL = u
		next.Method = method
		next.Host = "" // Let Request.Write use the new URL host.

		// Never forward credentials or an insecure TLS policy to a different host.
		if !shouldCopyHeaderOnRedirect(req.URL, u) {
			if u.Scheme == "httpx" {
				u.Scheme = "https"
			}
			next.URL.User = nil
			next.Header.Del("Authorization")
		} else if u.User == nil {
			next.URL.User = req.URL.User
		}

		// A Digest header is tied to the method and request URI.
		if strings.HasPrefix(strings.ToLower(next.Header.Get("Authorization")), "digest ") {
			next.Header.Del("Authorization")
		}

		// Drop the body and its headers for redirects that do not replay it.
		if res.StatusCode != 307 && res.StatusCode != 308 {
			next.Body = nil
			next.GetBody = nil
			next.ContentLength = 0
			next.TransferEncoding = nil
			next.Trailer = nil
			next.Header.Del("Content-Length")
			next.Header.Del("Transfer-Encoding")
			next.Header.Del("Trailer")
			next.Header.Del("Content-Type")
		} else if err = rewindBody(next); err != nil {
			_ = hc.Close()
			return nil, nil, err
		}

		// Credentials may be forwarded to the same host, but a connection
		// can only be reused for the same scheme, host and effective port.
		if sameOrigin(req.URL, u) {
			hc = reuseConn(res, hc)
		} else {
			_ = hc.Close()
			hc = nil
		}

		req = next
	}

	// Keep the exchange deadline active for intermediate responses, but
	// remove it before handing a potentially endless stream to the caller.
	if err = hc.SetDeadline(time.Time{}); err != nil {
		_ = hc.Close()
		return nil, nil, err
	}
	// ReadResponse returns no HTTP body for 101. Expose the buffered
	// connection for bidirectional traffic after the protocol switch.
	if res.StatusCode == http.StatusSwitchingProtocols {
		res.Body = hc
	} else {
		// Preserve HTTP body framing (e.g. chunked encoding) and expose deadlines.
		res.Body = &httpBody{Reader: res.Body, conn: hc}
	}
	return res, hc, nil
}

func (c *Client) doRequest(req *http.Request, hc *httpConn) (*http.Response, *httpConn, error) {
	// Wait for a challenge before adding credentials: some cameras reject
	// preemptive Basic authentication.
	res, hc, err := c.roundTrip(req, hc)
	if err != nil {
		return nil, nil, err
	}

	if res.StatusCode == http.StatusUnauthorized && req.URL.User != nil {
		wire, err := authRequest(req, res)
		if err != nil {
			_ = hc.Close()
			return nil, nil, err
		}

		// A server that sends no challenge may also close the connection
		// without announcing it, so retry on a new one.
		if res.Header.Get("WWW-Authenticate") == "" {
			_ = hc.Close()
			return c.roundTrip(wire, nil)
		}

		// Retry authentication only once, on the same connection if possible.
		return c.roundTrip(wire, reuseConn(res, hc))
	}

	return res, hc, nil
}

// authRequest builds a retry with a fresh body, leaving the original request intact.
func authRequest(req *http.Request, res *http.Response) (*http.Request, error) {
	user := req.URL.User
	wire := req.Clone(req.Context())

	challenge := res.Header.Get("WWW-Authenticate")
	scheme, _, _ := strings.Cut(challenge, " ")

	switch strings.ToLower(scheme) {
	case "basic", "":
		// Some cameras return 401 without a challenge and expect Basic.
		password, _ := user.Password()
		wire.SetBasicAuth(user.Username(), password)

	case "digest":
		header, err := DigestAuth(req.Method, req.URL.RequestURI(), user, challenge)
		if err != nil {
			return nil, err
		}
		wire.Header.Set("Authorization", header)

	default:
		return nil, errors.New("http: unsupported auth: " + challenge)
	}

	if err := rewindBody(wire); err != nil {
		return nil, err
	}

	return wire, nil
}

// maxDrainSize limits the size of an intermediate HTTP response body we drain.
const maxDrainSize = 1 << 20 // 1 MiB

// reuseConn consumes the intermediate body so the next response starts at
// the correct position in the same buffered reader. If reuse is unsafe,
// it closes the connection and returns nil to trigger a new dial.
// The exchange deadline remains active, and draining is bounded to 1 MiB.
func reuseConn(res *http.Response, c *httpConn) *httpConn {
	if !res.Close && !res.Request.Close &&
		!hasConnectionClose(res.Request.Header) && res.ContentLength <= maxDrainSize {
		// Read one byte beyond the limit to distinguish EOF from a larger body.
		if _, err := io.CopyN(io.Discard, res.Body, maxDrainSize+1); err == io.EOF {
			if res.Body.Close() == nil {
				return c
			}
		}
	}

	// Do not close an unread HTTP body: its Close may drain the remaining data.
	_ = c.Close()
	return nil
}

// hasConnectionClose also detects explicit Connection: close headers when
// Request.Close is not set.
func hasConnectionClose(header http.Header) bool {
	for _, value := range header.Values("Connection") {
		for _, token := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "close") {
				return true
			}
		}
	}
	return false
}

// sameOrigin compares effective ports, including implicit default ports.
func sameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && shouldCopyHeaderOnRedirect(a, b) && defaultPort(a) == defaultPort(b)
}

// maxHeaderSize limits the total size of HTTP response headers.
const maxHeaderSize = 1 << 20 // 1 MiB

func (c *Client) dialHTTP(req *http.Request) (*httpConn, error) {
	switch req.URL.Scheme {
	case "http", "https", "httpx":
	default:
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, errors.New("http: unsupported scheme: " + req.URL.Scheme)
	}

	conn, err := DialContext(req.Context(), req.URL, resolveTimeout(c.DialTimeout))
	if err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}

	// Limit response headers, but not the media stream that follows them.
	limit := &io.LimitedReader{R: conn, N: maxHeaderSize}
	hc := &httpConn{Conn: &Conn{Conn: conn, Reader: bufio.NewReader(limit)}, limit: limit}
	// Cancellation must interrupt both the HTTP exchange and subsequent streaming.
	hc.stop = context.AfterFunc(req.Context(), func() { _ = conn.Close() })

	return hc, nil
}

// roundTrip sends one request using an existing connection or dials a new one.
// The response body remains unwrapped so intermediate responses can be drained.
func (c *Client) roundTrip(req *http.Request, hc *httpConn) (*http.Response, *httpConn, error) {
	var err error
	if hc == nil {
		if hc, err = c.dialHTTP(req); err != nil {
			return nil, nil, err
		}
	}

	// Restore the header limit for each exchange without resetting the reader.
	hc.limit.N = maxHeaderSize
	conn := hc.Conn.Conn

	// Set a new deadline for each exchange, including on a reused connection.
	// A zero deadline clears the limit when the timeout is disabled.
	var deadline time.Time
	if timeout := resolveTimeout(c.HandshakeTimeout); timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	if err = conn.SetDeadline(deadline); err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		_ = hc.Close()
		return nil, nil, err
	}

	if err = writeRequest(conn, req); err != nil {
		_ = hc.Close()
		if ctxErr := req.Context().Err(); ctxErr != nil {
			err = ctxErr
		}
		return nil, nil, err
	}

	for {
		res, err := http.ReadResponse(hc.Reader, req)
		if err != nil {
			_ = hc.Close()
			if ctxErr := req.Context().Err(); ctxErr != nil {
				err = ctxErr
			}
			return nil, nil, err
		}

		// Skip informational responses, except a protocol upgrade.
		if res.StatusCode >= 100 && res.StatusCode < 200 && res.StatusCode != 101 {
			continue
		}

		// Effectively disable the limit for the body, preserving buffered bytes.
		hc.limit.N = math.MaxInt64
		return res, hc, nil
	}
}

// resolveTimeout keeps finite defaults for the zero-value Client while
// allowing callers to explicitly disable a timeout with a negative value.
func resolveTimeout(timeout time.Duration) time.Duration {
	if timeout == 0 {
		return core.ConnDialTimeout
	}
	return max(timeout, 0)
}

// writeRequest closes a blocked request body on context cancellation.
// Closing the socket alone cannot interrupt a read from an io.PipeReader.
func writeRequest(conn net.Conn, req *http.Request) error {
	if !hasBody(req) || req.Context().Done() == nil {
		return req.Write(conn)
	}

	// Request.Write also closes the body, so both paths must share one Close.
	body := &requestBody{Reader: req.Body, close: sync.OnceValue(req.Body.Close)}
	wire := req.WithContext(req.Context())
	wire.Body = body

	stop := context.AfterFunc(req.Context(), func() { _ = body.Close() })
	defer stop()

	return wire.Write(conn)
}

type requestBody struct {
	io.Reader
	close func() error
}

func (b *requestBody) Close() error {
	return b.close()
}

// shouldCopyHeaderOnRedirect allows credentials on the same hostname,
// regardless of scheme or port, but not on subdomains.
func shouldCopyHeaderOnRedirect(a, b *url.URL) bool {
	return strings.EqualFold(a.Hostname(), b.Hostname())
}

func hasBody(req *http.Request) bool {
	return req.Body != nil && req.Body != http.NoBody
}

// rewindBody obtains a fresh body because Request.Write consumes and closes
// the previous one.
func rewindBody(req *http.Request) error {
	if !hasBody(req) {
		return nil
	}
	if req.GetBody == nil {
		return errors.New("http: request body cannot be replayed")
	}

	body, err := req.GetBody()
	if err == nil {
		req.Body = body
	}
	return err
}

// httpConn associates the lifetime of a dedicated connection with its request.
type httpConn struct {
	*Conn
	limit *io.LimitedReader
	stop  func() bool
}

func (c *httpConn) Close() error {
	// Unregister the cancellation callback when the connection is no longer needed.
	c.stop()
	return c.Conn.Close()
}

// httpBody preserves HTTP framing while exposing connection deadlines.
type httpBody struct {
	io.Reader
	conn *httpConn
}

func (b *httpBody) SetDeadline(t time.Time) error {
	return b.conn.SetDeadline(t)
}

func (b *httpBody) SetReadDeadline(t time.Time) error {
	return b.conn.SetReadDeadline(t)
}

func (b *httpBody) Close() error {
	// Do not drain a potentially endless HTTP stream.
	return b.conn.Close()
}
