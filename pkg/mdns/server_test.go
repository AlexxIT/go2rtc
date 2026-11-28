package mdns

import (
	"io"
	"net"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/ipv6"
)

type capturedPacket struct {
	data []byte
	addr net.Addr
}

type packetConnStub struct {
	net.PacketConn
	local  *net.UDPAddr
	remote *net.UDPAddr
	query  []byte
	writes chan capturedPacket
}

func (c *packetConnStub) LocalAddr() net.Addr { return c.local }

func (c *packetConnStub) ReadFrom(buf []byte) (int, net.Addr, error) {
	if c.query == nil {
		return 0, nil, io.EOF
	}
	n := copy(buf, c.query)
	c.query = nil
	return n, c.remote, nil
}

func (c *packetConnStub) WriteTo(data []byte, addr net.Addr) (int, error) {
	c.writes <- capturedPacket{append([]byte(nil), data...), addr}
	return len(data), nil
}

func TestAppendEntryAddresses(t *testing.T) {
	entry := &ServiceEntry{Name: "Camera", Port: 1234, Info: map[string]string{"id": "test"}}
	for _, test := range []struct {
		name, v4, v6 string
		legacy       bool
		types        []uint16
	}{
		{"ipv4", "192.0.2.1", "", true, []uint16{dns.TypeTXT, dns.TypeSRV, dns.TypeA}},
		{"ipv6", "", "2001:db8::1", true, []uint16{dns.TypeTXT, dns.TypeSRV, dns.TypeAAAA}},
		{"dual", "192.0.2.1", "2001:db8::1", false, []uint16{dns.TypeTXT, dns.TypeSRV, dns.TypeA, dns.TypeAAAA}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var msg dns.Msg
			if test.legacy {
				ip := net.ParseIP(test.v4)
				if ip == nil {
					ip = net.ParseIP(test.v6)
				}
				AppendEntry(&msg, entry, ServiceHAP, ip)
			} else {
				AppendEntryDual(&msg, entry, ServiceHAP, net.ParseIP(test.v4), net.ParseIP(test.v6))
			}
			data, err := msg.Pack()
			require.NoError(t, err)
			var result dns.Msg
			require.NoError(t, result.Unpack(data))
			require.Len(t, result.Answer, 1)
			var types []uint16
			for _, rr := range result.Extra {
				types = append(types, rr.Header().Rrtype)
				switch rr := rr.(type) {
				case *dns.A:
					require.True(t, rr.A.Equal(net.ParseIP(test.v4)))
				case *dns.AAAA:
					require.True(t, rr.AAAA.Equal(net.ParseIP(test.v6)))
				case *dns.SRV:
					require.Equal(t, entry.Port, rr.Port)
				}
			}
			require.Equal(t, test.types, types)
		})
	}
}

func TestRespondV6Interface(t *testing.T) {
	for _, test := range []struct {
		name, source, zone string
		index              int
		class              uint16
		want               bool
	}{
		{"global source", "2001:db8::20", "", 11002, dns.ClassINET, true},
		{"link local source", "fe80::20", "eth-test2", 0, dns.ClassINET, true},
		{"numeric zone", "fe80::20", "11002", 0, dns.ClassINET, true},
		{"unicast question", "fe80::20", "eth-test2", 0, dns.ClassINET | ClassUnicastResponse, true},
		{"unknown interface", "fe80::20", "", 11003, dns.ClassINET, false},
		{"unscoped source", "2001:db8::20", "", 0, dns.ClassINET, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			first := &packetConnStub{local: &net.UDPAddr{IP: net.ParseIP("2001:db8:1::1")}, writes: make(chan capturedPacket, 2)}
			second := &packetConnStub{local: &net.UDPAddr{IP: net.ParseIP("2001:db8:2::1")}, writes: make(chan capturedPacket, 2)}
			b := Browser{Service: ServiceHAP, SendsV6: []net.PacketConn{first, second}, NetsV6: []net.IP{first.local.IP, second.local.IP}, ifacesV6: []net.Interface{{Index: 11001, Name: "eth-test1"}, {Index: 11002, Name: "eth-test2"}}}
			req := dns.Msg{Question: []dns.Question{{Name: ServiceHAP, Qtype: dns.TypePTR, Qclass: test.class}}}
			b.respondV6(&req, &net.UDPAddr{IP: net.ParseIP(test.source), Zone: test.zone}, test.index, []*ServiceEntry{{Name: "Camera", Port: 1234}})
			require.Empty(t, first.writes)
			if !test.want {
				require.Empty(t, second.writes)
				return
			}
			require.Len(t, second.writes, 1)
			packet := <-second.writes
			dst := packet.addr.(*net.UDPAddr)
			require.Equal(t, "eth-test2", dst.Zone)
			require.True(t, dst.IP.Equal(MulticastAddrV6.IP))
			require.Equal(t, 5353, dst.Port)
			var msg dns.Msg
			require.NoError(t, msg.Unpack(packet.data))
			require.True(t, msg.Response && msg.Authoritative)
			var ips []string
			for _, rr := range msg.Extra {
				if rr, ok := rr.(*dns.AAAA); ok {
					ips = append(ips, rr.AAAA.String())
				}
			}
			require.Equal(t, []string{"2001:db8:2::1"}, ips)
		})
	}
}

