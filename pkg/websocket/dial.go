package websocket

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/tcp"
	xproxy "golang.org/x/net/proxy"
)

const handshakeTimeout = 45 * time.Second

func newHandshakeKey() string {
	var key [16]byte
	rand.Read(key[:])

	return base64.StdEncoding.EncodeToString(key[:])
}

func setUpgradeHeaders(req *http.Request, key, protocol string) {
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", key)

	if protocol != "" {
		req.Header.Set("Sec-WebSocket-Protocol", protocol)
	}
}

func validateHandshake(res *http.Response, key string, offered []string) error {
	if res.StatusCode != http.StatusSwitchingProtocols {
		return fmt.Errorf("websocket: unexpected status %s", res.Status)
	}

	if res.ProtoMajor != 1 || res.ProtoMinor < 1 {
		return errors.New("websocket: expected an HTTP/1.1 upgrade response")
	}

	if !hasToken(res.Header, "Connection", "upgrade") ||
		!hasToken(res.Header, "Upgrade", "websocket") ||
		res.Header.Get("Sec-WebSocket-Accept") != acceptKey(key) {
		return errors.New("websocket: invalid upgrade response")
	}

	if len(res.Header.Values("Sec-WebSocket-Extensions")) != 0 {
		return errors.New("websocket: unsupported extension")
	}

	protocols := res.Header.Values("Sec-WebSocket-Protocol")
	if len(protocols) > 1 {
		return errors.New("websocket: invalid subprotocol response")
	}

	// RFC 6455 §4.2.2 allows the server to select no subprotocol.
	if len(protocols) == 0 {
		return nil
	}

	selected := strings.TrimSpace(protocols[0])
	if selected == "" || strings.Contains(selected, ",") || !slices.Contains(offered, selected) {
		return errors.New("websocket: invalid subprotocol selection")
	}

	return nil
}

func offeredProtocols(header http.Header) []string {
	var offered []string
	for _, value := range header.Values("Sec-WebSocket-Protocol") {
		for protocol := range strings.SplitSeq(value, ",") {
			protocol = strings.TrimSpace(protocol)
			if protocol != "" {
				offered = append(offered, protocol)
			}
		}
	}

	return offered
}

// Dial establishes an HTTP/1.1 WebSocket message connection.
func Dial(rawURL string, header http.Header) (*Conn, error) {
	return dial(rawURL, header, "", false)
}

func dial(rawURL string, header http.Header, protocol string, stream bool) (*Conn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}

	switch u.Scheme {
	case "ws":
		u.Scheme = "http"
	case "wss":
		u.Scheme = "https"
	case "wsx", "httpx":
		if !stream {
			return nil, fmt.Errorf("websocket: unsupported scheme %q", u.Scheme)
		}
		u.Scheme = "https"
	case "http", "https":
		if !stream {
			return nil, fmt.Errorf("websocket: unsupported scheme %q", u.Scheme)
		}
	default:
		return nil, fmt.Errorf("websocket: unsupported scheme %q", u.Scheme)
	}

	if u.Host == "" {
		return nil, errors.New("websocket: missing host")
	}

	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}

	for name, values := range header {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}

	key := newHandshakeKey()
	setUpgradeHeaders(req, key, protocol)

	if u.User != nil && req.Header.Get("Authorization") == "" && !strings.HasPrefix(u.Path, "/ISAPI/") {
		password, _ := u.User.Password()
		req.SetBasicAuth(u.User.Username(), password)
	}

	var tlsConfig *tls.Config
	if stream && u.Scheme == "https" {
		if tcp.IsIP(u.Hostname()) || strings.HasPrefix(rawURL, "wsx:") || strings.HasPrefix(rawURL, "httpx:") {
			tlsConfig = tcp.InsecureTLSConfig()
		} else {
			tlsConfig = &tls.Config{ServerName: u.Hostname()}
		}
	}

	deadline := time.Now().Add(handshakeTimeout)
	conn, reader, res, err := doHandshake(req, deadline, tlsConfig)
	if err != nil {
		return nil, err
	}

	if err = validateHandshake(res, key, offeredProtocols(req.Header)); err != nil {
		_ = closeConn(conn)
		return nil, err
	}

	if err = conn.SetDeadline(time.Time{}); err != nil {
		_ = closeConn(conn)
		return nil, err
	}

	return newConn(conn, reader, true), nil
}

// DialStream establishes the camera-compatible binary WebSocket stream used by RTSP.
func DialStream(address string) (net.Conn, error) {
	ws, err := dial(address, nil, "binary", true)
	if err != nil {
		return nil, err
	}

	return newStreamConn(ws), nil
}

func doHandshake(req *http.Request, deadline time.Time, tlsConfig *tls.Config) (net.Conn, *bufio.Reader, *http.Response, error) {
	for attempt := 0; attempt < 2; attempt++ {
		conn, reader, err := dialHTTP(req, deadline, tlsConfig)
		if err != nil {
			return nil, nil, nil, err
		}

		res, err := exchange(req, conn, reader)
		if err != nil {
			_ = closeConn(conn)
			return nil, nil, nil, err
		}

		if res.StatusCode != http.StatusUnauthorized || req.URL.User == nil || attempt != 0 {
			return conn, reader, res, nil
		}

		challenge := res.Header.Get("WWW-Authenticate")
		_ = closeConn(conn)
		_ = res.Body.Close()

		if err := tcp.DigestAuth(req, req.URL.User, challenge); err != nil {
			return nil, nil, nil, err
		}
	}

	return nil, nil, nil, errors.New("websocket: authentication failed")
}

