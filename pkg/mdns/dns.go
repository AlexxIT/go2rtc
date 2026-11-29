package mdns

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
)

const (
	dnsTypeA   = 1
	dnsTypePTR = 12
	dnsTypeTXT = 16
	dnsTypeSRV = 33
	dnsClassIN = 1
)

const (
	dnsFlagQR = 1 << 15 // Message is a response.
	dnsFlagAA = 1 << 10 // Response is authoritative.
)

type dnsQuestion struct {
	name  string
	typ   uint16
	class uint16
}

// dnsRecord stores the fields needed by the mDNS records this package uses.
// Unrecognized record types retain their header but their data is ignored.
type dnsRecord struct {
	name   string
	typ    uint16
	class  uint16
	ttl    uint32
	ptr    string
	txt    []string
	port   uint16
	target string
	ip     net.IP
}

type dnsMessage struct {
	flags     uint16
	questions []dnsQuestion
	answers   []dnsRecord
	authority []dnsRecord
	extra     []dnsRecord
}

// packDNSQuery builds a PTR query for a service name.
func packDNSQuery(name string) ([]byte, error) {
	msg := dnsMessage{
		questions: []dnsQuestion{{
			name:  name,
			typ:   dnsTypePTR,
			class: dnsClassIN,
		}},
	}
	return msg.pack()
}

// pack writes a DNS header followed by questions and resource records.
func (msg *dnsMessage) pack() ([]byte, error) {
	// The 12-byte DNS header contains flags and the number of items in each
	// section. The identifier remains zero, as expected for mDNS packets.
	buf := make([]byte, 12)
	binary.BigEndian.PutUint16(buf[2:4], msg.flags)
	binary.BigEndian.PutUint16(buf[4:6], uint16(len(msg.questions)))
	binary.BigEndian.PutUint16(buf[6:8], uint16(len(msg.answers)))
	binary.BigEndian.PutUint16(buf[8:10], uint16(len(msg.authority)))
	binary.BigEndian.PutUint16(buf[10:12], uint16(len(msg.extra)))

	var err error
	for _, question := range msg.questions {
		buf, err = appendDNSName(buf, question.name)
		if err != nil {
			return nil, err
		}
		buf = binary.BigEndian.AppendUint16(buf, question.typ)
		buf = binary.BigEndian.AppendUint16(buf, question.class)
	}

	for _, section := range [][]dnsRecord{msg.answers, msg.authority, msg.extra} {
		for _, record := range section {
			buf, err = appendDNSRecord(buf, record)
			if err != nil {
				return nil, err
			}
		}
	}

	return buf, nil
}

// appendDNSName writes a domain name as length-prefixed labels followed by a
// zero byte. Names may be passed with or without their final dot.
func appendDNSName(buf []byte, name string) ([]byte, error) {
	name = strings.TrimSuffix(name, ".")
	if name == "" {
		return append(buf, 0), nil
	}

	for label := range strings.SplitSeq(name, ".") {
		if len(label) == 0 || len(label) > 63 {
			return nil, fmt.Errorf("invalid DNS label %q", label)
		}
		buf = append(buf, byte(len(label)))
		buf = append(buf, label...)
	}

	return append(buf, 0), nil
}

// appendDNSRecord writes the common resource-record header and the supported
// RDATA format. The RDLENGTH field is filled after the data has been encoded.
func appendDNSRecord(buf []byte, record dnsRecord) ([]byte, error) {
	var err error
	buf, err = appendDNSName(buf, record.name)
	if err != nil {
		return nil, err
	}

	buf = binary.BigEndian.AppendUint16(buf, record.typ)
	buf = binary.BigEndian.AppendUint16(buf, record.class)
	buf = binary.BigEndian.AppendUint32(buf, record.ttl)

	rdlengthOffset := len(buf)
	buf = append(buf, 0, 0)
	rdataOffset := len(buf)

	switch record.typ {
	case dnsTypePTR:
		buf, err = appendDNSName(buf, record.ptr)
	case dnsTypeTXT:
		for _, value := range record.txt {
			if len(value) > 255 {
				return nil, errors.New("DNS TXT string exceeds 255 bytes")
			}
			buf = append(buf, byte(len(value)))
			buf = append(buf, value...)
		}
	case dnsTypeSRV:
		// This service uses zero priority and weight for every SRV record.
		buf = binary.BigEndian.AppendUint16(buf, 0)
		buf = binary.BigEndian.AppendUint16(buf, 0)
		buf = binary.BigEndian.AppendUint16(buf, record.port)
		buf, err = appendDNSName(buf, record.target)
	case dnsTypeA:
		ip := record.ip.To4()
		if ip == nil {
			return nil, errors.New("invalid IPv4 address in DNS A record")
		}
		buf = append(buf, ip...)
	default:
		return nil, fmt.Errorf("unsupported DNS record type %d", record.typ)
	}
	if err != nil {
		return nil, err
	}

	rdataLength := len(buf) - rdataOffset
	if rdataLength > 65535 {
		return nil, errors.New("DNS record data too large")
	}

	binary.BigEndian.PutUint16(buf[rdlengthOffset:rdlengthOffset+2], uint16(rdataLength))

	return buf, nil
}

