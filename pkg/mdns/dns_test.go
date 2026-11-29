package mdns

import (
	"encoding/hex"
	"net"
	"testing"
)

// This packet was produced by github.com/miekg/dns v1.1.73 for the same
// response built in TestPackDNSMessage. Keeping it as a wire fixture lets us
// check compatibility without adding miekg/dns back to the module.
const miekgResponseHex = "000084000000000100000003045f686170045f746370056c6f63616c00000c00010000119400180643616d657261045f686170045f746370056c6f63616c000643616d657261045f686170045f746370056c6f63616c00001080010000119400050469643d310643616d657261045f686170045f746370056c6f63616c00002180010000007800140000000000500643616d657261056c6f63616c000643616d657261056c6f63616c0000018001000000780004c000020a"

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
	// The PTR target reuses the owner suffix with a DNS compression pointer.
	const packetHex = "000084000000000100000000045f686170045f746370056c6f63616c00000c00010000119400090643616d657261c00c"
	msg, err := unpackDNSMessage(decodeDNSFixture(t, packetHex))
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
	tests := map[string]string{
		"short header":       "0000",
		"truncated question": "000000000001000000000000045f686170",
		"compression loop":   "000000000001000000000000c00c000c0001",
	}
	for name, packetHex := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := unpackDNSMessage(decodeDNSFixture(t, packetHex)); err == nil {
				t.Fatal("unpackDNSMessage succeeded for malformed packet")
			}
		})
	}
}

func decodeDNSFixture(t *testing.T, value string) []byte {
	t.Helper()
	packet, err := hex.DecodeString(value)
	if err != nil {
		t.Fatalf("invalid DNS fixture: %v", err)
	}
	return packet
}
