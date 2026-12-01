// Package h26x provides codec-independent H.26x bitstream primitives.
package h26x

import (
	"encoding/binary"
	"errors"
	"math"
	"slices"
)

var errAVCC = errors.New("h26x: invalid AVCC NAL length")

// AVCC iterates four-byte big-endian length-prefixed NAL units. The returned
// units borrow the input. Check Err after iteration.
type AVCC struct {
	data []byte
	err  error
}

func NewAVCC(data []byte) AVCC { return AVCC{data: data} }

func (r *AVCC) Next() []byte {
	if r.err != nil || len(r.data) == 0 {
		return nil
	}
	if len(r.data) < 4 {
		r.err = errAVCC
		return nil
	}
	size := binary.BigEndian.Uint32(r.data)
	if size == 0 || uint64(size) > uint64(len(r.data)-4) {
		r.err = errAVCC
		return nil
	}
	end := 4 + int(size)
	nal := r.data[4:end:end]
	r.data = r.data[end:]
	return nal
}

func (r *AVCC) Err() error { return r.err }

// AppendAVCC appends a single NAL unit with a four-byte length prefix.
// The source may overlap the destination.
func AppendAVCC(dst, nal []byte) ([]byte, error) {
	if !avccNALFits(len(dst), len(nal)) {
		return dst, errAVCC
	}

	pos := len(dst)
	dst = slices.Grow(dst, 4+len(nal))[:pos+4+len(nal)]
	copy(dst[pos+4:], nal)
	binary.BigEndian.PutUint32(dst[pos:], uint32(len(nal)))
	return dst, nil
}

func avccNALFits(dstLen, nalLen int) bool {
	return nalLen != 0 && uint64(nalLen) <= math.MaxUint32 && nalLen <= math.MaxInt-dstLen-4
}

// AVCCToAnnexB converts complete AVCC input to four-byte Annex-B start codes.
func AVCCToAnnexB(data []byte) ([]byte, error) {
	r := NewAVCC(data)
	for r.Next() != nil {
	}
	if err := r.Err(); err != nil {
		return nil, err
	}

	// Framing widths match, so copy the stream and replace its prefixes.
	dst := make([]byte, len(data))
	copy(dst, data)
	r = NewAVCC(data)
	for pos, nal := 0, r.Next(); nal != nil; nal = r.Next() {
		binary.BigEndian.PutUint32(dst[pos:], 1)
		pos += 4 + len(nal)
	}
	return dst, nil
}
