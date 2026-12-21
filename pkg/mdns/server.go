package mdns

import "net"

// ClassCacheFlush https://datatracker.ietf.org/doc/html/rfc6762#section-10.2
const ClassCacheFlush = 0x8001

func Serve(service string, entries []*ServiceEntry) error {
	b := Browser{Service: service}
	if err := b.ListenMulticastUDP(); err != nil {
		return err
	}
	defer b.Close()

	return b.Serve(entries)
}

func (b *Browser) Serve(entries []*ServiceEntry) error {
	service := absoluteDNSName(b.Service)

	names := make(map[string]*ServiceEntry, len(entries))
	for _, entry := range entries {
		name := entry.name() + "." + service
		names[foldDNSName(name)] = entry
	}

	// The OS delivers a query sent directly to an interface address
	// to the send socket bound to that address, not to Recv.
	for _, send := range b.Sends {
		if send != b.Recv {
			go b.serveConn(send, service, names, entries)
		}
	}

	b.serveConn(b.Recv, service, names, entries)
	return nil
}

// serveConn answers queries from conn until reading from it fails.
func (b *Browser) serveConn(conn net.PacketConn, service string, names map[string]*ServiceEntry, entries []*ServiceEntry) {
	buf := make([]byte, mdnsReceiveSize)
	for {
		n, addr, err := conn.ReadFrom(buf)
		if err != nil {
			break
		}

		req, err := unpackDNSMessage(buf[:n])
		if err != nil || req.flags&dnsFlagQR != 0 || len(req.questions) == 0 {
			continue
		}

		remote := addr.(*net.UDPAddr)
		localIP := b.MatchLocalIP(remote.IP)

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
					appendEntry(res, entry, service, localIP)
				}
			} else if entry, ok := names[foldDNSName(q.name)]; ok {
				appendEntry(res, entry, service, localIP)
			}
		}

		if len(res.answers) == 0 {
			continue
		}

		// A query from another port comes from a simple DNS client.
		legacy := remote.Port != MulticastAddr.Port
		if legacy {
			makeLegacyResponse(res, req)
		}

		res.flags = dnsFlagQR | dnsFlagAA
		data, err := res.pack()
		if err != nil {
			continue
		}

		// These senders may not listen to the multicast group
		// (RFC 6762, Sections 5.5 and 6.7).
		if legacy || conn != b.Recv {
			_, _ = conn.WriteTo(data, addr)
			continue
		}

		for _, send := range b.Sends {
			_, _ = send.WriteTo(data, MulticastAddr)
		}
	}
}

// makeLegacyResponse turns res into a conventional DNS response to req
// (RFC 6762, Section 6.7).
func makeLegacyResponse(res, req *dnsMessage) {
	res.id = req.id
	res.questions = req.questions
	for _, records := range [][]dnsRecord{res.answers, res.extra} {
		for i := range records {
			records[i].class = dnsClassIN // Without the cache-flush bit.
			records[i].ttl = min(records[i].ttl, 10)
		}
	}
}

func (b *Browser) MatchLocalIP(remote net.IP) net.IP {
	for _, ipn := range b.Nets {
		if ipn.Contains(remote) {
			return ipn.IP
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
