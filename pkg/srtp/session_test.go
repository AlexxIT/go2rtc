package srtp

import (
	"net"
	"testing"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/require"
)

type endpointCapture struct {
	net.PacketConn
	addr *net.UDPAddr
}

func (c *endpointCapture) WriteTo(data []byte, addr net.Addr) (int, error) {
	c.addr = addr.(*net.UDPAddr)
	return len(data), nil
}

func TestSessionZoneBeforeInit(t *testing.T) {
	for _, test := range []struct{ ip, zone, want string }{
		{"fe80::2", "eth0", "eth0"},
		{"fe80::2", "", ""},
		{"2001:db8::2", "eth0", ""},
		{"192.0.2.2", "eth0", ""},
		{"169.254.1.2", "eth0", ""},
	} {
		t.Run(test.ip+test.zone, func(t *testing.T) {
			endpoint := func(ip string) *Endpoint {
				return &Endpoint{Addr: ip, Port: 1234, MasterKey: make([]byte, 16), MasterSalt: make([]byte, 14)}
			}
			conn := &endpointCapture{}
			s := Session{Local: endpoint("::1"), Remote: endpoint(test.ip), conn: conn}
			s.SetZone(test.zone)
			require.NoError(t, s.init())
			_, err := s.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2}, Payload: []byte{1, 2, 3}})
			require.NoError(t, err)
			require.NotNil(t, conn.addr)
			require.Equal(t, test.want, conn.addr.Zone)
			require.True(t, net.ParseIP(test.ip).Equal(conn.addr.IP))
		})
	}
}
