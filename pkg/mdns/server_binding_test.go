package mdns

import (
	"net"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestServeBoundEntry(t *testing.T) {
	primary := net.IPv4(192, 0, 2, 10)
	secondary := net.IPv4(192, 0, 2, 11)
	otherLocal := net.IPv4(198, 51, 100, 10)
	localPeer := net.IPv4(192, 0, 2, 20)
	otherPeer := net.IPv4(198, 51, 100, 20)
	nets := []*net.IPNet{
		{IP: primary, Mask: net.CIDRMask(24, 32)},
		{IP: secondary, Mask: net.CIDRMask(24, 32)},
		{IP: otherLocal, Mask: net.CIDRMask(24, 32)},
	}
	const instance = "Porch." + ServiceHAP

	for _, tt := range []struct {
		name                   string
		bindIP, peerIP, wantIP net.IP
	}{
		{"bound/matching-subnet", secondary, localPeer, secondary},
		{"bound/other-subnet", secondary, otherPeer, nil},
		{"wildcard/matching-subnet", nil, localPeer, primary},
		{"wildcard/other-subnet", nil, otherPeer, otherLocal},
	} {
		for _, query := range []struct{ name, question string }{
			{"browse", ServiceHAP},
			{"instance", instance},
		} {
			t.Run(tt.name+"/"+query.name, func(t *testing.T) {
				packet, err := packDNSQuery(query.question)
				require.NoError(t, err)
				conn := &dnsTestPackets{incoming: [][]byte{packet}, remoteIP: tt.peerIP}
				browser := Browser{Service: ServiceHAP, Recv: conn, Sends: []net.PacketConn{conn}, Nets: nets}
				entry := &ServiceEntry{Name: "Porch", IP: tt.bindIP, Port: 1985}
				require.NoError(t, browser.Serve([]*ServiceEntry{entry}))
				if tt.wantIP == nil {
					require.Empty(t, conn.outgoing)
					return
				}

				require.Len(t, conn.outgoing, 1)
				msg, err := unpackDNSMessage(conn.outgoing[0])
				require.NoError(t, err)
				require.Len(t, msg.answers, 1)
				require.EqualValues(t, dnsTypePTR, msg.answers[0].typ)
				require.Equal(t, instance, msg.answers[0].ptr)
				require.Len(t, msg.extra, 3)
				srv, addr := msg.extra[1], msg.extra[2]
				require.EqualValues(t, dnsTypeSRV, srv.typ)
				require.Equal(t, instance, srv.name)
				require.Equal(t, entry.Port, srv.port)
				require.EqualValues(t, dnsTypeA, addr.typ)
				require.Equal(t, srv.target, addr.name)
				require.True(t, addr.ip.Equal(tt.wantIP), "advertised IP = %v, want %v", addr.ip, tt.wantIP)
			})
		}
	}
}
