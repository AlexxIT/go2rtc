package mdns

import (
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDiscovery(t *testing.T) {
	onentry := func(entry *ServiceEntry) bool {
		return true
	}
	err := Discovery(ServiceHAP, onentry)
	//err := Discovery("_ewelink._tcp.local.", time.Second, onentry)
	// err := Discovery("_googlecast._tcp.local.", time.Second, onentry)
	require.Nil(t, err)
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

func TestBrowseCompletesPreviouslyIncompleteEntry(t *testing.T) {
	incomplete := dnsMessage{
		flags: dnsFlagQR,
		answers: []dnsRecord{{
			name: ServiceHAP, typ: dnsTypePTR, class: dnsClassIN, ptr: "Camera." + ServiceHAP,
		}},
	}
	complete := dnsMessage{flags: dnsFlagQR}
	appendEntry(&complete, &ServiceEntry{Name: "Camera", Port: 80}, ServiceHAP, net.IPv4(192, 0, 2, 10))

	conn := &dnsTestPackets{writeErr: net.ErrClosed}
	for _, msg := range []*dnsMessage{&incomplete, &complete} {
		packet, err := msg.pack()
		if err != nil {
			t.Fatal(err)
		}
		conn.incoming = append(conn.incoming, packet)
	}
	browser := Browser{Service: ServiceHAP, Recv: conn, Sends: []net.PacketConn{conn}}

	var entries []*ServiceEntry
	if err := browser.Browse(func(entry *ServiceEntry) bool {
		entries = append(entries, entry)
		return entry.Complete()
	}); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want an incomplete and a complete entry", len(entries))
	}
	if entry := entries[0]; entry.Name != "Camera" || entry.Complete() {
		t.Fatalf("first entry = %v, want incomplete Camera", entry)
	}
	if entry := entries[1]; entry.Name != "Camera" || !entry.Complete() || entry.Addr() != "192.0.2.10:80" {
		t.Fatalf("second entry = %v, want complete Camera at 192.0.2.10:80", entry)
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
