package h264

import (
	"crypto/rand"
	"encoding/binary"
	"errors"

	"github.com/AlexxIT/go2rtc/pkg/v2/h26x"
	"github.com/pion/rtp"
)

const rtpHeaderSize = 12 // RFC 3550 §5.1, with no CSRCs or extensions.

var (
	errPayloadMTU = errors.New("h264: RTP payload budget must be at least three bytes")
	errNoPicture  = errors.New("h264: packetization requires a picture")
	errTimestamp  = errors.New("h264: RTP output requires a timestamp")
)

// Payloader creates non-interleaved RTP payloads from normalized AVCC.
// Construct it with NewPayloader and use it serially.
type Payloader struct {
	maxPayload int
	scratch    []byte
}

// NewPayloader sets the maximum RTP payload size, excluding all headers.
func NewPayloader(maxPayload uint16) (Payloader, error) {
	if maxPayload < 3 {
		return Payloader{}, errPayloadMTU
	}
	return Payloader{maxPayload: int(maxPayload)}, nil
}

// Push emits NAL units in decoding order and marks the final packet of the
// access unit. It validates the entire AVCC frame before emitting anything.
// Treat payload as read-only and copy it during emit to retain it. Single
// NAL packets share the AU buffer. Aggregation and fragmentation reuse
// scratch storage, which can change as soon as emit returns.
func (p *Payloader) Push(au AccessUnit, emit func(payload []byte, marker bool)) error {
	if p.maxPayload < 3 {
		return errPayloadMTU
	}
	if len(au.AVCC) > maxAUSize {
		return errAUSize
	}

	r := h26x.NewAVCC(au.AVCC)
	hasPicture := false
	for nal := r.Next(); nal != nil; nal = r.Next() {
		typ, err := nalType(nal)
		if err != nil {
			return err
		}
		vcl := typ == nalSlice || typ == nalIDR
		if len(nal)+4 == len(au.AVCC) {
			// A single NAL covers the entire AVCC input. It can go out
			// immediately once its header has been validated.
			if !vcl {
				return errNoPicture
			}
			if len(nal) <= p.maxPayload {
				emit(nal, true)
			} else {
				p.fragments(nal, true, emit)
			}
			return nil
		}
		hasPicture = hasPicture || vcl
	}
	if err := r.Err(); err != nil {
		return err
	}
	if !hasPicture {
		return errNoPicture
	}

	r = h26x.NewAVCC(au.AVCC)
	for remaining := len(au.AVCC); remaining != 0; {
		first := r
		nal := r.Next()
		remaining -= 4 + len(nal)
		if len(nal) > p.maxPayload {
			p.fragments(nal, remaining == 0, emit)
			continue
		}

		// RFC 6184 §5.7.1 allows aggregating NALs with the same NALU-time.
		// Greedily combine adjacent units if at least two fit with headers.
		size, nri, count := 1+2+len(nal), nal[0]&0x60, 1
		if remaining != 0 && size+3 <= p.maxPayload {
			lookahead := r
			for next := lookahead.Next(); next != nil && len(next)+2 <= p.maxPayload-size; next = lookahead.Next() {
				r = lookahead
				remaining -= 4 + len(next)
				size += 2 + len(next)
				nri = max(nri, next[0]&0x60)
				count++
			}
		}
		if count == 1 {
			emit(nal, remaining == 0)
			continue
		}

		payload := p.buffer(size)
		// RFC 6184 §5.7 uses the largest member NRI. Validation excludes
		// forbidden bits on every member, so the STAP-A F bit stays clear.
		payload[0] = nri | rtpSTAPA
		pos := 1
		for range count {
			unit := first.Next()
			binary.BigEndian.PutUint16(payload[pos:], uint16(len(unit)))
			pos += 2
			pos += copy(payload[pos:], unit)
		}
		emit(payload, remaining == 0)
	}
	return nil
}

func (p *Payloader) fragments(nal []byte, lastNAL bool, emit func([]byte, bool)) {
	// RFC 6184 §5.8 splits the NAL header between the FU indicator and
	// FU header. Reserve two bytes on every fragment, including the last.
	indicator := nal[0]&0xe0 | rtpFUA
	header := nal[0]&31 | 0x80
	body := nal[1:]
	for len(body) != 0 {
		size := min(len(body), p.maxPayload-2)
		last := size == len(body)
		if last {
			header |= 0x40
		}
		payload := p.buffer(size + 2)
		payload[0], payload[1] = indicator, header
		copy(payload[2:], body[:size])
		emit(payload, last && lastNAL)

		body = body[size:]
		header &^= 0x80
	}
}

func (p *Payloader) buffer(size int) []byte {
	if p.scratch == nil {
		p.scratch = make([]byte, p.maxPayload)
	}
	return p.scratch[:size:size]
}

// RTPPayloader packetizes normalized access units for one RTP session.
// Each consumer creates its own instance and uses it serially.
type RTPPayloader struct {
	payloader   Payloader
	ssrc        uint32
	nextSeq     uint16
	payloadType uint8
}

// RTPPay creates a packetizer for one consumer. MTU is the maximum RTP
// packet size including the RTP header. The caller supplies the SSRC and
// subtracts any UDP and IP overhead from the path MTU.
func RTPPay(mtu uint16, payloadType uint8, ssrc uint32) (*RTPPayloader, error) {
	if mtu < rtpHeaderSize+3 {
		return nil, errPayloadMTU
	}
	if payloadType > 127 {
		return nil, errors.New("h264: invalid RTP payload type")
	}
	p, _ := NewPayloader(mtu - rtpHeaderSize)
	// RFC 3550 §5.1 recommends an unpredictable initial sequence number.
	var random [2]byte
	rand.Read(random[:])
	return &RTPPayloader{payloader: p, ssrc: ssrc, nextSeq: binary.BigEndian.Uint16(random[:]), payloadType: payloadType}, nil
}

// Push emits RTP packets using the AU's sampling timestamp verbatim. RTP
// timestamps can wrap or decrease in decoding order (RFC 3550 §5.1).
// Packet values are independent. Their payloads follow Payloader.Push's
// callback lifetime and must be copied if retained.
func (r *RTPPayloader) Push(au AccessUnit, emit func(rtp.Packet)) error {
	if !au.HasTimestamp {
		return errTimestamp
	}
	return r.payloader.Push(au, func(payload []byte, marker bool) {
		packet := rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				Marker:         marker,
				PayloadType:    r.payloadType,
				SequenceNumber: r.nextSeq,
				Timestamp:      au.Timestamp,
				SSRC:           r.ssrc,
			},
			Payload: payload,
		}
		r.nextSeq++
		emit(packet)
	})
}
