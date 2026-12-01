package h26x

import "errors"

var errSEI = errors.New("h26x: invalid SEI message framing")

// SEI iterates byte-aligned messages in an encapsulated SEI RBSP. The returned
// payload reader borrows the input and is limited to that message.
// H.264 §7.3.2.3.1 encodes payload type and decoded byte count as sums of
// octets, with each 0xff octet extending the field.
type SEI struct {
	r    RBSP
	err  error
	done bool
}

func NewSEI(data []byte) SEI { return SEI{r: NewRBSP(data)} }

func (s *SEI) Next() (typ int, payload RBSP, ok bool) {
	if s.done || s.err != nil {
		return 0, RBSP{}, false
	}
	first := s.r.readByte()
	if first == 0x80 && len(s.r.data) == 0 {
		s.done = true
		return 0, RBSP{}, false
	}
	typ, valid := s.number(first)
	if !valid {
		return 0, RBSP{}, false
	}
	size, valid := s.number(s.r.readByte())
	if !valid || size >= len(s.r.data) {
		s.err = errSEI
		return 0, RBSP{}, false
	}

	payload = s.r
	s.r.skipBytes(size)
	if s.r.err != nil || len(s.r.data) == 0 {
		s.err = errSEI
		return 0, RBSP{}, false
	}
	end := len(payload.data) - len(s.r.data)
	payload.data = payload.data[:end:end]
	return typ, payload, true
}

func (s *SEI) number(b byte) (int, bool) {
	n := 0
	for s.r.err == nil && n <= int(^uint(0)>>1)-int(b) {
		n += int(b)
		if b != 255 {
			return n, true
		}
		b = s.r.readByte()
	}
	s.err = errSEI
	return 0, false
}

func (s *SEI) Err() error { return s.err }
