package homekit

import (
	"net"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
	"github.com/AlexxIT/go2rtc/pkg/hap/tlv8"
	"github.com/AlexxIT/go2rtc/pkg/srtp"
	"github.com/stretchr/testify/require"
)

type controlConn struct {
	net.Conn
	local *net.TCPAddr
}

func (c controlConn) LocalAddr() net.Addr { return c.local }
func (c controlConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("192.0.2.2"), Port: 1234}
}

func TestConsumerAnswerAddress(t *testing.T) {
	for _, test := range []struct {
		ip, zone string
		version  byte
	}{
		{"192.0.2.1", "", 0},
		{"::ffff:192.0.2.1", "", 0},
		{"2001:db8::1", "", 1},
		{"fe80::1", "eth0", 1},
	} {
		t.Run(test.ip, func(t *testing.T) {
			c := NewConsumer(controlConn{local: &net.TCPAddr{IP: net.ParseIP(test.ip), Zone: test.zone}}, srtp.NewServer(":8443"))
			c.SetOffer(&camera.SetupEndpointsRequest{SessionID: "test"})
			answer := c.GetAnswer()
			encoded, err := tlv8.MarshalBase64(answer)
			require.NoError(t, err)
			var decoded camera.SetupEndpointsResponse
			require.NoError(t, tlv8.UnmarshalBase64(encoded, &decoded))
			require.Equal(t, test.version, decoded.Address.IPVersion)
			require.Equal(t, net.ParseIP(test.ip).String(), decoded.Address.IPAddr)
			require.Equal(t, uint16(8443), decoded.Address.VideoRTPPort)
			require.Equal(t, decoded.Address.IPAddr, c.videoSession.Local.Addr)
			require.Equal(t, decoded.Address.IPAddr, c.audioSession.Local.Addr)
		})
	}
}
