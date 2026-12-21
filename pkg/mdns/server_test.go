package mdns

import (
	"encoding/hex"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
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

func TestServeAnswersLegacyQuery(t *testing.T) {
	listen := func() net.PacketConn {
		conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	recv, send, client := listen(), listen(), listen()

	browser := Browser{
		Service: ServiceHAP,
		Recv:    recv,
		Sends:   []net.PacketConn{send},
		Nets:    []*net.IPNet{{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)}},
	}
	go func() { _ = browser.Serve([]*ServiceEntry{{Name: "Camera", Port: 80}}) }()

	question := dnsQuestion{name: ServiceHAP, typ: dnsTypePTR, class: dnsClassIN}
	req := dnsMessage{id: 0x1234, questions: []dnsQuestion{question}}
	query, err := req.pack()
	if err != nil {
		t.Fatal(err)
	}
	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, mdnsReceiveSize)

	for _, conn := range []net.PacketConn{recv, send} {
		if _, err = client.WriteTo(query, conn.LocalAddr()); err != nil {
			t.Fatal(err)
		}
		n, addr, err := client.ReadFrom(buf)
		if err != nil {
			t.Fatal(err)
		}
		if addr.String() != conn.LocalAddr().String() {
			t.Fatalf("answer from %s, want %s", addr, conn.LocalAddr())
		}
		msg, err := unpackDNSMessage(buf[:n])
		if err != nil {
			t.Fatal(err)
		}
		if msg.id != req.id || !slices.Equal(msg.questions, req.questions) {
			t.Fatalf("answer has ID %#x and questions %v", msg.id, msg.questions)
		}
		if len(msg.answers) != 1 || msg.answers[0].ptr != "Camera."+ServiceHAP {
			t.Fatalf("unexpected answers: %#v", msg.answers)
		}
		for _, record := range slices.Concat(msg.answers, msg.extra) {
			if record.class != dnsClassIN || record.ttl > 10 {
				t.Fatalf("not a legacy unicast record: %#v", record)
			}
		}
	}
}

func TestServeReplyAddress(t *testing.T) {
	query, err := packDNSQuery(ServiceHAP)
	if err != nil {
		t.Fatal(err)
	}
	recv := &dnsTestPackets{incoming: [][]byte{query}}
	send := &dnsTestPackets{incoming: [][]byte{query}}
	browser := Browser{
		Recv:  recv,
		Sends: []net.PacketConn{send},
		Nets:  []*net.IPNet{{IP: net.IPv4(192, 0, 2, 10), Mask: net.CIDRMask(24, 32)}},
	}
	entries := []*ServiceEntry{{Name: "Camera", Port: 80}}
	browser.serveConn(recv, ServiceHAP, nil, entries)
	browser.serveConn(send, ServiceHAP, nil, entries)

	// Both queries come from port 5353: one to the group, one direct.
	want := []string{MulticastAddr.String(), "192.0.2.20:5353"}
	var got []string
	for _, addr := range send.remotes {
		got = append(got, addr.String())
	}
	if !slices.Equal(got, want) || len(recv.remotes) != 0 {
		t.Fatalf("replies to %q and %v from Recv, want %q", got, recv.remotes, want)
	}
}
