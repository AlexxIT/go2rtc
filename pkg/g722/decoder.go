package g722

var qm6 = [...]int32{
	-136, -136, -136, -136, -24808, -21904, -19008, -16704,
	-14984, -13512, -12280, -11192, -10232, -9360, -8576, -7856,
	-7192, -6576, -6000, -5456, -4944, -4464, -4008, -3576,
	-3168, -2776, -2400, -2032, -1688, -1360, -1040, -728,
	24808, 21904, 19008, 16704, 14984, 13512, 12280, 11192,
	10232, 9360, 8576, 7856, 7192, 6576, 6000, 5456,
	4944, 4464, 4008, 3576, 3168, 2776, 2400, 2032,
	1688, 1360, 1040, 728, 432, 136, -432, -136,
}

// Decoder converts 64 kbit/s G.722 to 16 kHz mono signed PCM.
// The zero value is ready to use. It retains state across calls and is not
// safe for concurrent use. Do not copy a decoder while it is in use.
type Decoder struct {
	state state
}

// Reset clears the decoder state for a new independent stream.
func (d *Decoder) Reset() { *d = Decoder{} }

// Decode writes two PCM samples per input byte and returns the number of
// samples written. It panics before changing state if dst is too short.
// Empty input does not change state. No allocation is needed.
func (d *Decoder) Decode(dst []int16, src []byte) int {
	if len(src) == 0 || len(src) > len(dst)/2 {
		return 0
	}
	if len(src) == 0 {
		return 0
	}
	s := &d.state
	s.init()
	for i, code := range src {
		lo, hi := code&63, code>>6
		low := s.low.estimate + (s.low.step * qm6[lo] >> 15)
		high := s.high.estimate + (s.high.step * qm2[hi] >> 15)
		low = min(max(low, -16384), 16383)
		high = min(max(high, -16384), 16383)
		s.low.lowCode(lo >> 2)
		s.high.highCode(hi)

		even, odd := s.qmfPair(low+high, low-high)
		// Restore the full-scale PCM range and clamp before narrowing to int16.
		dst[2*i] = int16(min(max(even>>11, -32768), 32767))
		dst[2*i+1] = int16(min(max(odd>>11, -32768), 32767))
	}
	return len(src) * 2
}
