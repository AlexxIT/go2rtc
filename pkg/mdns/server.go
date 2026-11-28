package mdns

import (
	"errors"
	"net"
	"strconv"

	"github.com/miekg/dns"
)

// ClassCacheFlush https://datatracker.ietf.org/doc/html/rfc6762#section-10.2
const ClassCacheFlush = 0x8001

const ClassUnicastResponse = 0x8000

func Serve(service string, entries []*ServiceEntry) error {
	b := Browser{Service: service}

	if err := b.ListenMulticastUDP(); err != nil {
		return err
	}

	defer b.Close()

	if b.Recv == nil && b.RecvV6 != nil {
		return b.serveV6(entries)
	}
	if b.RecvV6 != nil {
		go func() { _ = b.serveV6(entries) }()
	}

	return b.Serve(entries)
}

func (b *Browser) serveV6(entries []*ServiceEntry) error {
	buf := make([]byte, 1500)
	for {
		n, cm, addr, err := b.recvV6.ReadFrom(buf)
		if err != nil {
			return err
		}
		var req dns.Msg
		if err = req.Unpack(buf[:n]); err != nil || len(req.Question) == 0 {
			continue
		}
		var ifIndex int
		if cm != nil {
			ifIndex = cm.IfIndex
		}
		b.respondV6(&req, addr.(*net.UDPAddr), ifIndex, entries)
	}
}

func (b *Browser) respondV6(req *dns.Msg, remote *net.UDPAddr, ifIndex int, entries []*ServiceEntry) {
	for i, iface := range b.ifacesV6 {
		if ifIndex != 0 {
			if iface.Index != ifIndex {
				continue
			}
		} else if remote.Zone == "" || (remote.Zone != iface.Name && remote.Zone != strconv.Itoa(iface.Index)) {
			continue
		}

		localIP := b.NetsV6[i]
		peerV4 := ipv4ForInterface(iface)
		var res dns.Msg
		for _, q := range req.Question {
			if q.Qtype != dns.TypePTR || q.Qclass&^ClassUnicastResponse != dns.ClassINET {
				continue
			}
			if q.Name == ServiceDNSSD {
				AppendDNSSD(&res, b.Service)
			} else {
				for _, entry := range entries {
					if q.Name == b.Service || q.Name == entry.name()+"."+b.Service {
						AppendEntryDual(&res, entry, b.Service, peerV4, localIP)
					}
				}
			}
		}
		if len(res.Answer) == 0 {
			return
		}
		res.Response = true
		res.Authoritative = true
		data, err := res.Pack()
		if err != nil {
			return
		}
		dst := *MulticastAddrV6
		dst.Zone = iface.Name
		_, _ = b.SendsV6[i].WriteTo(data, &dst)
		return
	}
}

func (b *Browser) Serve(entries []*ServiceEntry) error {
	if b.Recv == nil {
		return errors.New("mdns: ipv4 receiver not initialised")
	}
	names := make(map[string]*ServiceEntry, len(entries))
	for _, entry := range entries {
		name := entry.name() + "." + b.Service
		names[name] = entry
	}

	buf := make([]byte, 1500)
	for {
		n, addr, err := b.Recv.ReadFrom(buf)
		if err != nil {
			break
		}

		var req dns.Msg // request
		if err = req.Unpack(buf[:n]); err != nil {
			continue
		}

		// skip messages without Questions
		if req.Question == nil {
			continue
		}

		remoteIP := addr.(*net.UDPAddr).IP
		localIP := b.MatchLocalIP(remoteIP)

		// skip messages from unknown networks (can be docker network)
		if localIP == nil {
			continue
		}

		peerV6 := b.peerV6ForLocalIP(localIP)

		var res dns.Msg // response
		for _, q := range req.Question {
			if q.Qtype != dns.TypePTR || q.Qclass&^ClassUnicastResponse != dns.ClassINET {
				continue
			}

			if q.Name == ServiceDNSSD {
				AppendDNSSD(&res, b.Service)
			} else if q.Name == b.Service {
				for _, entry := range entries {
					AppendEntryDual(&res, entry, b.Service, localIP, peerV6)
				}
			} else if entry, ok := names[q.Name]; ok {
				AppendEntryDual(&res, entry, b.Service, localIP, peerV6)
			}
		}

		if res.Answer == nil {
			continue
		}

		res.MsgHdr.Response = true
		res.MsgHdr.Authoritative = true

		data, err := res.Pack()
		if err != nil {
			continue
		}

		for _, send := range b.Sends {
			if send.LocalAddr().(*net.UDPAddr).IP.Equal(localIP) {
				_, _ = send.WriteTo(data, MulticastAddr)
			}
		}
	}

	return nil
}

