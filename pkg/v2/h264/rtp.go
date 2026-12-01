package h264

import (
	"bytes"
	"encoding/binary"
	"errors"

	"github.com/AlexxIT/go2rtc/pkg/v2/h26x"
	"github.com/pion/rtp"
)

const (
	rtpSTAPA = 24
	rtpFUA   = 28
)

var errRTP = errors.New("h264: malformed or unsupported RTP payload")

// Depayloader extracts complete NAL units from one RTP SSRC in sequence
// order. The zero value is ready to use. Late or duplicate packets are
// ignored. Reset before switching sources or after a sequence restart.
type Depayloader struct {
	fragment  []byte
	nextSeq   uint16
	timestamp uint32
	haveSeq   bool
}

// Push handles RFC 6184 single NAL, STAP-A, and FU-A packets. The emit
// callback borrows each complete NAL until it returns. A nil NAL reports
// timing or damage even if no complete unit could be recovered. Malformed
// packets report damage through emit and return an error. The Assembler
// validates codec support for the delivered NAL types.
func (d *Depayloader) Push(packet *rtp.Packet, emit func([]byte, Boundary)) error {
	if packet == nil {
		return errRTP
	}
	b := Boundary{Timestamp: packet.Timestamp, HasTimestamp: true, Marker: packet.Marker}
	if d.haveSeq {
		// Compare in the 16-bit sequence space so 65535 can precede zero.
		// Reordering and sender restarts are handled outside this depayloader.
		delta := int16(packet.SequenceNumber - d.nextSeq)
		if delta < 0 {
			return nil
		}
		if delta > 0 {
			d.damage(d.timestamp, emit)
			if d.timestamp != b.Timestamp {
				// The gap can also cover the first slice of this timestamp.
				b.Discontinuity = PossibleMissingStart
			}
		}
	}

	payload := packet.Payload
	if len(d.fragment) != 0 && (d.timestamp != b.Timestamp || len(payload) < 2 ||
		payload[0]&31 != rtpFUA || payload[1]&0x80 != 0) {
		d.damage(d.timestamp, emit)
	}
	d.haveSeq, d.nextSeq, d.timestamp = true, packet.SequenceNumber+1, b.Timestamp

	if len(payload) != 0 && len(payload) <= maxNALSize && payload[0]&0x80 == 0 {
		typ := payload[0] & 31
		switch {
		case typ == rtpFUA:
			if d.pushFU(payload, b, emit) {
				return nil
			}
		case typ == rtpSTAPA:
			if emitSTAP(payload[1:], b, emit) {
				return nil
			}
		case typ == nalSPS:
			if emitSPSPacket(payload, b, emit) {
				return nil
			}
		case typ > 0 && typ < rtpSTAPA:
			emit(payload, b)
			return nil
		}
	}
	d.damage(b.Timestamp, emit)
	return errRTP
}

func (d *Depayloader) pushFU(payload []byte, b Boundary, emit func([]byte, Boundary)) bool {
	if len(payload) < 2 {
		return false
	}
	header := payload[1]
	typ := header & 31
	start, end := header&0x80 != 0, header&0x40 != 0
	if typ == 0 || typ >= rtpSTAPA || (start && end) {
		return false
	}

	// RFC 6184 §5.8 reconstructs the NAL header from the FU indicator's F/NRI
	// bits and the FU header's type. A valid start and consecutive fragments
	// of that NAL are required before emitting it.
	nalHeader := payload[0]&0xe0 | typ
	if start {
		d.fragment = append(d.fragment[:0], nalHeader)
	} else if len(d.fragment) == 0 || d.fragment[0] != nalHeader {
		return false
	}
	if len(payload)-2 > maxNALSize-len(d.fragment) {
		return false
	}

	d.fragment = append(d.fragment, payload[2:]...)
	if end {
		if len(d.fragment) == 1 {
			return false
		}
		emit(d.fragment[:len(d.fragment):len(d.fragment)], b)
		d.fragment = d.fragment[:0]
	} else if start {
		b.Marker = false
		emit(nil, b)
	}
	return true
}

func emitSTAP(data []byte, b Boundary, emit func([]byte, Boundary)) bool {
	// Validate the entire aggregation before handing out any of its NALs.
	for rest := data; len(rest) != 0; {
		if len(rest) < 2 {
			return false
		}
		size := int(binary.BigEndian.Uint16(rest))
		if size == 0 || size > len(rest)-2 || !validRTPNAL(rest[2]) {
			return false
		}
		rest = rest[2+size:]
	}
	if len(data) == 0 {
		return false
	}

	timing := b
	for len(data) != 0 {
		end := 2 + int(binary.BigEndian.Uint16(data))
		// RFC 6184 §5.1 assigns the aggregation's marker to its last NAL.
		timing.Marker = b.Marker && end == len(data)
		emit(data[2:end:end], timing)
		timing.Discontinuity = Continuous
		data = data[end:]
	}
	return true
}

func validRTPNAL(header byte) bool {
	return header&0x80 == 0 && header&31 != 0 && header&31 < rtpSTAPA
}

func emitSPSPacket(payload []byte, b Boundary, emit func([]byte, Boundary)) bool {
	start := bytes.Index(payload, []byte{0, 0, 1})
	if start < 0 {
		emit(payload, b)
		return true
	}
	// Camera workaround. Some devices append Annex-B NALs to an SPS inside
	// a single-NAL packet, whose RFC 6184 §5.6 payload is one unframed NAL.
	first := bytes.TrimRight(payload[:start], "\x00")
	annex := h26x.NewAnnexB(payload[start:])
	for nal := annex.Next(); nal != nil; nal = annex.Next() {
		if !validRTPNAL(nal[0]) {
			return false
		}
	}
	if annex.Err() != nil {
		return false
	}
	timing := b
	timing.Marker = false
	emit(first[:len(first):len(first)], timing)
	timing.Discontinuity = Continuous
	annex = h26x.NewAnnexB(payload[start:])
	for nal := annex.Next(); nal != nil; {
		next := annex.Next()
		timing.Marker = b.Marker && next == nil
		emit(nal, timing)
		nal = next
	}
	return true
}

func (d *Depayloader) damage(timestamp uint32, emit func([]byte, Boundary)) {
	d.fragment = d.fragment[:0]
	emit(nil, Boundary{Timestamp: timestamp, HasTimestamp: true, Discontinuity: DamagedPicture})
}

// Flush reports an unfinished FU-A as damage and resets RTP state. Call it
// before Assembler.Flush at end of stream.
func (d *Depayloader) Flush(emit func([]byte, Boundary)) {
	if len(d.fragment) != 0 {
		d.damage(d.timestamp, emit)
	}
	d.Reset()
}

// Reset discards fragments and sequence tracking.
func (d *Depayloader) Reset() {
	d.fragment = d.fragment[:0]
	d.haveSeq = false
}