func TestServeV6PacketInterface(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("IPv6 packet info is unavailable in x/net on Windows")
	}
	conn, err := net.ListenPacket("udp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	defer conn.Close()
	recv := ipv6.NewPacketConn(conn)
	require.NoError(t, recv.SetControlMessage(ipv6.FlagInterface, true))
	ifaces, err := net.Interfaces()
	require.NoError(t, err)
	var iface net.Interface
	for _, candidate := range ifaces {
		if candidate.Flags&net.FlagLoopback != 0 {
			iface = candidate
			break
		}
	}
	require.NotZero(t, iface.Index)
	send := &packetConnStub{writes: make(chan capturedPacket, 1)}
	b := Browser{Service: ServiceHAP, RecvV6: conn, recvV6: recv, SendsV6: []net.PacketConn{send}, NetsV6: []net.IP{net.ParseIP("2001:db8::1")}, ifacesV6: []net.Interface{iface}}
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
	done := make(chan error, 1)
	go func() { done <- b.serveV6([]*ServiceEntry{{Name: "Camera", Port: 1234}}) }()
	defer func() { _ = conn.Close(); <-done }()
	client, err := net.Dial("udp6", conn.LocalAddr().String())
	require.NoError(t, err)
	defer client.Close()
	query := dns.Msg{Question: []dns.Question{{Name: ServiceHAP, Qtype: dns.TypePTR, Qclass: dns.ClassINET}}}
	data, err := query.Pack()
	require.NoError(t, err)
	_, err = client.Write(data)
	require.NoError(t, err)
	select {
	case packet := <-send.writes:
		require.Equal(t, iface.Name, packet.addr.(*net.UDPAddr).Zone)
	case <-time.After(4 * time.Second):
		t.Fatal("no response to unscoped IPv6 source")
	}
}

func TestServeV4KeepsResponseOnIncomingInterface(t *testing.T) {
	for _, class := range []uint16{dns.ClassINET, dns.ClassINET | ClassUnicastResponse} {
		t.Run(strconv.Itoa(int(class)), func(t *testing.T) {
			first := &packetConnStub{local: &net.UDPAddr{IP: net.ParseIP("192.0.2.1")}, writes: make(chan capturedPacket, 2)}
			second := &packetConnStub{local: &net.UDPAddr{IP: net.ParseIP("198.51.100.1")}, writes: make(chan capturedPacket, 2)}
			query := dns.Msg{Question: []dns.Question{{Name: ServiceHAP, Qtype: dns.TypePTR, Qclass: class}}}
			data, err := query.Pack()
			require.NoError(t, err)
			b := Browser{Service: ServiceHAP, Recv: &packetConnStub{query: data, remote: &net.UDPAddr{IP: net.ParseIP("198.51.100.2")}}, Sends: []net.PacketConn{first, second}}
			for _, send := range []*packetConnStub{first, second} {
				_, ipn, err := net.ParseCIDR(send.local.IP.String() + "/24")
				require.NoError(t, err)
				ipn.IP = send.local.IP
				b.Nets = append(b.Nets, ipn)
			}
			require.NoError(t, b.Serve([]*ServiceEntry{{Name: "Camera", Port: 1234}}))
			require.Empty(t, first.writes)
			require.Len(t, second.writes, 1)
		})
	}
}

func TestRespondV6IncludesIPv4WithoutIPv4Listener(t *testing.T) {
	ifaces, err := net.Interfaces()
	require.NoError(t, err)
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		ip := ipv4ForInterface(iface)
		if ip == nil {
			continue
		}
		send := &packetConnStub{writes: make(chan capturedPacket, 1)}
		b := Browser{Service: ServiceHAP, SendsV6: []net.PacketConn{send}, NetsV6: []net.IP{net.ParseIP("2001:db8::1")}, ifacesV6: []net.Interface{iface}}
		query := dns.Msg{Question: []dns.Question{{Name: ServiceHAP, Qtype: dns.TypePTR, Qclass: dns.ClassINET}}}
		b.respondV6(&query, &net.UDPAddr{Zone: strconv.Itoa(iface.Index)}, 0, []*ServiceEntry{{Name: "Camera", Port: 1234}})
		require.Len(t, send.writes, 1)
		var msg dns.Msg
		require.NoError(t, msg.Unpack((<-send.writes).data))
		for _, rr := range msg.Extra {
			if rr, ok := rr.(*dns.A); ok {
				require.True(t, ip.Equal(rr.A))
				return
			}
		}
		t.Fatal("no IPv4 address in IPv6 response")
	}
	t.Skip("no active IPv4 interface")
}
