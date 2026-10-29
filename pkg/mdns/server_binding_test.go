package mdns

import (
	"net"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBoundEntryOnSecondaryAddress(t *testing.T) {
	b := Browser{Nets: []*net.IPNet{
		{IP: net.ParseIP("192.168.1.10"), Mask: net.CIDRMask(24, 32)},
		{IP: net.ParseIP("192.168.1.11"), Mask: net.CIDRMask(24, 32)},
	}}
	remote := net.ParseIP("192.168.1.50")
	entry := &ServiceEntry{Name: "Porch", IP: net.ParseIP("192.168.1.11"), Port: 1985}
	localIP := b.MatchLocalIP(remote)
	require.True(t, localIP.Equal(net.ParseIP("192.168.1.10")))
	var response dnsMessage
	appendEntry(&response, entry, ServiceHAP, b.entryIP(entry, remote, localIP))
	require.Len(t, response.answers, 1)
	require.Len(t, response.extra, 3)
	require.Equal(t, entry.Port, response.extra[1].port)
	addr := response.extra[2]
	require.EqualValues(t, dnsTypeA, addr.typ)
	require.True(t, addr.ip.Equal(entry.IP))
	var otherNetwork dnsMessage
	otherRemote := net.ParseIP("192.168.2.50")
	otherLocal := net.ParseIP("192.168.2.10")
	b.Nets = append(b.Nets, &net.IPNet{IP: otherLocal, Mask: net.CIDRMask(24, 32)})
	appendEntry(&otherNetwork, entry, ServiceHAP, b.entryIP(entry, otherRemote, b.MatchLocalIP(otherRemote)))
	require.Empty(t, otherNetwork.answers)
	require.Empty(t, otherNetwork.extra)
	entry.IP = nil
	appendEntry(&otherNetwork, entry, ServiceHAP, b.entryIP(entry, otherRemote, b.MatchLocalIP(otherRemote)))
	require.Len(t, otherNetwork.answers, 1)
	require.Len(t, otherNetwork.extra, 3)
	require.True(t, otherNetwork.extra[2].ip.Equal(otherLocal))
}
