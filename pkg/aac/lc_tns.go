package aac

import (
	"math"

	"github.com/AlexxIT/go2rtc/pkg/bits"
)

// JAAD revision 157 parses TNS but does not apply the filter. Its reflection
// coefficient tables have the opposite sign to the all-pole filter below.
var lcTNSCoef = [...][]float32{
	{0, .43388373, .78183150, .97492790, -.98480773, -.86602539, -.64278758, -.34202015},
	{0, .20791170, .40673664, .58778524, .74314481, .86602539, .95105654, .99452192, -.99573416, -.96182561, -.89516330, -.79801720, -.67369562, -.52643216, -.36124167, -.18374951},
	{0, .43388373, -.64278758, -.34202015},
	{0, .20791170, .40673664, .58778524, -.67369562, -.52643216, -.36124167, -.18374951},
}

type lcTNSFilter struct {
	length, order int
	reverse       bool
	coef          [12]float32
}

func (c *lcChannel) readTNS(r *bits.Reader) error {
	nBits, lBits, oBits, maxOrder := byte(2), byte(6), byte(5), 12
	if c.info.seq == lcShort {
		nBits, lBits, oBits, maxOrder = 1, 4, 3, 7
	}
	for w := 0; w < c.info.windows; w++ {
		n := int(r.ReadBits8(nBits))
		c.filters[w] = n
		if n == 0 {
			continue
		}
		res := r.ReadBit()
		for j := 0; j < n; j++ {
			// Long: one window, up to three filters. Short: eight windows,
			// at most one filter each. In either case w+j is unique.
			f := &c.tns[w+j]
			f.length = int(r.ReadBits8(lBits))
			f.order = int(r.ReadBits8(oBits))
			if f.order > maxOrder {
				return errLCData
			}
			if f.order == 0 {
				continue
			}
			f.reverse = r.ReadBit() != 0
			compress := r.ReadBit()
			size := 3 + res - compress
			table := lcTNSCoef[2*compress+res]
			for k := 0; k < f.order; k++ {
				f.coef[k] = table[r.ReadBits8(size)]
			}
		}
	}
	if r.EOF {
		return errLCData
	}
	return nil
}

func (c *lcChannel) applyTNS(rate int) error {
	i := &c.info
	limit := lcTNSLong[rate]
	if i.seq == lcShort {
		limit = lcTNSShort[rate]
	}
	limit = min(limit, i.maxSFB)
	for w := 0; w < i.windows; w++ {
		bottom := len(i.bands) - 1
		for j := 0; j < c.filters[w]; j++ {
			f := &c.tns[w+j]
			top := bottom
			bottom = max(0, top-f.length)
			if f.order == 0 {
				continue
			}
			a, b := i.bands[min(bottom, limit)], i.bands[min(top, limit)]
			if a >= b {
				continue
			}
			var lpc, prev, state [12]float64
			for k := 0; k < f.order; k++ {
				prev = lpc
				for p := 0; p < k; p++ {
					lpc[p] = prev[p] + float64(f.coef[k])*prev[k-1-p]
				}
				lpc[k] = float64(f.coef[k])
			}
			start, step := a, 1
			if f.reverse {
				start, step = b-1, -1
			}
			for p := 0; p < b-a; p++ {
				idx := w*i.width + start + p*step
				v := float64(c.spec[idx])
				for k := 0; k < min(p, f.order); k++ {
					v -= lpc[k] * state[k]
				}
				copy(state[1:f.order], state[:f.order-1])
				state[0] = v
				if math.IsNaN(v) || math.Abs(v) > math.MaxFloat32/4096 {
					return errLCData
				}
				c.spec[idx] = float32(v)
			}
		}
	}
	return nil
}