func (b *Browser) MatchLocalIP(remote net.IP) net.IP {
	for _, ipn := range b.Nets {
		if ipn.Contains(remote) {
			return ipn.IP
		}
	}
	return nil
}

func (b *Browser) peerV6ForLocalIP(ipv4 net.IP) net.IP {
	for i, iface := range b.ifacesV6 {
		addrs, _ := iface.Addrs()
		for _, addr := range addrs {
			if ipn, ok := addr.(*net.IPNet); ok && ipn.IP.Equal(ipv4) {
				return b.NetsV6[i]
			}
		}
	}
	return nil
}

func ipv4ForInterface(iface net.Interface) net.IP {
	addrs, _ := iface.Addrs()
	for _, addr := range addrs {
		if ipn, ok := addr.(*net.IPNet); ok {
			if ip4 := ipn.IP.To4(); ip4 != nil && ip4.IsGlobalUnicast() {
				return ip4
			}
		}
	}
	return nil
}

func AppendDNSSD(msg *dns.Msg, service string) {
	msg.Answer = append(
		msg.Answer,
		&dns.PTR{
			Hdr: dns.RR_Header{
				Name:   ServiceDNSSD,  // _services._dns-sd._udp.local.
				Rrtype: dns.TypePTR,   // 12
				Class:  dns.ClassINET, // 1
				Ttl:    4500,
			},
			Ptr: service, // _home-assistant._tcp.local.
		},
	)
}

// AppendEntry adds service records and the given address.
func AppendEntry(msg *dns.Msg, entry *ServiceEntry, service string, ip net.IP) {
	if ip4 := ip.To4(); ip4 != nil {
		appendEntry(msg, entry, service, ip4, nil)
	} else {
		appendEntry(msg, entry, service, nil, ip)
	}
}

// AppendEntryDual is like AppendEntry but emits both A and AAAA records
// when both addresses are non-nil. Either argument may be nil.
func AppendEntryDual(msg *dns.Msg, entry *ServiceEntry, service string, ipv4, ipv6 net.IP) {
	appendEntry(msg, entry, service, ipv4, ipv6)
}

func appendEntry(msg *dns.Msg, entry *ServiceEntry, service string, ipv4, ipv6 net.IP) {
	ptrName := entry.name() + "." + service
	srvName := entry.name() + ".local."

	msg.Answer = append(msg.Answer, &dns.PTR{
		Hdr: dns.RR_Header{Name: service, Rrtype: dns.TypePTR, Class: dns.ClassINET, Ttl: 4500},
		Ptr: ptrName,
	})
	msg.Extra = append(msg.Extra,
		&dns.TXT{
			Hdr: dns.RR_Header{Name: ptrName, Rrtype: dns.TypeTXT, Class: ClassCacheFlush, Ttl: 4500},
			Txt: entry.TXT(),
		},
		&dns.SRV{
			Hdr:    dns.RR_Header{Name: ptrName, Rrtype: dns.TypeSRV, Class: ClassCacheFlush, Ttl: 120},
			Port:   entry.Port,
			Target: srvName,
		},
	)

	if ip4 := ipv4.To4(); ip4 != nil {
		msg.Extra = append(msg.Extra, &dns.A{
			Hdr: dns.RR_Header{Name: srvName, Rrtype: dns.TypeA, Class: ClassCacheFlush, Ttl: 120},
			A:   ip4,
		})
	}
	if ipv6 != nil && ipv6.To4() == nil {
		msg.Extra = append(msg.Extra, &dns.AAAA{
			Hdr:  dns.RR_Header{Name: srvName, Rrtype: dns.TypeAAAA, Class: ClassCacheFlush, Ttl: 120},
			AAAA: ipv6,
		})
	}
}
