package h26x

import (
	"bytes"
	"errors"
	"io"
)

var errRBSP = errors.New("h26x: invalid RBSP")

// RBSP reads bits from an encapsulated RBSP, removing emulation prevention
// bytes as it reads. It borrows the input and reports the first error via Err.
// For H.264, NAL encapsulation is specified in ITU-T H.264 (08/2024) §§7.3.1
// and 7.4.1. Supply the escaped bytes after the NAL header.
type RBSP struct {
	data    []byte
	err     error
	current byte
	bits    uint8
	zeros   uint8
}

func NewRBSP(data []byte) RBSP { return RBSP{data: data} }

func (r *RBSP) readByte() byte {
	if r.err != nil {
		return 0
	}

	// The zero count is for the encoded byte stream. After an emulation
	// prevention byte, a new encoded run starts at the next payload byte.
	if r.zeros == 2 && len(r.data) != 0 {
		switch b := r.data[0]; {
		case b == 3:
			if len(r.data) > 1 && r.data[1] > 3 {
				r.err = errRBSP
				return 0
			}
			// The 0x03 may terminate an H.264 NAL after a CABAC zero word
			// (§7.4.1.1). In that case there is no further RBSP byte.
			r.data = r.data[1:]
			r.zeros = 0
		case b < 3:
			r.err = errRBSP
			return 0
		}
	}

	if len(r.data) == 0 {
		r.err = io.ErrUnexpectedEOF
		return 0
	}
	b := r.data[0]
	r.data = r.data[1:]
	if b == 0 {
		r.zeros++
	} else {
		r.zeros = 0
	}
	return b
}

// skipBytes advances over byte-aligned payload data while checking emulation
// prevention. A span without two zeros can be skipped in bulk.
func (r *RBSP) skipBytes(n int) {
	for n > 0 && r.err == nil {
		if n < 16 || r.zeros != 0 || len(r.data) < 2 {
			r.readByte()
			n--
			continue
		}
		span := r.data[:min(n, len(r.data))]
		if span[0] == 0 && span[1] == 0 {
			r.data = r.data[2:]
			r.zeros = 2
			n -= 2
		} else if i := bytes.Index(span, []byte{0, 0}); i >= 0 {
			r.data = r.data[i+2:]
			r.zeros = 2
			n -= i + 2
		} else {
			if span[len(span)-1] == 0 {
				r.zeros = 1
			}
			r.data = r.data[len(span):]
			n -= len(span)
		}
	}
}

// Bits returns the next n bits, where n is at most 32.
func (r *RBSP) Bits(n uint8) uint32 {
	if n > 32 {
		r.err = errRBSP
		return 0
	}
	var value uint32
	for n != 0 {
		if r.bits == 0 {
			r.current = r.readByte()
			if r.err != nil {
				return 0
			}
			r.bits = 8
		}
		take := min(n, r.bits)
		r.bits -= take
		n -= take
		value = value<<take | uint32(r.current>>r.bits)&(1<<take-1)
	}
	return value
}

// UE reads an unsigned Exp-Golomb value (H.264 §9.1).
func (r *RBSP) UE() uint32 {
	var zeros uint8
	for r.Bits(1) == 0 {
		if r.err != nil {
			return 0
		}
		zeros++
		if zeros > 32 {
			r.err = errRBSP
			return 0
		}
	}
	suffix := r.Bits(zeros)
	if zeros == 32 && suffix != 0 {
		r.err = errRBSP
		return 0
	}
	return (uint32(1)<<zeros - 1) + suffix
}

// SE reads a signed Exp-Golomb value (H.264 §9.1.1).
func (r *RBSP) SE() int32 {
	value := r.UE()
	if value == ^uint32(0) {
		r.err = errRBSP
		return 0
	}
	if value&1 != 0 {
		return int32(value/2 + 1)
	}
	return -int32(value / 2)
}

// MoreData reports whether suffix data remains before rbsp_trailing_bits.
// An empty or malformed suffix must still be checked with TrailingBits.
func (r *RBSP) MoreData() bool {
	probe := *r
	return probe.TrailingBits() != nil && (r.bits != 0 || len(r.data) != 0)
}

// TrailingBits consumes the RBSP stop bit and alignment padding (H.264
// §7.3.2.11).
func (r *RBSP) TrailingBits() error {
	stop := r.Bits(1)
	padding := r.Bits(r.bits)
	if r.err == nil && (stop != 1 || padding != 0 || len(r.data) != 0) {
		r.err = errRBSP
	}
	return r.err
}

func (r *RBSP) Err() error { return r.err }
