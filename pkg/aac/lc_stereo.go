package aac

import "math"

func (d *Decoder) noise(dst []float32, scale float32) {
	var energy float64
	for k := range dst {
		d.random = d.random*1664525 + 1013904223
		v := float32(int32(d.random)) * (1.0 / 2147483648.0)
		dst[k] = v
		energy += float64(v * v)
	}
	if energy == 0 {
		return
	}
	factor := scale / float32(math.Sqrt(energy))
	for k := range dst {
		dst[k] *= factor
	}
}

func (d *Decoder) spectralTools(common bool) error {
	// PNS is independent unless both bands use noise and their M/S bit is set.
	for ch := 0; ch < d.channels; ch++ {
		c := &d.ch[ch]
		i := &c.info
		off := 0
		for g := 0; g < i.groups; g++ {
			for s := 0; s < i.maxSFB; s++ {
				if c.books[lcBand(g, s)] != lcNoise {
					continue
				}
				for w := 0; w < i.group[g]; w++ {
					a, b := off+w*i.width+i.bands[s], off+w*i.width+i.bands[s+1]
					if ch == 1 && common && d.ms[lcBand(g, s)] && d.ch[0].books[lcBand(g, s)] == lcNoise {
						ratio := c.scale[lcBand(g, s)] / d.ch[0].scale[lcBand(g, s)]
						for k := a; k < b; k++ {
							c.spec[k] = d.ch[0].spec[k] * ratio
						}
					} else {
						d.noise(c.spec[a:b], c.scale[lcBand(g, s)])
					}
				}
			}
			off += i.group[g] * i.width
		}
	}
	if common {
		l, r := &d.ch[0], &d.ch[1]
		i := &l.info
		off := 0
		for g := 0; g < i.groups; g++ {
			for s := 0; s < i.maxSFB; s++ {
				lb, rb := l.books[lcBand(g, s)], r.books[lcBand(g, s)]
				for w := 0; w < i.group[g]; w++ {
					a, b := off+w*i.width+i.bands[s], off+w*i.width+i.bands[s+1]
					if rb == lcIntensity || rb == lcIntensity2 {
						factor := r.scale[lcBand(g, s)]
						if (rb == lcIntensity2) != d.ms[lcBand(g, s)] {
							factor = -factor
						}
						for k := a; k < b; k++ {
							r.spec[k] = l.spec[k] * factor
						}
					} else if d.ms[lcBand(g, s)] && lb < lcNoise && rb < lcNoise {
						for k := a; k < b; k++ {
							m, s := l.spec[k], r.spec[k]
							l.spec[k], r.spec[k] = m+s, m-s
						}
					}
				}
			}
			off += i.group[g] * i.width
		}
	}
	for ch := 0; ch < d.channels; ch++ {
		if err := d.ch[ch].applyTNS(d.rate); err != nil {
			return err
		}
	}
	return nil
}
