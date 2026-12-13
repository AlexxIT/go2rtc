package aac

import (
	"math"
	"sync"

	"github.com/AlexxIT/go2rtc/pkg/bits"
)

const (
	lcLong = iota
	lcStart
	lcShort
	lcStop
)

const (
	lcNoise      = 13
	lcIntensity2 = 14
	lcIntensity  = 15
)

type lcInfo struct {
	seq, shape, maxSFB, groups, windows, width int
	group                                      [8]int
	bands                                      []int
}

func (i *lcInfo) read(r *bits.Reader, rate int) error {
	if r.ReadBit() != 0 {
		return errLCData
	}
	i.seq = int(r.ReadBits8(2))
	i.shape = int(r.ReadBit())
	i.groups = 1
	i.group[0] = 1
	if i.seq == lcShort {
		i.windows, i.width = 8, 128
		i.bands = lcShortBands[rate]
		i.maxSFB = int(r.ReadBits8(4))
		for k := 0; k < 7; k++ {
			if r.ReadBit() != 0 {
				i.group[i.groups-1]++
			} else {
				i.group[i.groups] = 1
				i.groups++
			}
		}
	} else {
		i.windows, i.width = 1, 1024
		i.bands = lcLongBands[rate]
		i.maxSFB = int(r.ReadBits8(6))
		if r.ReadBit() != 0 {
			return errLCUnsupported
		}
	}
	if r.EOF || i.maxSFB >= len(i.bands) {
		return errLCData
	}
	return nil
}

// Long windows have one group (up to 51 bands). Short windows have up to
// eight groups of at most 15 bands each. A stride of 16 fits both layouts.
const lcBandSlots = 8 * 16

func lcBand(group, band int) int { return group*16 + band }

type lcChannel struct {
	info      lcInfo
	books     [lcBandSlots]byte
	scale     [lcBandSlots]float32
	spec      [1024]float32
	tns       [8]lcTNSFilter
	filters   [8]int
	overlap   [1024]float32
	prevShape int
}

var lcIQ = sync.OnceValue(func() *[8192]float32 {
	a := new([8192]float32)
	for i := range a {
		a[i] = float32(math.Pow(float64(i), 4.0/3))
	}
	return a
})

// Scalefactors, PNS energy and intensity positions use exponents -100..155.
var lcScales = sync.OnceValue(func() *[256]float32 {
	a := new([256]float32)
	for i := range a {
		a[i] = float32(math.Exp2(float64(i-100) / 4))
	}
	return a
})

func lcScale(n int) float32 { return lcScales()[n+100] }

func (c *lcChannel) read(r *bits.Reader, rate int, common bool, intensity bool, quant *[AUTime]int16) error {
	gain := int(r.ReadBits8(8))
	if !common {
		if err := c.info.read(r, rate); err != nil {
			return err
		}
	}
	i := &c.info
	sectionBits := byte(5)
	if i.seq == lcShort {
		sectionBits = 3
	}
	escape := 1<<sectionBits - 1
	for g := 0; g < i.groups; g++ {
		for s := 0; s < i.maxSFB; {
			book := r.ReadBits8(4)
			if book == 12 || (!intensity && book >= lcIntensity2) {
				return errLCData
			}
			n := 0
			for {
				k := int(r.ReadBits8(sectionBits))
				n += k
				if r.EOF || s+n > i.maxSFB {
					return errLCData
				}
				if k != escape {
					break
				}
			}
			if n == 0 {
				return errLCData
			}
			for k := s; k < s+n; k++ {
				c.books[lcBand(g, k)] = book
			}
			s += n
		}
	}
	sf, noise, pos := gain, gain-90, 0
	firstNoise := true
	h := lcHuffmanTables()[0]
	for g := 0; g < i.groups; g++ {
		for s := 0; s < i.maxSFB; s++ {
			book := c.books[lcBand(g, s)]
			if book == 0 {
				c.scale[lcBand(g, s)] = 0
				continue
			}
			if book == lcNoise && firstNoise {
				noise += int(r.ReadBits(9)) - 256
				firstNoise = false
			} else {
				v, e := h.read(r)
				if e != nil {
					return e
				}
				v -= 60
				switch book {
				case lcNoise:
					noise += v
				case lcIntensity, lcIntensity2:
					pos += v
				default:
					sf += v
				}
			}
			switch book {
			case lcNoise:
				c.scale[lcBand(g, s)] = lcScale(max(-100, min(155, noise)))
			case lcIntensity, lcIntensity2:
				c.scale[lcBand(g, s)] = lcScale(-max(-155, min(100, pos)))
			default:
				if sf < 0 || sf > 255 {
					return errLCData
				}
				c.scale[lcBand(g, s)] = lcScale(sf - 100)
			}
		}
	}
	var pulsePos, pulseAmp [4]int
	pulses := 0
	if r.ReadBit() != 0 {
		if i.seq == lcShort {
			return errLCData
		}
		pulses = int(r.ReadBits8(2)) + 1
		s := int(r.ReadBits8(6))
		if s >= len(i.bands)-1 {
			return errLCData
		}
		p := i.bands[s]
		for j := 0; j < pulses; j++ {
			p += int(r.ReadBits8(5))
			if p >= 1024 {
				return errLCData
			}
			pulsePos[j] = p
			pulseAmp[j] = int(r.ReadBits8(4))
		}
	}
	clear(c.filters[:])
	if r.ReadBit() != 0 {
		if err := c.readTNS(r); err != nil {
			return err
		}
	}
	if r.ReadBit() != 0 {
		return errLCUnsupported
	}
	clear(quant[:])
	clear(c.spec[:])
	off := 0
	for g := 0; g < i.groups; g++ {
		for s := 0; s < i.maxSFB; s++ {
			book := int(c.books[lcBand(g, s)])
			if book == 0 || book >= lcNoise {
				continue
			}
			_, _, dim := lcBookParams(book)
			a, b := i.bands[s], i.bands[s+1]
			for w := 0; w < i.group[g]; w++ {
				base := off + w*i.width
				for p := a; p < b; p += dim {
					if err := lcSpectral(r, book, quant[base+p:base+p+dim]); err != nil {
						return err
					}
				}
			}
		}
		off += i.group[g] * i.width
	}
	for j := 0; j < pulses; j++ {
		p := pulsePos[j]
		v := int(quant[p])
		if v > 0 {
			v += pulseAmp[j]
		} else {
			v -= pulseAmp[j]
		}
		if v < -8191 || v > 8191 {
			return errLCData
		}
		quant[p] = int16(v)
	}
	// The sign and amplitude are applied before inverse quantization.
	iq := lcIQ()
	off = 0
	for g := 0; g < i.groups; g++ {
		for s := 0; s < i.maxSFB; s++ {
			book := c.books[lcBand(g, s)]
			if book == 0 || book >= lcNoise {
				continue
			}
			scale := c.scale[lcBand(g, s)]
			for w := 0; w < i.group[g]; w++ {
				base := off + w*i.width
				for p := i.bands[s]; p < i.bands[s+1]; p++ {
					v := int(quant[base+p])
					if v < 0 {
						c.spec[base+p] = -iq[-v] * scale
					} else {
						c.spec[base+p] = iq[v] * scale
					}
				}
			}
		}
		off += i.group[g] * i.width
	}
	if r.EOF {
		return errLCData
	}
	return nil
}
