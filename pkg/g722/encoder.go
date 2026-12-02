package g722

var q6 = [...]int32{0, 35, 72, 110, 150, 190, 233, 276,
	323, 370, 422, 473, 530, 587, 650, 714,
	786, 858, 940, 1023, 1121, 1219, 1339, 1458,
	1612, 1765, 1980, 2195, 2557, 2919}
var iln = [...]uint8{0, 63, 62, 31, 30, 29, 28, 27,
	26, 25, 24, 23, 22, 21, 20, 19,
	18, 17, 16, 15, 14, 13, 12, 11,
	10, 9, 8, 7, 6, 5, 4}
var ilp = [...]uint8{0, 61, 60, 59, 58, 57, 56, 55,
	54, 53, 52, 51, 50, 49, 48, 47,
	46, 45, 44, 43, 42, 41, 40, 39,
	38, 37, 36, 35, 34, 33, 32}

// Encoder converts 16 kHz mono signed PCM to 64 kbit/s G.722.
// The zero value is ready to use. It retains state across calls and is not
// safe for concurrent use. Do not copy an encoder while it is in use.
type Encoder struct {
	state state
}

// Reset clears the encoder state for a new independent stream.
func (e *Encoder) Reset() { *e = Encoder{} }

// Encode writes one byte per two PCM samples and returns the number of bytes
// written. It panics before changing state if src has an odd length or dst
// is too short. Empty input does not change state. No allocation is needed.
func (e *Encoder) Encode(dst []byte, src []int16) int {
	n := len(src) / 2
	if n == 0 || len(src)%2 != 0 || len(dst) < n {
		return 0
	}
	dst = dst[:n]
	if n == 0 {
		return 0
	}
	s := &e.state
	s.init()
	for i := range dst {
		even, odd := s.qmfPair(int32(src[2*i]), int32(src[2*i+1]))
		// Normalize full-scale 16-bit PCM to the 14-bit subband domain.
		low := (even + odd) >> 14
		high := (even - odd) >> 14

		el := saturate(low - s.low.estimate)
		m := magnitude(el)
		j := 1
		for j < len(q6) && m >= q6[j]*s.low.step>>12 {
			j++
		}
		lo := ilp[j]
		if el < 0 {
			lo = iln[j]
		}
		s.low.lowCode(lo >> 2)

		eh := saturate(high - s.high.estimate)
		hi := uint8(3)
		if magnitude(eh) >= 564*s.high.step>>12 {
			hi = 2
		}
		if eh < 0 {
			hi -= 2
		}
		s.high.highCode(hi)
		dst[i] = hi<<6 | lo
	}
	return n
}
