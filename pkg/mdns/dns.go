package mdns

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"slices"
	"strings"
)

// DNS name limits and wire layout are defined in RFC 1035, Sections 3.1 and 4.1.1-4.1.3.
const (
	dnsHeaderSize   = 12
	dnsQuestionSize = 4  // Fixed fields following the name.
	dnsRecordSize   = 10 // Fixed fields following the name.
	dnsMaxLabelSize = 63
	dnsMaxNameSize  = 255 // Expanded wire name, including label lengths and the root byte.
)

const (
	dnsTypeA   = 1  // RFC 1035, Section 3.4.1.
	dnsTypePTR = 12 // RFC 1035, Section 3.3.12.
	dnsTypeTXT = 16 // RFC 1035, Section 3.3.14.
	dnsTypeSRV = 33 // RFC 2782, "The format of the SRV RR".
	dnsClassIN = 1  // RFC 1035, Section 3.2.4.
)

const (
	dnsFlagQR = 1 << 15 // Response bit (RFC 6762, Section 18.2).
	dnsFlagAA = 1 << 10 // Authoritative answer bit (RFC 6762, Section 18.4).
)

type dnsQuestion struct {
	name  string
	typ   uint16
	class uint16 // Includes the unicast-response bit (RFC 6762, Section 18.12).
}

// dnsRecord stores the fields needed by the mDNS records this package uses.
// Unrecognized record types retain their header but their data is ignored.
type dnsRecord struct {
	name   string
	typ    uint16
	class  uint16 // Includes the cache-flush bit (RFC 6762, Section 18.13).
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

// packDNSQuery builds a PTR query to enumerate service instances (RFC 6763, Section 4).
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
	// Leave the multicast query or response ID at zero (RFC 6762, Section 18.1).
	buf := make([]byte, dnsHeaderSize)
	binary.BigEndian.PutUint16(buf[2:4], msg.flags)
	for i, count := range [...]int{len(msg.questions), len(msg.answers), len(msg.authority), len(msg.extra)} {
		if count > math.MaxUint16 {
			return nil, errors.New("DNS section count exceeds 65535")
		}
		binary.BigEndian.PutUint16(buf[4+i*2:], uint16(count))
	}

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

// appendDNSName writes length-prefixed labels followed by the root byte
// (RFC 1035, Section 3.1). It accepts an optional final dot and the DNS-SD
// escapes for literal dots and backslashes (RFC 6763, Section 4.3).
func appendDNSName(buf []byte, name string) ([]byte, error) {
	if name == "" || name == "." {
		return append(buf, 0), nil
	}

	start := len(buf)
	for i := 0; i < len(name); {
		label := len(buf)
		buf = append(buf, 0) // Fill in the label length after unescaping.
		for i < len(name) && name[i] != '.' {
			c := name[i]
			i++
			if c == '\\' {
				if i == len(name) || (name[i] != '.' && name[i] != '\\') {
					return nil, errors.New("invalid DNS name escape")
				}
				c = name[i]
				i++
			}
			if len(buf)-label-1 == dnsMaxLabelSize {
				return nil, errors.New("DNS label exceeds 63 bytes")
			}
			buf = append(buf, c)
		}
		if len(buf) == label+1 {
			return nil, errors.New("empty DNS label")
		}
		if len(buf)-start >= dnsMaxNameSize {
			return nil, errors.New("DNS name exceeds 255 bytes")
		}
		buf[label] = byte(len(buf) - label - 1)
		if i < len(name) {
			i++ // Skip the label separator.
		}
	}

	return append(buf, 0), nil
}

// absoluteDNSName adds the root dot used by decoded DNS names
// (RFC 1035, Section 5.1).
// A final dot preceded by an odd number of consecutive backslashes is escaped.
func absoluteDNSName(name string) string {
	if strings.HasSuffix(name, ".") {
		end := len(name) - 1
		start := end
		for start > 0 && name[start-1] == '\\' {
			start--
		}
		if (end-start)%2 == 0 {
			return name
		}
	}
	return name + "."
}

// DNS case folding applies only to ASCII letters (RFC 4343, Section 3).
func lowerDNSByte(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

func equalDNSName(a, b string) bool {
	if a == b {
		return true
	}
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		if a[i] != b[i] && lowerDNSByte(a[i]) != lowerDNSByte(b[i]) {
			return false
		}
	}
	return true
}

// foldDNSName returns a case-insensitive map key for a DNS name.
func foldDNSName(name string) string {
	for i := 0; i < len(name); i++ {
		if lowerDNSByte(name[i]) != name[i] {
			buf := []byte(name)
			for j := i; j < len(buf); j++ {
				buf[j] = lowerDNSByte(buf[j])
			}
			return string(buf)
		}
	}
	return name
}

// firstDNSLabel returns the first label with literal dots and backslashes
// restored for display (RFC 6763, Sections 4.2 and 4.3).
func firstDNSLabel(name string) string {
	var label strings.Builder
	for i := 0; i < len(name) && name[i] != '.'; i++ {
		if name[i] == '\\' && i+1 < len(name) {
			i++
		}
		label.WriteByte(name[i])
	}
	return label.String()
}

// appendDNSRecord writes a resource record and fills in the 16-bit RDLENGTH
// after encoding RDATA (RFC 1035, Section 4.1.3).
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
		// TXT strings have a one-byte length. An empty DNS-SD TXT record
		// contains one zero-length string (RFC 6763, Section 6.1).
		if len(record.txt) == 0 {
			buf = append(buf, 0)
		}
		for _, value := range record.txt {
			if len(value) > 255 {
				return nil, errors.New("DNS TXT string exceeds 255 bytes")
			}
			if len(buf)-rdataOffset+1+len(value) > math.MaxUint16 {
				return nil, errors.New("DNS record data too large")
			}
			buf = append(buf, byte(len(value)))
			buf = append(buf, value...)
		}
	case dnsTypeSRV:
		// Use zero priority and weight for a single SRV record (RFC 6763, Section 5).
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

	binary.BigEndian.PutUint16(buf[rdlengthOffset:rdataOffset], uint16(len(buf)-rdataOffset))

	return buf, nil
}

