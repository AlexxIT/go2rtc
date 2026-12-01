package tcp

import (
	"crypto/tls"
	"testing"

	"github.com/stretchr/testify/require"
)

// The cipher suite list in insecureConfig is a deliberate exception for
// cameras (see the comments there and #1172): it re-enables RSA
// key-exchange suites that Go 1.22 disabled by default. This test pins
// the list as-is, so changing it takes a deliberate change here too.
func TestInsecureConfigCipherSuites(t *testing.T) {
	require.True(t, insecureConfig.InsecureSkipVerify)
	require.Equal(t, []uint16{
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384, tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305, tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305,
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA, tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA,
		tls.TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA, tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,
		tls.TLS_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_RSA_WITH_AES_128_CBC_SHA,
		tls.TLS_RSA_WITH_AES_256_CBC_SHA,
	}, insecureConfig.CipherSuites)
}
