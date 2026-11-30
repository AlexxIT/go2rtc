package tcp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

// Do - http.Client with support Digest Authorization
func Do(req *http.Request) (*http.Response, error) {
	var secure *tls.Config

	switch req.URL.Scheme {
	case "httpx":
		secure = insecureConfig
		req.URL.Scheme = "https"
	case "https":
		if hostname := req.URL.Hostname(); IsIP(hostname) {
			secure = insecureConfig
		}
	}

	if secure != nil {
		ctx := context.WithValue(req.Context(), secureKey, secure)
		req = req.WithContext(ctx)
	}

	if client == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()

		dial := transport.DialContext
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dial(ctx, network, addr)
			if pconn, ok := ctx.Value(connKey).(*net.Conn); ok {
				*pconn = conn
			}
			return conn, err
		}
		transport.DialTLSContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dial(ctx, network, addr)
			if err != nil {
				return nil, err
			}

			var conf *tls.Config
			if v, ok := ctx.Value(secureKey).(*tls.Config); ok {
				conf = v
			} else if host, _, err := net.SplitHostPort(addr); err != nil {
				conf = &tls.Config{ServerName: addr}
			} else {
				conf = &tls.Config{ServerName: host}
			}

			tlsConn := tls.Client(conn, conf)
			if err = tlsConn.Handshake(); err != nil {
				return nil, err
			}

			if pconn, ok := ctx.Value(connKey).(*net.Conn); ok {
				*pconn = tlsConn
			}
			return tlsConn, err
		}

		client = &http.Client{Transport: transport}
	}

	user := req.URL.User

	// Hikvision won't answer on Basic auth with any headers
	if strings.HasPrefix(req.URL.Path, "/ISAPI/") {
		req.URL.User = nil
	}

	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}

	if res.StatusCode == http.StatusUnauthorized && user != nil {
		Close(res)

		auth := res.Header.Get("WWW-Authenticate")
		if !strings.HasPrefix(auth, "Digest") {
			return nil, errors.New("unsupported auth: " + auth)
		}

		if err := DigestAuth(req, user, auth); err != nil {
			return nil, err
		}

		if res, err = client.Do(req); err != nil {
			return nil, err
		}
	}

	return res, nil
}

// DigestAuth sets the Authorization header from a Digest challenge.
func DigestAuth(req *http.Request, user *url.Userinfo, challenge string) error {
	if user == nil || !strings.HasPrefix(challenge, "Digest") {
		return errors.New("unsupported auth: " + challenge)
	}
	realm := Between(challenge, `realm="`, `"`)
	nonce := Between(challenge, `nonce="`, `"`)
	qop := Between(challenge, `qop="`, `"`)
	username := user.Username()
	password, _ := user.Password()
	ha1 := HexMD5(username, realm, password)
	uri := req.URL.RequestURI()
	ha2 := HexMD5(req.Method, uri)

	var header string
	switch qop {
	case "":
		response := HexMD5(ha1, nonce, ha2)
		header = fmt.Sprintf(`Digest username=%q, realm=%q, nonce=%q, uri=%q, response=%q`, username, realm, nonce, uri, response)
	case "auth":
		const nc = "00000001"
		cnonce := core.RandString(32, 64)
		response := HexMD5(ha1, nonce, nc, cnonce, qop, ha2)
		header = fmt.Sprintf(`Digest username=%q, realm=%q, nonce=%q, uri=%q, qop=%s, nc=%s, cnonce=%q, response=%q`, username, realm, nonce, uri, qop, nc, cnonce, response)
	default:
		return errors.New("unsupported qop: " + challenge)
	}
	req.Header.Set("Authorization", header)
	return nil
}

// InsecureTLSConfig returns the legacy camera TLS config for explicitly insecure schemes.
func InsecureTLSConfig() *tls.Config {
	return insecureConfig.Clone()
}

var client *http.Client

type key string

var connKey = key("conn")
var secureKey = key("secure")

var insecureConfig = &tls.Config{
	InsecureSkipVerify: true,
	CipherSuites: []uint16{
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384, tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305, tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305,
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA, tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA,
		tls.TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA, tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,

		// this cipher suites disabled starting from https://tip.golang.org/doc/go1.22
		// but cameras can't work without them https://github.com/AlexxIT/go2rtc/issues/1172
		tls.TLS_RSA_WITH_AES_128_GCM_SHA256, // insecure
		tls.TLS_RSA_WITH_AES_256_GCM_SHA384, // insecure

		// older Axis firmware (e.g. M5054 on 6.53.4) supports neither ECDHE
		// nor the GCM suites above, only RSA-key-exchange or DHE CBC suites
		tls.TLS_RSA_WITH_AES_128_CBC_SHA, // insecure
		tls.TLS_RSA_WITH_AES_256_CBC_SHA, // insecure
	},
}

func WithConn() (context.Context, *net.Conn) {
	pconn := new(net.Conn)
	return context.WithValue(context.Background(), connKey, pconn), pconn
}

func Close(res *http.Response) {
	if res.Body != nil {
		_ = res.Body.Close()
	}
}

func IsIP(hostname string) bool {
	return net.ParseIP(hostname) != nil
}
