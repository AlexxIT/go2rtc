package opus

import (
	"math"
	"math/bits"
)

// See celt_energy_tables.go for the libopus copyright and license notice.

type celtTheta struct {
	angle, mid, side int // angle in Q14, gains in Q15
	delta, cost      int // eighths of a bit
}

// celtThetaResolution gives the number of intervals in the angle codebook.
// A value of one means that no angle is transmitted for a mono partition.
func celtThetaResolution(n, budget, pulseCap int, stereo bool) int {
	den := 2*n - 1
	offset := (pulseCap >> 1) - 4
	if stereo && n == 2 {
		den--
		offset = (pulseCap >> 1) - 16
	}
	qb := min((budget+den*offset)/den, budget-pulseCap-32, 64)
	if qb < 4 {
		return 1
	}
	exp2 := [...]int{16384, 17866, 19483, 21247, 23170, 25267, 27554, 30048}
	qn := exp2[qb&7] >> (14 - (qb >> 3))
	return (qn + 1) &^ 1
}

// decodeCELTTheta decodes a mono split. Time splits use a uniform PDF;
// frequency splits use a symmetric triangular PDF.
func decodeCELTTheta(d *rangeDecoder, n, budget, pulseCap, blocks int) (s celtTheta) {
	qn := celtThetaResolution(n, budget, pulseCap, false)
	before := d.tellFrac()
	if qn > 1 {
		var index int
		if blocks > 1 {
			index = int(d.decodeUint(uint32(qn + 1)))
		} else {
			half := qn / 2
			total := (half + 1) * (half + 1)
			v := int(d.decode(uint32(total)))
			var low, freq int
			if v < half*(half+1)/2 {
				index = (int(math.Sqrt(float64(8*v+1))) - 1) / 2
				freq = index + 1
				low = index * freq / 2
			} else {
				index = (2*(qn+1) - int(math.Sqrt(float64(8*(total-v-1)+1)))) / 2
				freq = qn + 1 - index
				low = total - freq*(freq+1)/2
			}
			d.update(uint32(low), uint32(low+freq), uint32(total))
		}
		s.angle = index * 16384 / qn
	}
	s.cost = d.tellFrac() - before

	s.setGains(n)
	return
}

func (s *celtTheta) setGains(n int) {
	switch s.angle {
	case 0:
		s.mid, s.delta = 32767, -16384
	case 16384:
		s.side, s.delta = 32767, 16384
	default:
		s.mid = celtBitexactCos(s.angle)
		s.side = celtBitexactCos(16384 - s.angle)
		s.delta = celtFracMul((n-1)<<7, celtBitexactLog2Tan(s.side, s.mid))
	}
}

// The rounded integer approximations are required for bit-exact allocation.
func celtFracMul(a, b int) int {
	return (a*b + 16384) >> 15
}

func celtBitexactCos(x int) int {
	x2 := (4096 + x*x) >> 13
	return 32768 - x2 + celtFracMul(x2, -7651+celtFracMul(x2, 8277+celtFracMul(-626, x2)))
}

func celtBitexactLog2Tan(sin, cos int) int {
	ls, lc := bits.Len(uint(sin)), bits.Len(uint(cos))
	sin <<= 15 - ls
	cos <<= 15 - lc
	return (ls-lc)*2048 + celtFracMul(sin, celtFracMul(sin, -2597)+7932) - celtFracMul(cos, celtFracMul(cos, -2597)+7932)
}

// celtBandCoder shares partition allocation and reconstruction between the
// encoder and decoder. Exactly one range coder is set.
type celtBandCoder struct {
	d         *rangeDecoder
	e         *rangeEncoder
	band      int
	remaining int
	spread    int
	seed      uint32
}

// codePartition returns the collapse mask in time-block order. lowband, when
// present, is in the same order as dst.
func (p *celtBandCoder) codePartition(dst []float32, budget, lm, blocks int, gain float32, lowband []float32, fill uint32) uint32 {
	n := len(dst)
	if !celtShouldSplit(n, lm, budget) {
		k, cost := celtSelectPulses(n, budget, p.remaining)
		p.remaining -= cost
		if k == 0 {
			return p.fold(dst, lowband, blocks, gain, fill)
		}

		var pulses [celtMaxBandSize]int
		if p.e != nil {
			celtRotateSpectrum(dst, blocks, k, p.spread, true)
			searchCELTPulses(pulses[:n], dst, k)
			if !encodeCELTPulses(p.e, pulses[:n], k) {
				p.e.failed = true
				clear(dst)
				return 0
			}
		} else if !decodeCELTPulses(p.d, pulses[:n], k) {
			p.d.failed = true
			clear(dst)
			return 0
		}
		normalizeCELTPulses(dst, pulses[:n])
		var mask uint32
		for i, v := range pulses[:n] {
			dst[i] *= gain
			if v != 0 {
				mask |= 1 << (i / (n / blocks))
			}
		}
		celtSpreadVector(dst, blocks, k, p.spread)
		return mask
	}

	n /= 2
	lm--
	originalBlocks := blocks
	if blocks == 1 {
		fill = (fill & 1) | (fill << 1)
	}
	blocks = (blocks + 1) / 2
	pulseCap := celtLogN[p.band] + lm*celtBit
	var s celtTheta
	if p.e != nil {
		s = encodeCELTTheta(p.e, dst[:n], dst[n:], budget, pulseCap, originalBlocks)
	} else {
		s = decodeCELTTheta(p.d, n, budget, pulseCap, originalBlocks)
	}
	budget -= s.cost
	p.remaining -= s.cost
	blockMask := uint32(1<<blocks) - 1
	if s.angle == 0 {
		fill &= blockMask
	} else if s.angle == 16384 {
		fill &= blockMask << blocks
	}
	var lowMid, lowSide []float32
	if lowband != nil {
		lowMid, lowSide = lowband[:n], lowband[n:]
	}

	// Transient splits favour low-energy time blocks to reduce pre-echo.
	delta := s.delta
	if originalBlocks > 1 && s.angle != 0 && s.angle != 16384 {
		if s.angle > 8192 {
			delta -= delta >> (4 - lm)
		} else {
			delta = min(0, delta+((n<<3)>>(5-lm)))
		}
	}
	midBits := max(0, min(budget, (budget-delta)/2))
	sideBits := budget - midBits
	midGain := gain * float32(s.mid) / 32768
	sideGain := gain * float32(s.side) / 32768

	// Code the larger allocation first, then transfer unused bits to
	// the other half, retaining a three-bit safety margin.
	before := p.remaining
	if midBits >= sideBits {
		mid := p.codePartition(dst[:n], midBits, lm, blocks, midGain, lowMid, fill)
		spare := midBits - (before - p.remaining)
		if spare > 24 && s.angle != 0 {
			sideBits += spare - 24
		}
		side := p.codePartition(dst[n:], sideBits, lm, blocks, sideGain, lowSide, fill>>blocks)
		return mid | side<<(originalBlocks/2)
	}
	side := p.codePartition(dst[n:], sideBits, lm, blocks, sideGain, lowSide, fill>>blocks)
	spare := sideBits - (before - p.remaining)
	if spare > 24 && s.angle != 16384 {
		midBits += spare - 24
	}
	mid := p.codePartition(dst[:n], midBits, lm, blocks, midGain, lowMid, fill)
	return mid | side<<(originalBlocks/2)
}
