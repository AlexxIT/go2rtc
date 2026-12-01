package h26x

import (
	"bytes"
	"errors"
)

var errAnnexB = errors.New("h26x: invalid Annex-B byte stream")

// AnnexB iterates a complete Annex-B byte stream, including three- and
// four-byte start codes. Returned NAL units borrow the input. Check Err after
// iteration. In H.264 Annex B.1 the start-code prefix is three bytes and may
// be preceded by a zero byte. Leading and trailing zero bytes are framing.
type AnnexB struct {
	data []byte
	err  error
}

func NewAnnexB(data []byte) AnnexB {
	if len(data) == 0 {
		return AnnexB{}
	}
	start := bytes.Index(data, []byte{0, 0, 1})
	if start < 0 || len(bytes.Trim(data[:start], "\x00")) != 0 {
		return AnnexB{err: errAnnexB}
	}
	data = data[start+3:]
	if len(data) == 0 {
		return AnnexB{err: errAnnexB}
	}
	return AnnexB{data: data}
}

func (r *AnnexB) Next() []byte {
	if r.err != nil || len(r.data) == 0 {
		return nil
	}
	end := bytes.Index(r.data, []byte{0, 0, 1})
	if end < 0 {
		end = len(r.data)
	}
	// Annex B zero_byte and trailing_zero_8bits belong to the framing.
	// In particular, a NAL ending in 00 00 03 can be followed by either.
	nal := bytes.TrimRight(r.data[:end], "\x00")
	if len(nal) == 0 {
		r.err = errAnnexB
		return nil
	}
	if end == len(r.data) {
		r.data = nil
	} else {
		r.data = r.data[end+3:]
		if len(r.data) == 0 {
			r.err = errAnnexB
		}
	}
	return nal[:len(nal):len(nal)]
}

func (r *AnnexB) Err() error { return r.err }

// AnnexBToAVCC converts complete Annex-B input to four-byte length prefixes.
func AnnexBToAVCC(data []byte) ([]byte, error) {
	r := NewAnnexB(data)
	size := 0
	for nal := r.Next(); nal != nil; nal = r.Next() {
		if !avccNALFits(size, len(nal)) {
			return nil, errAVCC
		}
		size += 4 + len(nal)
	}
	if err := r.Err(); err != nil {
		return nil, err
	}

	dst := make([]byte, 0, size)
	r = NewAnnexB(data)
	for nal := r.Next(); nal != nil; nal = r.Next() {
		dst, _ = AppendAVCC(dst, nal)
	}
	return dst, nil
}
