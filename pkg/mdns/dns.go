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
	id        uint16 // Zero except in legacy unicast exchanges (RFC 6762, Section 18.1).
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
	buf := make([]byte, 0, dnsHeaderSize)
	buf = binary.BigEndian.AppendUint16(buf, msg.id)
	buf = binary.BigEndian.AppendUint16(buf, msg.flags)
	for _, count := range [...]int{len(msg.questions), len(msg.answers), len(msg.authority), len(msg.extra)} {
		if count > math.MaxUint16 {
			return nil, errors.New("DNS section count exceeds 65535")
		}
		buf = binary.BigEndian.AppendUint16(buf, uint16(count))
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
	for name != "" {
		label := len(buf)
		buf = append(buf, 0) // Fill in the label length after unescaping.
		for name != "" && name[0] != '.' {
			c := name[0]
			name = name[1:]
			if c == '\\' {
				if name == "" || (name[0] != '.' && name[0] != '\\') {
					return nil, errors.New("invalid DNS name escape")
				}
				c = name[0]
				name = name[1:]
			}
			if len(buf)-label-1 == dnsMaxLabelSize {
				return nil, errors.New("DNS label exceeds 63 bytes")
			}
			buf = append(buf, c)
		}
		labelSize := len(buf) - label - 1
		if labelSize == 0 {
			return nil, errors.New("empty DNS label")
		}
		if len(buf)-start >= dnsMaxNameSize {
			return nil, errors.New("DNS name exceeds 255 bytes")
		}
		buf[label] = byte(labelSize)
		if name != "" {
			name = name[1:] // Skip the label separator.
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
	buf, err := appendDNSName(buf, record.name)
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

	questionCount := int(binary.BigEndian.Uint16(packet[4:6]))
	answerCount := int(binary.BigEndian.Uint16(packet[6:8]))
	authorityCount := int(binary.BigEndian.Uint16(packet[8:10]))
	extraCount := int(binary.BigEndian.Uint16(packet[10:12]))

	// Check that the claimed entries fit in the packet (RFC 9267, Section 6).
	// Each entry needs at least one name byte in addition to its fixed fields.
	minSize := questionCount*(1+dnsQuestionSize) +
		(answerCount+authorityCount+extraCount)*(1+dnsRecordSize)
	if minSize > len(packet)-dnsHeaderSize {
		return nil, errors.New("invalid DNS section counts")
	}

	msg := &dnsMessage{
		id:    binary.BigEndian.Uint16(packet[:2]),
		flags: binary.BigEndian.Uint16(packet[2:4]),
	}
	pos := dnsHeaderSize
	for range questionCount {
		name, next, err := readDNSName(packet, pos)
		if err != nil {
			return nil, err
		}

		if len(packet)-next < dnsQuestionSize {
			return nil, errors.New("truncated DNS question")
		}
		fields := packet[next : next+dnsQuestionSize]
		msg.questions = append(msg.questions, dnsQuestion{
			name:  name,
			typ:   binary.BigEndian.Uint16(fields[:2]),
			class: binary.BigEndian.Uint16(fields[2:4]),
		})
		pos = next + dnsQuestionSize
	}

	var err error
	msg.answers, pos, err = readDNSRecords(packet, pos, answerCount)
	if err != nil {
		return nil, err
	}

	msg.authority, pos, err = readDNSRecords(packet, pos, authorityCount)
	if err != nil {
		return nil, err
	}

	msg.extra, _, err = readDNSRecords(packet, pos, extraCount)
	if err != nil {
		return nil, err
	}

	return msg, nil
}

// readDNSRecords reads count resource records from one DNS message section.
func readDNSRecords(packet []byte, pos, count int) ([]dnsRecord, int, error) {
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
	var next int
	wireSize := 1 // Include the terminating root label in the expanded wire size.
	fragmentStart, limit := pos, len(packet)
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
			if pointer >= fragmentStart {
				return "", 0, errors.New("invalid DNS pointer")
			}
			if next == 0 {
				next = pos + 2
			}
			limit = fragmentStart
			fragmentStart = pointer
			pos = pointer
			continue
		}

		pos++
		if length == 0 {
			if next == 0 {
				next = pos
			}
			if len(decoded) == 0 {
				return ".", next, nil
			}
			return string(decoded), next, nil
		}

		if length&0xc0 != 0 || length > limit-pos {
			return "", 0, errors.New("invalid DNS label")
		}

		wireSize += 1 + length
		if wireSize > dnsMaxNameSize {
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
	name, next, err := readDNSName(packet, pos)
	if err != nil {
		return dnsRecord{}, 0, err
	}
	if len(packet)-next < dnsRecordSize {
		return dnsRecord{}, 0, errors.New("truncated DNS record header")
	}

	pos = next + dnsRecordSize
	header := packet[next:pos]
	record := dnsRecord{
		name:  name,
		typ:   binary.BigEndian.Uint16(header[:2]),
		class: binary.BigEndian.Uint16(header[2:4]),
		ttl:   binary.BigEndian.Uint32(header[4:8]),
	}
	rdataLength := int(binary.BigEndian.Uint16(header[8:10]))
	// Validate RDLENGTH against the remaining bytes (RFC 9267, Section 5).
	if rdataLength > len(packet)-pos {
		return record, 0, errors.New("truncated DNS record data")
	}
	end := pos + rdataLength

	switch record.typ {
	case dnsTypePTR:
		record.ptr, err = readDNSRecordName(packet, pos, end)
	case dnsTypeTXT:
		data := packet[pos:end]
		for len(data) != 0 {
			length := int(data[0])
			data = data[1:]
			if length > len(data) {
				return record, 0, errors.New("truncated DNS TXT string")
			}
			record.txt = append(record.txt, string(data[:length]))
			data = data[length:]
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
