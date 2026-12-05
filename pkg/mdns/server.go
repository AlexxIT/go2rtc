package mdns

import (
	"net"
	"time"
)

// ClassCacheFlush https://datatracker.ietf.org/doc/html/rfc6762#section-10.2
const ClassCacheFlush = 0x8001

// dnsTypeANY is the "*" query type (RFC 1035, Section 3.2.3).
const dnsTypeANY = 255

// classUnicastResponse is the QU bit in a question class (RFC 6762, Section 5.4).
const classUnicastResponse = 0x8000

func Serve(service string, entries []*ServiceEntry) error {
	b := Browser{Service: service}
	if err := b.ListenMulticastUDP(); err != nil {
		return err
	}
	go b.Announce(entries, time.Second)
	return b.Serve(entries)
}

// Announce sends unsolicited responses for all entries twice, pause apart (RFC 6762, Section 8.3).
// The TXT record has the cache-flush bit, so devices replace a cached copy, for example a
// HomeKit config number (c#) from before a restart.
func (b *Browser) Announce(entries []*ServiceEntry, pause time.Duration) {
	service := absoluteDNSName(b.Service)

	for i := 0; i < 2; i++ {
		if i > 0 {
			time.Sleep(pause)
		}
		for j, send := range b.Sends {
			if j >= len(b.Nets) {
				break
			}
			msg := &dnsMessage{flags: dnsFlagQR | dnsFlagAA}
			for _, entry := range entries {
				appendEntry(msg, entry, service, b.Nets[j].IP)
			}
			data, err := msg.pack()
			if err != nil {
				return
			}
			_, _ = send.WriteTo(data, MulticastAddr)
		}
	}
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
			if q.class&^classUnicastResponse != dnsClassIN {
				continue
			}

			if q.typ != dnsTypePTR {
				// direct queries for an instance name (resolve, cache refresh)
				switch q.typ {
				case dnsTypeTXT, dnsTypeSRV, dnsTypeANY:
					if entry, ok := names[foldDNSName(q.name)]; ok {
						appendEntry(res, entry, service, localIP)
					}
				}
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
