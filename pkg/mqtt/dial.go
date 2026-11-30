package mqtt

import (
	"crypto/tls"
	"net"
	"time"
)

// Dial opens a TCP connection to host:port, optionally with verified TLS.
// The timeout covers both the TCP connection and TLS handshake.
func Dial(address string, secure bool, timeout time.Duration) (net.Conn, error) {
	if timeout <= 0 {
		timeout = Timeout
	}
	dialer := &net.Dialer{Timeout: timeout}
	if secure {
		conn, err := tls.DialWithDialer(dialer, "tcp", address, nil)
		if err != nil {
			return nil, err
		}
		return conn, nil
	}
	return dialer.Dial("tcp", address)
}
