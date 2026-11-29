package mdns

import (
	"encoding/binary"
	"encoding/hex"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

// This packet was produced by github.com/miekg/dns v1.1.73 for the same
// response built in TestPackDNSMessage. Keeping it as a wire fixture lets us
// check compatibility without adding miekg/dns back to the module.
const miekgResponseHex = "000084000000000100000003045f686170045f746370056c6f63616c00000c00010000119400180643616d657261045f686170045f746370056c6f63616c000643616d657261045f686170045f746370056c6f63616c00001080010000119400050469643d310643616d657261045f686170045f746370056c6f63616c00002180010000007800140000000000500643616d657261056c6f63616c000643616d657261056c6f63616c0000018001000000780004c000020a"

// The PTR target reuses the owner suffix with a DNS compression pointer.
const compressedPTRHex = "000084000000000100000000045f686170045f746370056c6f63616c00000c00010000119400090643616d657261c00c"

var malformedDNSFixtures = map[string]string{
	"impossible counts":  "000000000000ffffffffffff",
	"short header":       "0000",
	"truncated question": "000000000001000000000000045f686170",
	"compression loop":   "000000000001000000000000c00c000c0001",
}

func TestPackDNSQuery(t *testing.T) {
	got, err := packDNSQuery(ServiceHAP)
	if err != nil {
		t.Fatal(err)
	}

	const wantHex = "000000000001000000000000045f686170045f746370056c6f63616c00000c0001"
	if gotHex := hex.EncodeToString(got); gotHex != wantHex {
		t.Fatalf("packed query differs from wire fixture:\n got %s\nwant %s", gotHex, wantHex)
	}
}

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

func TestUnpackDNSMessageMiekgResponse(t *testing.T) {
	packet := decodeDNSFixture(t, miekgResponseHex)
	msg, err := unpackDNSMessage(packet)
	if err != nil {
		t.Fatal(err)
	}

	if msg.flags != dnsFlagQR|dnsFlagAA {
		t.Fatalf("unexpected flags: %#04x", msg.flags)
	}
	if len(msg.answers) != 1 || len(msg.extra) != 3 {
		t.Fatalf("unexpected record counts: answers=%d extra=%d", len(msg.answers), len(msg.extra))
	}

	ptr := msg.answers[0]
	if ptr.typ != dnsTypePTR || ptr.name != ServiceHAP || ptr.ptr != "Camera."+ServiceHAP {
		t.Fatalf("unexpected PTR record: %#v", ptr)
	}

	txt, srv, address := msg.extra[0], msg.extra[1], msg.extra[2]
	if txt.typ != dnsTypeTXT || txt.name != "Camera."+ServiceHAP || len(txt.txt) != 1 || txt.txt[0] != "id=1" {
		t.Fatalf("unexpected TXT record: %#v", txt)
	}
	if srv.typ != dnsTypeSRV || srv.port != 80 || srv.target != "Camera.local." {
		t.Fatalf("unexpected SRV record: %#v", srv)
	}
	if address.typ != dnsTypeA || !address.ip.Equal(net.IPv4(192, 0, 2, 10)) {
		t.Fatalf("unexpected A record: %#v", address)
	}
}

func TestUnpackDNSMessageCompressedPTR(t *testing.T) {
	msg, err := unpackDNSMessage(decodeDNSFixture(t, compressedPTRHex))
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.answers) != 1 {
		t.Fatalf("got %d answers, want 1", len(msg.answers))
	}
	if got, want := msg.answers[0].ptr, "Camera."+ServiceHAP; got != want {
		t.Fatalf("PTR target = %q, want %q", got, want)
	}
}

func TestUnpackDNSMessageRejectsMalformedPackets(t *testing.T) {
	for name, packetHex := range malformedDNSFixtures {
		t.Run(name, func(t *testing.T) {
			if _, err := unpackDNSMessage(decodeDNSFixture(t, packetHex)); err == nil {
				t.Fatal("unpackDNSMessage succeeded for malformed packet")
			}
		})
	}
}

func FuzzUnpackDNSMessage(f *testing.F) {
	query, err := packDNSQuery(ServiceHAP)
	if err != nil {
		f.Fatal(err)
	}
	response := decodeDNSFixture(f, miekgResponseHex)
	f.Add(query)
	f.Add(response)
	f.Add(decodeDNSFixture(f, compressedPTRHex))
	f.Add(response[:len(response)-1])
	for _, packetHex := range malformedDNSFixtures {
		f.Add(decodeDNSFixture(f, packetHex))
	}

	f.Fuzz(func(_ *testing.T, packet []byte) {
		_, _ = unpackDNSMessage(packet)
	})
}

