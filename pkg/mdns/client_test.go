package mdns

import (
	"net"
	"slices"
	"strconv"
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
		answers: []dnsRecord{{name: "_HAP._TCP.LOCAL.", typ: dnsTypePTR, ttl: 4500, ptr: instance}},
		authority: []dnsRecord{
			{name: "CAMÉRA\\. PORCH\\. GARAGE._HAP._TCP.LOCAL.", typ: dnsTypeTXT, ttl: 4500, txt: []string{"id=wrong"}},
			{name: relatedName, typ: dnsTypeTXT, ttl: 4500},
		},
		extra: []dnsRecord{
			{name: relatedName, typ: dnsTypeSRV, ttl: 120, port: 80, target: "camera.local."},
			{name: "CAMERA.LOCAL.", typ: dnsTypeA, ttl: 120, ip: net.IPv4(192, 0, 2, 10)},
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
		name: ServiceHAP, typ: dnsTypePTR, class: dnsClassIN, ttl: 4500, ptr: "DOORBELL." + ServiceHAP,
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
			name: ServiceHAP, typ: dnsTypePTR, class: dnsClassIN, ttl: 4500, ptr: "Camera." + ServiceHAP,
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

func TestBrowseFiltersRecordsAndReadsLargeResponse(t *testing.T) {
	stale := &ServiceEntry{Name: "Camera", Port: 81, Info: map[string]string{"id": "stale"}}
	// The stale address matches the sender, so it would otherwise be preferred.
	staleIP := net.IPv4(192, 0, 2, 20)
	query := dnsMessage{questions: []dnsQuestion{{name: ServiceHAP, typ: dnsTypePTR, class: dnsClassIN}}}
	appendEntry(&query, stale, ServiceHAP, staleIP)

	goodbye := dnsMessage{flags: dnsFlagQR}
	appendEntry(&goodbye, stale, ServiceHAP, staleIP)
	goodbye.answers[0].ttl = 0
	for i := range goodbye.extra {
		goodbye.extra[i].ttl = 0
	}

	response := dnsMessage{flags: dnsFlagQR}
	live := &ServiceEntry{Name: "Camera", Port: 80, Info: map[string]string{"id": "live"}}
	appendEntry(&response, live, ServiceHAP, net.IPv4(192, 0, 2, 10))
	padding := strings.Repeat("x", 240)
	for i := range 32 {
		response.extra[0].txt = append(response.extra[0].txt, "padding"+strconv.Itoa(i)+"="+padding)
	}
	response.extra = slices.Concat(goodbye.extra, response.extra)

	conn := &dnsTestPackets{writeErr: net.ErrClosed}
	for _, msg := range []*dnsMessage{&query, &goodbye, &response} {
		packet, err := msg.pack()
		if err != nil {
			t.Fatal(err)
		}
		if msg == &response && len(packet) <= 1500 {
			t.Fatalf("response is only %d bytes", len(packet))
		}
		conn.incoming = append(conn.incoming, packet)
	}
	browser := Browser{Service: ServiceHAP, Recv: conn, Sends: []net.PacketConn{conn}}

	var entries []*ServiceEntry
	if err := browser.Browse(func(entry *ServiceEntry) bool {
		entries = append(entries, entry)
		return false
	}); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want one live entry", len(entries))
	}
	entry := entries[0]
	if !entry.Complete() || entry.Name != "Camera" || entry.Addr() != "192.0.2.10:80" ||
		entry.Info["id"] != "live" || entry.Info["padding31"] != padding {
		t.Fatalf("unexpected entry: name=%q addr=%q id=%q", entry.Name, entry.Addr(), entry.Info["id"])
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

func TestServiceEntryAddr(t *testing.T) {
	entry := &ServiceEntry{IP: net.ParseIP("192.168.1.50"), Port: 51826}
	require.Equal(t, "192.168.1.50:51826", entry.Addr())

	// IPv6 addresses need brackets to be dialable
	entry = &ServiceEntry{IP: net.ParseIP("fd00::60"), Port: 51827}
	require.Equal(t, "[fd00::60]:51827", entry.Addr())
}
