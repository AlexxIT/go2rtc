package aac

import (
	"math"
	"sync"
)

// IMDCT pre/post rotations and output permutation follow JAAD revision 157.
// Tables and windows are generated once rather than stored in the binary.
type lcTransform struct {
	twiddle, roots []complex64
}

type lcFilterTables struct {
	long, short lcTransform
	longWin     [2][1024]float32
	shortWin    [2][128]float32
}

func lcNewTransform(n int) lcTransform {
	t := lcTransform{make([]complex64, n/2), make([]complex64, n/2)}
	for k := range t.twiddle {
		s, c := math.Sincos(2 * math.Pi * (float64(k) + 0.125) / float64(2*n))
		scale := 1 / math.Sqrt(float64(n))
		t.twiddle[k] = complex(float32(c*scale), float32(s*scale))
		s, c = math.Sincos(2 * math.Pi * float64(k) / float64(n/2))
		t.roots[k] = complex(float32(c), float32(s))
	}
	return t
}

func lcI0(x float64) float64 {
	sum, term := 1.0, 1.0
	for k := 1; k < 100; k++ {
		term *= x * x / (4 * float64(k*k))
		sum += term
		if term < sum*1e-16 {
			break
		}
	}
	return sum
}

func lcWindows(sine, kbd []float32, alpha float64) {
	n := len(sine)
	var total float64
	for k := 0; k <= n; k++ {
		x := 2*float64(k)/float64(n) - 1
		total += lcI0(math.Pi * alpha * math.Sqrt(max(0, 1-x*x)))
		if k < n {
			kbd[k] = float32(total)
			sine[k] = float32(math.Sin(math.Pi * (float64(k) + .5) / float64(2*n)))
		}
	}
	for k := range kbd {
		kbd[k] = float32(math.Sqrt(float64(kbd[k]) / total))
	}
}

var lcFilterbank = sync.OnceValue(func() *lcFilterTables {
	t := new(lcFilterTables)
	t.long = lcNewTransform(1024)
	t.short = lcNewTransform(128)
	lcWindows(t.longWin[0][:], t.longWin[1][:], 4)
	lcWindows(t.shortWin[0][:], t.shortWin[1][:], 6)
	return t
})

func (t *lcTransform) inverse(dst, src []float32, scratch []complex64) {
	n := len(src)
	q := n / 2
	h := q / 2
	x := scratch[:q]
	for k := range x {
		x[k] = complex(src[n-1-2*k], src[2*k]) * t.twiddle[k]
	}
	t.fft(x, true)
	for k := range x {
		x[k] *= t.twiddle[k]
	}
	for k := 0; k < h; k++ {
		dst[2*k] = imag(x[h+k])
		dst[2*k+1] = -real(x[h-1-k])
		dst[q+2*k] = real(x[k])
		dst[q+2*k+1] = -imag(x[q-1-k])
		dst[n+2*k] = real(x[h+k])
		dst[n+2*k+1] = -imag(x[h-1-k])
		dst[n+q+2*k] = -imag(x[k])
		dst[n+q+2*k+1] = real(x[q-1-k])
	}
}

// fft performs an unnormalized complex FFT or IFFT in place.
func (t *lcTransform) fft(x []complex64, inverse bool) {
	q := len(x)
	for k, j := 0, 0; k < q; k++ {
		if k < j {
			x[k], x[j] = x[j], x[k]
		}
		bit := q >> 1
		for bit > 0 && j&bit != 0 {
			j ^= bit
			bit >>= 1
		}
		j ^= bit
	}
	for size := 2; size <= q; size *= 2 {
		half := size / 2
		stride := q / size
		for start := 0; start < q; start += size {
			for k := 0; k < half; k++ {
				root := t.roots[k*stride]
				if !inverse {
					root = complex(real(root), -imag(root))
				}
				a := x[start+k]
				b := x[start+k+half] * root
				x[start+k], x[start+k+half] = a+b, a-b
			}
		}
	}
}

func (d *Decoder) synth(c *lcChannel, dst []int16, ch int) {
	t := lcFilterbank()
	buf := d.windowed[:]
	i := &c.info
	prev, cur := c.prevShape, i.shape
	if i.seq == lcShort {
		clear(buf)
		for w := 0; w < 8; w++ {
			tmp := d.shortBuf[:]
			t.short.inverse(tmp, c.spec[w*128:(w+1)*128], d.fft[:])
			base := 448 + w*128
			shape := cur
			if w == 0 {
				shape = prev
			}
			for k := 0; k < 128; k++ {
				buf[base+k] += tmp[k] * t.shortWin[shape][k]
				buf[base+128+k] += tmp[128+k] * t.shortWin[cur][127-k]
			}
		}
	} else {
		t.long.inverse(buf, c.spec[:], d.fft[:])
		for k := 0; k < 1024; k++ {
			switch i.seq {
			case lcStop:
				if k < 448 {
					buf[k] = 0
				} else if k < 576 {
					buf[k] *= t.shortWin[prev][k-448]
				}
			default:
				buf[k] *= t.longWin[prev][k]
			}
			switch i.seq {
			case lcStart:
				if k >= 576 {
					buf[1024+k] = 0
				} else if k >= 448 {
					buf[1024+k] *= t.shortWin[cur][575-k]
				}
			default:
				buf[1024+k] *= t.longWin[cur][1023-k]
			}
		}
	}
	for k := 0; k < 1024; k++ {
		v := buf[k] + c.overlap[k]
		c.overlap[k] = buf[1024+k]
		dst[k*d.channels+ch] = lcPCM(v)
	}
	c.prevShape = cur
}

// Round to the nearest PCM sample, with ties away from zero. Keep the hot
// synthesis loop in float32 and clamp before converting to an integer.
func lcPCM(v float32) int16 {
	if v != v {
		return 0
	} // NaN on malformed input
	if v >= 32767 {
		return 32767
	}
	if v <= -32768 {
		return -32768
	}
	i := int32(v)
	switch delta := v - float32(i); {
	case delta >= .5:
		i++
	case delta <= -.5:
		i--
	}
	return int16(i)
}