func exchange(req *http.Request, conn net.Conn, reader *bufio.Reader) (*http.Response, error) {
	wireReq := req.Clone(req.Context())
	wireReq.URL.User = nil
	wireReq.Header.Del("Proxy-Authorization")

	if err := wireReq.Write(conn); err != nil {
		return nil, err
	}

	return http.ReadResponse(reader, wireReq)
}

func dialHTTP(req *http.Request, deadline time.Time, tlsConfig *tls.Config) (net.Conn, *bufio.Reader, error) {
	proxy, err := http.ProxyFromEnvironment(req)
	if err != nil {
		return nil, nil, err
	}

	return dialHTTPProxy(req, deadline, tlsConfig, proxy)
}

func dialHTTPProxy(req *http.Request, deadline time.Time, tlsConfig *tls.Config, proxy *url.URL) (net.Conn, *bufio.Reader, error) {
	if proxy != nil && proxy.Scheme != "http" && proxy.Scheme != "https" && proxy.Scheme != "socks5" && proxy.Scheme != "socks5h" {
		return nil, nil, fmt.Errorf("websocket: unsupported proxy scheme %q", proxy.Scheme)
	}

	socksProxy := proxy != nil && (proxy.Scheme == "socks5" || proxy.Scheme == "socks5h")
	address := req.URL.Host
	if proxy != nil {
		address = proxy.Host
	}

	if _, _, err := net.SplitHostPort(address); err != nil {
		port := "80"
		if socksProxy {
			port = "1080"
		} else if proxy != nil && proxy.Scheme == "https" || proxy == nil && req.URL.Scheme == "https" {
			port = "443"
		}
		address = net.JoinHostPort(strings.Trim(address, "[]"), port)
	}

	ctx, cancel := context.WithDeadline(req.Context(), deadline)
	defer cancel()

	var conn net.Conn
	var err error
	if socksProxy {
		var auth *xproxy.Auth
		if proxy.User != nil {
			password, _ := proxy.User.Password()
			auth = &xproxy.Auth{User: proxy.User.Username(), Password: password}
		}

		dialer, dialErr := xproxy.SOCKS5("tcp", address, auth, &net.Dialer{})
		if dialErr != nil {
			return nil, nil, dialErr
		}

		contextDialer, ok := dialer.(xproxy.ContextDialer)
		if !ok {
			return nil, nil, errors.New("websocket: SOCKS5 dialer does not support context")
		}

		conn, err = contextDialer.DialContext(ctx, "tcp", hostPort(req.URL))
	} else {
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", address)
	}

	if err != nil {
		return nil, nil, err
	}

	if err = conn.SetDeadline(deadline); err != nil {
		_ = closeConn(conn)
		return nil, nil, err
	}

	fail := func(err error) (net.Conn, *bufio.Reader, error) {
		_ = closeConn(conn)
		return nil, nil, err
	}

	if proxy != nil && proxy.Scheme == "https" {
		secureConn, err := handshakeTLS(conn, tlsConfigForHost(nil, proxy.Hostname()))
		if err != nil {
			return fail(err)
		}

		conn = secureConn
	}

	if isHTTPProxy(proxy) {
		if err := writeConnect(conn, req.URL, proxy, req.Header.Get("Proxy-Authorization")); err != nil {
			return fail(err)
		}
	}

	if req.URL.Scheme == "https" {
		secureConn, err := handshakeTLS(conn, tlsConfigForHost(tlsConfig, req.URL.Hostname()))
		if err != nil {
			return fail(err)
		}

		conn = secureConn
	}

	return conn, bufio.NewReader(conn), nil
}

func isHTTPProxy(proxy *url.URL) bool {
	return proxy != nil && (proxy.Scheme == "http" || proxy.Scheme == "https")
}

func writeConnect(conn net.Conn, target, proxy *url.URL, proxyAuthorization string) error {
	host := hostPort(target)
	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: host},
		Host:   host,
		Header: make(http.Header),
	}

	if proxyAuthorization != "" {
		req.Header.Set("Proxy-Authorization", proxyAuthorization)
	}

	if proxy.User != nil {
		password, _ := proxy.User.Password()
		req.SetBasicAuth(proxy.User.Username(), password)
		req.Header.Set("Proxy-Authorization", req.Header.Get("Authorization"))
		req.Header.Del("Authorization")
	}

	if err := req.Write(conn); err != nil {
		return err
	}

	res, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return err
	}

	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("websocket: proxy CONNECT failed: %s", res.Status)
	}

	return nil
}

func hostPort(u *url.URL) string {
	if _, _, err := net.SplitHostPort(u.Host); err == nil {
		return u.Host
	}

	port := "80"
	if u.Scheme == "https" || u.Scheme == "wss" {
		port = "443"
	}

	return net.JoinHostPort(u.Hostname(), port)
}

func tlsConfigForHost(config *tls.Config, host string) *tls.Config {
	if config == nil {
		config = &tls.Config{}
	} else {
		config = config.Clone()
	}

	if config.ServerName == "" {
		config.ServerName = host
	}

	config.NextProtos = []string{"http/1.1"}

	return config
}

func handshakeTLS(conn net.Conn, config *tls.Config) (net.Conn, error) {
	tlsConn := tls.Client(conn, config)
	if err := tlsConn.Handshake(); err != nil {
		return nil, err
	}

	return tlsConn, nil
}