// unpackDNSMessage decodes the DNS header, questions, and all three record
// sections. Record data is decoded only for types used by the mDNS package.
func unpackDNSMessage(packet []byte) (*dnsMessage, error) {
	if len(packet) < dnsHeaderSize {
		return nil, errors.New("short DNS message")
	}

	counts := [...]uint16{
		binary.BigEndian.Uint16(packet[4:6]),   // questions
		binary.BigEndian.Uint16(packet[6:8]),   // answers
		binary.BigEndian.Uint16(packet[8:10]),  // authority records
		binary.BigEndian.Uint16(packet[10:12]), // additional records
	}
	// Check that the claimed entries fit in the packet (RFC 9267, Section 6).
	// Each entry needs at least one name byte in addition to its fixed fields.
	minSize := int(counts[0]) * (1 + dnsQuestionSize)
	for _, count := range counts[1:] {
		minSize += int(count) * (1 + dnsRecordSize)
	}
	if minSize > len(packet)-dnsHeaderSize {
		return nil, errors.New("invalid DNS section counts")
	}

	// Ignore the multicast message ID on receipt (RFC 6762, Section 18.1).
	msg := &dnsMessage{flags: binary.BigEndian.Uint16(packet[2:4])}
	pos := dnsHeaderSize
	for range counts[0] {
		name, next, err := readDNSName(packet, pos)
		if err != nil {
			return nil, err
		}

		pos = next
		if pos+dnsQuestionSize > len(packet) {
			return nil, errors.New("truncated DNS question")
		}

		msg.questions = append(msg.questions, dnsQuestion{
			name:  name,
			typ:   binary.BigEndian.Uint16(packet[pos : pos+2]),
			class: binary.BigEndian.Uint16(packet[pos+2 : pos+4]),
		})
		pos += dnsQuestionSize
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
	// Grow the slice only as records are decoded. The count comes from the packet.
	var records []dnsRecord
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

// readDNSName decodes a possibly compressed name and returns the position
// immediately after its original encoding.
func readDNSName(packet []byte, pos int) (string, int, error) {
	if pos < 0 {
		return "", 0, errors.New("invalid DNS name")
	}

	// Assemble the name on the stack. Escaping can add a backslash to each label byte.
	var name [2 * (dnsMaxNameSize - 1)]byte
	decoded := name[:0]
	var end int
	size := 1 // Include the terminating root label in the expanded wire size.
	start, limit := pos, len(packet)
	for {
		if pos >= limit {
			return "", 0, errors.New("truncated DNS name")
		}

		length := int(packet[pos])
		if length&0xc0 == 0xc0 {
			if pos+1 >= limit {
				return "", 0, errors.New("truncated DNS pointer")
			}

			pointer := (length&0x3f)<<8 | int(packet[pos+1])
			// A pointer refers to an earlier occurrence of the name
			// (RFC 1035, Section 4.1.4). Bounding each fragment by the
			// previous start prevents overlaps and pointer loops.
			if pointer >= start {
				return "", 0, errors.New("invalid DNS pointer")
			}
			if end == 0 {
				end = pos + 2
			}
			limit = start
			start, pos = pointer, pointer
			continue
		}

		pos++
		if length == 0 {
			if end == 0 {
				end = pos
			}
			if len(decoded) == 0 {
				return ".", end, nil
			}
			return string(decoded), end, nil
		}

		if length&0xc0 != 0 || length > limit-pos {
			return "", 0, errors.New("invalid DNS label")
		}

		size += 1 + length
		if size > dnsMaxNameSize {
			return "", 0, errors.New("DNS name exceeds 255 bytes")
		}

		label := packet[pos : pos+length]
		// Copy long labels in bulk when they need no escaping.
		if len(label) >= 16 && bytes.IndexByte(label, '.') < 0 && bytes.IndexByte(label, '\\') < 0 {
			decoded = append(decoded, label...)
		} else {
			for _, c := range label {
				if c == '.' || c == '\\' {
					decoded = append(decoded, '\\')
				}
				decoded = append(decoded, c)
			}
		}
		decoded = append(decoded, '.')
		pos += length
	}
}

// readDNSRecord decodes a record header and the RDATA fields supported by
// mDNS discovery. Unknown RDATA is skipped using its declared length.
func readDNSRecord(packet []byte, pos int) (dnsRecord, int, error) {
	var record dnsRecord
	name, next, err := readDNSName(packet, pos)
	if err != nil {
		return record, 0, err
	}

	pos = next
	if pos+dnsRecordSize > len(packet) {
		return record, 0, errors.New("truncated DNS record header")
	}

	record.name = name
	record.typ = binary.BigEndian.Uint16(packet[pos : pos+2])
	record.class = binary.BigEndian.Uint16(packet[pos+2 : pos+4])
	record.ttl = binary.BigEndian.Uint32(packet[pos+4 : pos+8])
	rdataLength := int(binary.BigEndian.Uint16(packet[pos+8 : pos+10]))

	pos += dnsRecordSize
	end := pos + rdataLength
	// Validate RDLENGTH against the remaining bytes (RFC 9267, Section 5).
	if end > len(packet) {
		return record, 0, errors.New("truncated DNS record data")
	}

	switch record.typ {
	case dnsTypePTR:
		record.ptr, err = readDNSRecordName(packet, pos, end)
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
		const srvFieldsSize = 6 // Priority, weight, and port.
		if rdataLength <= srvFieldsSize {
			return record, 0, errors.New("short DNS SRV record")
		}

		record.port = binary.BigEndian.Uint16(packet[pos+4 : pos+6])
		// mDNS permits compression of SRV targets (RFC 6762, Section 18.14).
		record.target, err = readDNSRecordName(packet, pos+srvFieldsSize, end)
	case dnsTypeA:
		if rdataLength != net.IPv4len {
			return record, 0, errors.New("invalid DNS A record")
		}

		// The receive loop reuses the packet buffer, so the address needs its own storage.
		record.ip = net.IP(slices.Clone(packet[pos:end]))
	}
	if err != nil {
		return record, 0, err
	}

	return record, end, nil
}

// RDLENGTH counts bytes before expanding compression (RFC 1035, Section 4.1.4).
// Keep the packet prefix available for pointers and require the name's
// original encoding to consume the remainder of RDATA.
func readDNSRecordName(packet []byte, pos, end int) (string, error) {
	name, next, err := readDNSName(packet[:end], pos)
	if err != nil {
		return "", err
	}
	if next != end {
		return "", errors.New("invalid DNS record name length")
	}
	return name, nil
}