func TestDNSNameEncoding(t *testing.T) {
	maxName := strings.Repeat(strings.Repeat("a", 63)+".", 3) + strings.Repeat("b", 61) + "."
	maxEscapedName := strings.Repeat(strings.Repeat("\\.", 63)+".", 3) + strings.Repeat("\\\\", 61) + "."
	for _, tt := range []struct{ name, want string }{
		{".", "."},
		{"Camera", "Camera."},
		{"Camera\\.1 \\\\ test.", "Camera\\.1 \\\\ test."},
		{"Camera\\.", "Camera\\.."},
		{"Camera\\\\.", "Camera\\\\."},
		{maxName, maxName},
		{maxEscapedName, maxEscapedName},
	} {
		packet, err := appendDNSName(nil, tt.name)
		if err != nil {
			t.Fatal(err)
		}
		got, next, err := readDNSName(packet, 0)
		if err != nil || got != tt.want || next != len(packet) {
			t.Fatalf("readDNSName(%q) = %q, %d, %v, want %q, %d, nil", tt.name, got, next, err, tt.want, len(packet))
		}
		if got := absoluteDNSName(tt.name); got != tt.want {
			t.Fatalf("absoluteDNSName(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}
	for _, name := range []string{maxName + "a.", strings.Repeat("a", 64), "a..b.", "a\\"} {
		if _, err := appendDNSName(nil, name); err == nil {
			t.Fatalf("accepted invalid name %q", name)
		}
	}

	packet, err := appendDNSName(nil, maxName)
	if err != nil || len(packet) != 255 {
		t.Fatalf("maximum name encoded as %d bytes: %v", len(packet), err)
	}
	pos := len(packet)
	packet = append(packet, 1, 'x', 0xc0, 0)
	if _, _, err := readDNSName(packet, pos); err == nil {
		t.Fatal("accepted a compressed name exceeding the expanded size limit")
	}
}

func TestDNSNameCompression(t *testing.T) {
	packet := []byte{1, 'a', 0}
	pos := 0
	for range 24 {
		target := pos
		pos = len(packet)
		packet = append(packet, 0xc0, byte(target))
	}
	name, next, err := readDNSName(packet, pos)
	if err != nil || name != "a." || next != len(packet) {
		t.Fatalf("readDNSName = %q, %d, %v", name, next, err)
	}

	// The referenced label's length extends into the pointer itself.
	packet = []byte{2, 'a', 0xc0, 0}
	if _, _, err := readDNSName(packet, 2); err == nil {
		t.Fatal("accepted an overlapping compression pointer")
	}
}

func TestDNSRecordNameLength(t *testing.T) {
	for _, typ := range []uint16{dnsTypePTR, dnsTypeSRV} {
		packet := []byte{1, 'a', 0} // Earlier name shared by the compressed target.
		pos := len(packet)
		packet = append(packet, 0) // Root owner.
		packet = binary.BigEndian.AppendUint16(packet, typ)
		packet = append(packet, make([]byte, 6)...)
		lengthOffset := len(packet)
		packet = append(packet, 0, 0)
		dataOffset := len(packet)
		if typ == dnsTypeSRV {
			packet = append(packet, 0, 0, 0, 0, 0, 80)
		}
		packet = append(packet, 0xc0, 0)
		end := len(packet)
		packet = append(packet, 0) // Leave a byte after the encoded target.

		for _, delta := range []int{-1, 0, 1} {
			binary.BigEndian.PutUint16(packet[lengthOffset:], uint16(end-dataOffset+delta))
			record, next, err := readDNSRecord(packet, pos)
			if delta != 0 {
				if err == nil {
					t.Fatalf("type %d accepted RDLENGTH with offset %+d", typ, delta)
				}
				continue
			}
			if err != nil || next != end || (typ == dnsTypePTR && record.ptr != "a.") ||
				(typ == dnsTypeSRV && (record.target != "a." || record.port != 80)) {
				t.Fatalf("type %d decoded as %#v, %d, %v", typ, record, next, err)
			}
		}
	}
}

func TestDNSPackLimits(t *testing.T) {
	msg := dnsMessage{questions: make([]dnsQuestion, 1<<16)}
	if _, err := msg.pack(); err == nil {
		t.Fatal("accepted a section count that overflows the DNS header")
	}

	record := dnsRecord{typ: dnsTypeTXT, txt: make([]string, 256)}
	value := strings.Repeat("a", 255)
	for i := range record.txt {
		record.txt[i] = value
	}
	if _, err := appendDNSRecord(nil, record); err == nil {
		t.Fatal("accepted TXT data that overflows RDLENGTH")
	}
}

func TestUnpackServiceEntry(t *testing.T) {
	const name = "Caméra. Porch. Garage"
	const instance = "Caméra\\. Porch\\. Garage." + ServiceHAP
	const relatedName = "CAMéRA\\. PORCH\\. GARAGE._HAP._TCP.LOCAL."
	msg := dnsMessage{
		answers: []dnsRecord{{name: "_HAP._TCP.LOCAL.", typ: dnsTypePTR, ptr: instance}},
		authority: []dnsRecord{
			{name: "CAMÉRA\\. PORCH\\. GARAGE._HAP._TCP.LOCAL.", typ: dnsTypeTXT, txt: []string{"id=wrong"}},
			{name: relatedName, typ: dnsTypeTXT},
		},
		extra: []dnsRecord{
			{name: relatedName, typ: dnsTypeSRV, port: 80, target: "camera.local."},
			{name: "CAMERA.LOCAL.", typ: dnsTypeA, ip: net.IPv4(192, 0, 2, 10)},
		},
	}
	packet, err := msg.pack()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := unpackDNSMessage(packet)
	if err != nil {
		t.Fatal(err)
	}
	clear(packet) // The discovery loop reuses the packet buffer.
	if len(parsed.authority) != 2 {
		t.Fatalf("got %d authority records, want 2", len(parsed.authority))
	}
	if txt := parsed.authority[1].txt; len(txt) != 1 || txt[0] != "" {
		t.Fatalf("empty TXT record decoded as %#v", txt)
	}
	if len(parsed.answers) != 1 {
		t.Fatalf("got %d answers, want 1", len(parsed.answers))
	}
	ptr := parsed.answers[0].ptr
	if ptr != instance {
		t.Fatalf("PTR = %q, want %q", ptr, instance)
	}
	entry := newServiceEntry(parsed, ptr, nil)
	if !entry.Complete() || entry.Name != name ||
		len(entry.Info) != 0 || !entry.IP.Equal(net.IPv4(192, 0, 2, 10)) {
		t.Fatalf("unexpected entry: %v", entry)
	}
}

func TestBrowseDeduplicatesPTRTargets(t *testing.T) {
	cameraIP := net.IPv4(192, 0, 2, 10)
	camera := &ServiceEntry{Name: "Camera", Port: 80}
	doorbellIP := net.IPv4(192, 0, 2, 11)
	doorbell := &ServiceEntry{Name: "Doorbell", Port: 81}

	first := dnsMessage{flags: dnsFlagQR}
	appendEntry(&first, camera, ServiceHAP, cameraIP)
	mixed := dnsMessage{flags: dnsFlagQR}
	appendEntry(&mixed, &ServiceEntry{Name: "CAMERA", Port: 80}, "_HAP._TCP.LOCAL.", cameraIP)
	appendEntry(&mixed, &ServiceEntry{Name: "Printer", Port: 631}, "_ipp._tcp.local.", cameraIP)
	appendEntry(&mixed, doorbell, "_Hap._Tcp.Local.", doorbellIP)
	mixed.answers = append(mixed.answers, dnsRecord{
		name: ServiceHAP, typ: dnsTypePTR, class: dnsClassIN, ptr: "DOORBELL." + ServiceHAP,
	})
	appendEntry(&mixed, &ServiceEntry{Name: "Backyard", Port: 82}, ServiceHAP, net.IPv4(192, 0, 2, 12))
	repeated := dnsMessage{flags: dnsFlagQR}
	appendEntry(&repeated, &ServiceEntry{Name: "DOORBELL", Port: 81}, ServiceHAP, doorbellIP)

	conn := &dnsTestPackets{writeErr: net.ErrClosed}
	for _, msg := range []*dnsMessage{&first, &mixed, &repeated} {
		packet, err := msg.pack()
		if err != nil {
			t.Fatal(err)
		}
		conn.incoming = append(conn.incoming, packet)
	}
	browser := Browser{
		Service: strings.TrimSuffix(ServiceHAP, "."),
		Recv:    conn,
		Sends:   []net.PacketConn{conn},
	}
	var got []string
	if err := browser.Browse(func(entry *ServiceEntry) bool {
		if !entry.Complete() {
			t.Errorf("incomplete entry: %v", entry)
		}
		got = append(got, entry.Name+" "+entry.Addr())
		return false
	}); err != nil {
		t.Fatal(err)
	}
	want := []string{"Camera 192.0.2.10:80", "Doorbell 192.0.2.11:81", "Backyard 192.0.2.12:82"}
	if !slices.Equal(got, want) {
		t.Fatalf("discovered %q, want %q", got, want)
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

type dnsTestPackets struct {
	net.PacketConn
	incoming [][]byte
	outgoing [][]byte
	writeErr error
}

func (c *dnsTestPackets) ReadFrom(buf []byte) (int, net.Addr, error) {
	if len(c.incoming) == 0 {
		return 0, nil, net.ErrClosed
	}
	n := copy(buf, c.incoming[0])
	c.incoming = c.incoming[1:]
	return n, &net.UDPAddr{IP: net.IPv4(192, 0, 2, 20), Port: 5353}, nil
}

func (c *dnsTestPackets) WriteTo(buf []byte, _ net.Addr) (int, error) {
	if c.writeErr != nil {
		return 0, c.writeErr
	}
	c.outgoing = append(c.outgoing, append([]byte(nil), buf...))
	return len(buf), nil
}

func (c *dnsTestPackets) SetDeadline(time.Time) error { return nil }

func decodeDNSFixture(t testing.TB, value string) []byte {
	t.Helper()
	packet, err := hex.DecodeString(value)
	if err != nil {
		t.Fatalf("invalid DNS fixture: %v", err)
	}
	return packet
}