// unpackDNSMessage decodes the DNS header, questions, and all three record
// sections. Record data is decoded only for types used by the mDNS package.
func unpackDNSMessage(packet []byte) (*dnsMessage, error) {
	if len(packet) < 12 {
		return nil, errors.New("short DNS message")
	}

	msg := &dnsMessage{
		flags: binary.BigEndian.Uint16(packet[2:4]),
	}
	counts := [4]uint16{
		binary.BigEndian.Uint16(packet[4:6]),   // questions
		binary.BigEndian.Uint16(packet[6:8]),   // answers
		binary.BigEndian.Uint16(packet[8:10]),  // authority records
		binary.BigEndian.Uint16(packet[10:12]), // additional records
	}
	pos := 12

	for range counts[0] {
		name, next, err := readDNSName(packet, pos, 0)
		if err != nil {
			return nil, err
		}
		pos = next
		if pos+4 > len(packet) {
			return nil, errors.New("truncated DNS question")
		}

		msg.questions = append(msg.questions, dnsQuestion{
			name:  name,
			typ:   binary.BigEndian.Uint16(packet[pos : pos+2]),
			class: binary.BigEndian.Uint16(packet[pos+2 : pos+4]),
		})
		pos += 4
	}

	var err error
	msg.answers, pos, err = readDNSRecords(packet, pos, counts[1])
	if err != nil {
		return nil, err
	}
	msg.authority, pos, err = readDNSRecords(packet, pos, counts[2])
	if err != nil {
		return nil, err
	}
	msg.extra, _, err = readDNSRecords(packet, pos, counts[3])
	if err != nil {
		return nil, err
	}

	return msg, nil
}

// readDNSRecords reads count resource records from one DNS message section.
func readDNSRecords(packet []byte, pos int, count uint16) ([]dnsRecord, int, error) {
	records := make([]dnsRecord, 0, count)
	for range count {
		record, next, err := readDNSRecord(packet, pos)
		if err != nil {
			return nil, 0, err
		}
		records = append(records, record)
		pos = next
	}
	return records, pos, nil
}

// readDNSName decodes a possibly compressed DNS name. DNS compression uses
// two-byte pointers into the packet; end tracks where the encoded name ends at
// the original position, independently of where a pointer target ends.
func readDNSName(packet []byte, pos, depth int) (string, int, error) {
	if depth > 20 || pos >= len(packet) {
		return "", 0, errors.New("invalid DNS name")
	}

	var labels []string
	end := -1
	for {
		if pos >= len(packet) {
			return "", 0, errors.New("truncated DNS name")
		}

		length := int(packet[pos])
		if length&0xc0 == 0xc0 {
			if pos+1 >= len(packet) {
				return "", 0, errors.New("truncated DNS pointer")
			}

			pointer := (length&0x3f)<<8 | int(packet[pos+1])
			if pointer >= len(packet) {
				return "", 0, errors.New("invalid DNS pointer")
			}
			if end < 0 {
				end = pos + 2
			}

			suffix, _, err := readDNSName(packet, pointer, depth+1)
			if err != nil {
				return "", 0, err
			}
			if suffix != "." {
				labels = append(labels, strings.Split(strings.TrimSuffix(suffix, "."), ".")...)
			}
			break
		}

		pos++
		if length == 0 {
			if end < 0 {
				end = pos
			}
			break
		}
		if length&0xc0 != 0 || pos+length > len(packet) {
			return "", 0, errors.New("invalid DNS label")
		}

		labels = append(labels, string(packet[pos:pos+length]))
		pos += length
	}

	return strings.Join(labels, ".") + ".", end, nil
}

// readDNSRecord decodes a record header and the RDATA fields supported by
// mDNS discovery. Unknown RDATA is skipped using its declared length.
func readDNSRecord(packet []byte, pos int) (dnsRecord, int, error) {
	var record dnsRecord
	name, next, err := readDNSName(packet, pos, 0)
	if err != nil {
		return record, 0, err
	}
	pos = next
	if pos+10 > len(packet) {
		return record, 0, errors.New("truncated DNS record header")
	}

	record.name = name
	record.typ = binary.BigEndian.Uint16(packet[pos : pos+2])
	record.class = binary.BigEndian.Uint16(packet[pos+2 : pos+4])
	record.ttl = binary.BigEndian.Uint32(packet[pos+4 : pos+8])
	rdataLength := int(binary.BigEndian.Uint16(packet[pos+8 : pos+10]))
	pos += 10
	end := pos + rdataLength
	if end > len(packet) {
		return record, 0, errors.New("truncated DNS record data")
	}

	switch record.typ {
	case dnsTypePTR:
		record.ptr, _, err = readDNSName(packet, pos, 0)
	case dnsTypeTXT:
		for pos < end {
			length := int(packet[pos])
			pos++
			if pos+length > end {
				return record, 0, errors.New("truncated DNS TXT string")
			}
			record.txt = append(record.txt, string(packet[pos:pos+length]))
			pos += length
		}
	case dnsTypeSRV:
		if rdataLength < 6 {
			return record, 0, errors.New("short DNS SRV record")
		}
		record.port = binary.BigEndian.Uint16(packet[pos+4 : pos+6])
		record.target, _, err = readDNSName(packet, pos+6, 0)
	case dnsTypeA:
		if rdataLength != net.IPv4len {
			return record, 0, errors.New("invalid DNS A record")
		}
		record.ip = net.IP(packet[pos:end])
	}
	if err != nil {
		return record, 0, err
	}

	return record, end, nil
}
