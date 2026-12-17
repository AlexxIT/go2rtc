package xnet

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/url"
	"strings"
	"time"
)

// Dial opens a TCP or TLS connection without modifying the URL.
func Dial(u *url.URL, timeout time.Duration) (net.Conn, error) {
	return DialContext(context.Background(), u, timeout)
}

// DialContext supports HTTP, RTSP and RTMP, including their secure and
// insecure TLS variants. The timeout covers both TCP connect and TLS handshake.
func DialContext(ctx context.Context, u *url.URL, timeout time.Duration) (net.Conn, error) {
	return dialContext(ctx, u, timeout, nil)
}

// DialWithTLSConfig overrides the default TLS policy, including for IP addresses.
// A nil config keeps the same behavior as Dial.
func DialWithTLSConfig(u *url.URL, timeout time.Duration, config *tls.Config) (net.Conn, error) {
	return dialContext(context.Background(), u, timeout, config)
}

func dialContext(ctx context.Context, u *url.URL, timeout time.Duration, config *tls.Config) (net.Conn, error) {
	if u == nil || u.Hostname() == "" {
		return nil, errors.New("xnet: missing host")
	}

	host := u.Hostname()
	port := defaultPort(u)
	if port == "" {
		return nil, errors.New("xnet: unsupported scheme: " + u.Scheme)
	}

	address := net.JoinHostPort(host, port)
	dialer := &net.Dialer{Timeout: timeout}

	switch u.Scheme {
	case "http", "rtsp", "rtmp":
		if config != nil {
			return nil, errors.New("xnet: TLS requires a secure scheme")
		}
		return dialer.DialContext(ctx, "tcp", address)

	case "https", "httpx", "rtsps", "rtspx", "rtmps", "rtmpx":
		// IPv6 zone identifiers are used for routing, not certificate names.
		serverName, _, _ := strings.Cut(host, "%")
		conf := &tls.Config{ServerName: serverName}

		if config != nil {
			conf = config.Clone()
			if conf.ServerName == "" {
				conf.ServerName = serverName
			}
		} else if strings.HasSuffix(u.Scheme, "x") || net.ParseIP(serverName) != nil {
			// Preserve the existing policy for cameras with self-signed certificates.
			conf.InsecureSkipVerify = true

			// Older HTTP cameras require RSA key-exchange cipher suites.
			if u.Scheme == "https" || u.Scheme == "httpx" {
				conf.CipherSuites = legacyCipherSuites
			}
		}

		// tls.Dialer handles cancellation and closes the socket on handshake failure.
		// No ALPN: the higher-level protocols choose their own wire format.
		return (&tls.Dialer{NetDialer: dialer, Config: conf}).DialContext(ctx, "tcp", address)

	default:
		return nil, errors.New("xnet: unsupported scheme: " + u.Scheme)
	}
}

// defaultPort preserves go2rtc's existing RTSP/RTMP defaults, including 554
// for RTSPS. An explicit port always takes precedence for supported schemes.
func defaultPort(u *url.URL) string {
	var port string

	switch u.Scheme {
	case "http":
		port = "80"
	case "https", "httpx", "rtmps", "rtmpx":
		port = "443"
	case "rtsp", "rtsps", "rtspx":
		port = "554"
	case "rtmp":
		port = "1935"
	default:
		return ""
	}

	if p := u.Port(); p != "" {
		return p
	}
	return port
}

// Legacy RSA cipher suites are required by older HTTP cameras.
var legacyCipherSuites = []uint16{
	tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305,
	tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305,
	tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA,
	tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA,
	tls.TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA,
	tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,
	tls.TLS_RSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_RSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_RSA_WITH_AES_128_CBC_SHA,
	tls.TLS_RSA_WITH_AES_256_CBC_SHA,
}
