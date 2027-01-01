package mdns

import (
	"encoding/hex"
	"net"
	"strings"
	"testing"
)

func TestPackDNSMessage(t *testing.T) {
	msg := &dnsMessage{flags: dnsFlagQR | dnsFlagAA}
	entry := &ServiceEntry{
		Name: "Camera",
		IP:   net.IPv4(192, 0, 2, 10),
		Port: 80,
		Info: map[string]string{"id": "1"},
	}
	appendEntry(msg, entry, ServiceHAP, entry.IP)

	got, err := msg.pack()
	if err != nil {
		t.Fatal(err)
	}
	if gotHex := hex.EncodeToString(got); gotHex != miekgResponseHex {
		t.Fatalf("packed response differs from miekg/dns v1.1.73:\n got %s\nwant %s", gotHex, miekgResponseHex)
	}
}

func TestServeDNSNameMatching(t *testing.T) {
	const service = "_HaP._TcP.LoCaL."
	conn := &dnsTestPackets{}
	for _, name := range []string{"_SERVICES._DNS-SD._UDP.LOCAL.", "_HAP._TCP.LOCAL.", "cAMERA._hap._tcp.local."} {
		packet, err := packDNSQuery(name)
		if err != nil {
			t.Fatal(err)
		}
		conn.incoming = append(conn.incoming, packet)
	}
	browser := Browser{
		Service: strings.TrimSuffix(service, "."),
		Recv:    conn,
		Sends:   []net.PacketConn{conn},
		Nets:    []*net.IPNet{{IP: net.IPv4(192, 0, 2, 10), Mask: net.CIDRMask(24, 32)}},
	}
	if err := browser.Serve([]*ServiceEntry{{Name: "Camera", Port: 80}}); err != nil {
		t.Fatal(err)
	}
	wantTargets := []string{service, "Camera." + service, "Camera." + service}
	if len(conn.outgoing) != len(wantTargets) {
		t.Fatalf("got %d responses, want %d", len(conn.outgoing), len(wantTargets))
	}
	for i, packet := range conn.outgoing {
		msg, err := unpackDNSMessage(packet)
		if err != nil {
			t.Fatal(err)
		}
		if len(msg.answers) != 1 || msg.answers[0].ptr != wantTargets[i] {
			t.Fatalf("query %d returned %#v, want PTR target %q", i, msg.answers, wantTargets[i])
		}
	}
}

func TestServeFiltersResponsesAndReadsLargeQuery(t *testing.T) {
	response := dnsMessage{
		flags:     dnsFlagQR,
		questions: []dnsQuestion{{name: ServiceDNSSD, typ: dnsTypePTR, class: dnsClassIN}},
	}
	query := dnsMessage{}
	for range 300 {
		query.questions = append(query.questions, dnsQuestion{name: "_other._tcp.local.", typ: dnsTypePTR, class: dnsClassIN})
	}
	query.questions = append(query.questions, dnsQuestion{name: ServiceHAP, typ: dnsTypePTR, class: dnsClassIN})

	conn := &dnsTestPackets{}
	for _, msg := range []*dnsMessage{&response, &query} {
		packet, err := msg.pack()
		if err != nil {
			t.Fatal(err)
		}
		if msg == &query && len(packet) <= 1500 {
			t.Fatalf("query is only %d bytes", len(packet))
		}
		conn.incoming = append(conn.incoming, packet)
	}
	browser := Browser{
		Service: ServiceHAP,
		Recv:    conn,
		Sends:   []net.PacketConn{conn},
		Nets:    []*net.IPNet{{IP: net.IPv4(192, 0, 2, 10), Mask: net.CIDRMask(24, 32)}},
	}
	if err := browser.Serve([]*ServiceEntry{{Name: "Camera", Port: 80}}); err != nil {
		t.Fatal(err)
	}
	if len(conn.outgoing) != 1 {
		t.Fatalf("got %d responses, want one answer to the query", len(conn.outgoing))
	}
	msg, err := unpackDNSMessage(conn.outgoing[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.answers) != 1 || msg.answers[0].ptr != "Camera."+ServiceHAP {
		t.Fatalf("unexpected answers: %#v", msg.answers)
	}
}

func TestServeAnswersInstanceQueries(t *testing.T) {
	const service = "_hap._tcp.local."
	conn := &dnsTestPackets{}
	for _, q := range []dnsQuestion{
		{name: "Camera." + service, typ: dnsTypeTXT, class: dnsClassIN},
		{name: "Camera." + service, typ: dnsTypeSRV, class: dnsClassIN | classUnicastResponse},
		{name: "Camera." + service, typ: dnsTypeANY, class: dnsClassIN},
		{name: "Other." + service, typ: dnsTypeTXT, class: dnsClassIN},
		{name: service, typ: dnsTypeTXT, class: dnsClassIN},
	} {
		msg := dnsMessage{questions: []dnsQuestion{q}}
		packet, err := msg.pack()
		if err != nil {
			t.Fatal(err)
		}
		conn.incoming = append(conn.incoming, packet)
	}
	browser := Browser{
		Service: strings.TrimSuffix(service, "."),
		Recv:    conn,
		Sends:   []net.PacketConn{conn},
		Nets:    []*net.IPNet{{IP: net.IPv4(192, 0, 2, 10), Mask: net.CIDRMask(24, 32)}},
	}
	entry := &ServiceEntry{Name: "Camera", Port: 80, Info: map[string]string{"c#": "8"}}
	if err := browser.Serve([]*ServiceEntry{entry}); err != nil {
		t.Fatal(err)
	}
	// TXT, SRV (QU) and ANY for our instance are answered; unknown instance and TXT for the service are not
	if len(conn.outgoing) != 3 {
		t.Fatalf("got %d responses, want 3", len(conn.outgoing))
	}
	for i, packet := range conn.outgoing {
		if !strings.Contains(string(packet), "c#=8") {
			t.Fatalf("response %d has no TXT with c#=8", i)
		}
	}
}

func TestAnnounce(t *testing.T) {
	conn := &dnsTestPackets{}
	browser := Browser{
		Service: "_hap._tcp.local",
		Sends:   []net.PacketConn{conn},
		Nets:    []*net.IPNet{{IP: net.IPv4(192, 0, 2, 10), Mask: net.CIDRMask(24, 32)}},
	}
	entry := &ServiceEntry{Name: "Camera", Port: 80, Info: map[string]string{"c#": "8"}}
	browser.Announce([]*ServiceEntry{entry}, 0)
	if len(conn.outgoing) != 2 {
		t.Fatalf("got %d announcements, want 2", len(conn.outgoing))
	}
	msg, err := unpackDNSMessage(conn.outgoing[0])
	if err != nil {
		t.Fatal(err)
	}
	if msg.flags&dnsFlagQR == 0 || len(msg.answers)+len(msg.extra) < 4 {
		t.Fatalf("announcement is not a full response: flags=%x records=%d", msg.flags, len(msg.answers)+len(msg.extra))
	}
	if !strings.Contains(string(conn.outgoing[0]), "c#=8") || !strings.Contains(string(conn.outgoing[0]), string(net.IPv4(192, 0, 2, 10).To4())) {
		t.Fatal("announcement misses TXT or A record")
	}
}
