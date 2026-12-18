package mdns

import "net"

// ClassCacheFlush https://datatracker.ietf.org/doc/html/rfc6762#section-10.2
const ClassCacheFlush = 0x8001

func Serve(service string, entries []*ServiceEntry) error {
	b := Browser{Service: service}
	if err := b.ListenMulticastUDP(); err != nil {
		return err
	}
	return b.Serve(entries)
}

func (b *Browser) Serve(entries []*ServiceEntry) error {
	service := absoluteDNSName(b.Service)

	names := make(map[string]*ServiceEntry, len(entries))
	for _, entry := range entries {
		name := entry.name() + "." + service
		names[foldDNSName(name)] = entry
	}

	buf := make([]byte, mdnsReceiveSize)
	for {
		n, addr, err := b.Recv.ReadFrom(buf)
		if err != nil {
			break
		}

		req, err := unpackDNSMessage(buf[:n])
		if err != nil || req.flags&dnsFlagQR != 0 || len(req.questions) == 0 {
			continue
		}

		remoteIP := addr.(*net.UDPAddr).IP
		localIP := b.MatchLocalIP(remoteIP)

		if localIP == nil {
			continue
		}

		res := &dnsMessage{}
		for _, q := range req.questions {
			if q.typ != dnsTypePTR || q.class != dnsClassIN {
				continue
			}

			if equalDNSName(q.name, ServiceDNSSD) {
				appendDNSSD(res, service)
			} else if equalDNSName(q.name, service) {
				for _, entry := range entries {
					appendEntry(res, entry, service, b.entryIP(entry, remoteIP, localIP))
				}
			} else if entry, ok := names[foldDNSName(q.name)]; ok {
				appendEntry(res, entry, service, b.entryIP(entry, remoteIP, localIP))
			}
		}

		if len(res.answers) == 0 {
			continue
		}

		res.flags = dnsFlagQR | dnsFlagAA
		data, err := res.pack()
		if err != nil {
			continue
		}

		for _, send := range b.Sends {
			_, _ = send.WriteTo(data, MulticastAddr)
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

func (b *Browser) entryIP(entry *ServiceEntry, remoteIP, localIP net.IP) net.IP {
	if entry.IP == nil || entry.IP.IsUnspecified() {
		return localIP
	}
	// Multiple interface addresses can share a subnet. Prefer the bound address
	// rather than dropping it because MatchLocalIP selected a different alias.
	for _, ipn := range b.Nets {
		if ipn.IP.Equal(entry.IP) && ipn.Contains(remoteIP) {
			return entry.IP
		}
	}
	return nil
}

func appendDNSSD(msg *dnsMessage, service string) {
	msg.answers = append(msg.answers, dnsRecord{
		name: ServiceDNSSD, typ: dnsTypePTR, class: dnsClassIN, ttl: 4500, ptr: service,
	})
}

func appendEntry(msg *dnsMessage, entry *ServiceEntry, service string, ip net.IP) {
	if ip == nil || (entry.IP != nil && !entry.IP.IsUnspecified() && !entry.IP.Equal(ip)) {
		return
	}
	name := entry.name()
	ptrName := name + "." + service
	srvName := name + ".local."
	msg.answers = append(msg.answers, dnsRecord{
		name: service, typ: dnsTypePTR, class: dnsClassIN, ttl: 4500, ptr: ptrName,
	})
	msg.extra = append(msg.extra,
		dnsRecord{name: ptrName, typ: dnsTypeTXT, class: ClassCacheFlush, ttl: 4500, txt: entry.TXT()},
		dnsRecord{name: ptrName, typ: dnsTypeSRV, class: ClassCacheFlush, ttl: 120, port: entry.Port, target: srvName},
		dnsRecord{name: srvName, typ: dnsTypeA, class: ClassCacheFlush, ttl: 120, ip: ip},
	)
}
