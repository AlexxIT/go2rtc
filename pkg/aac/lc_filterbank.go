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

// forward is the transpose of the inverse MDCT permutation and rotations.
// The factor 2*N compensates for the 1/N normalization of inverse.
func (t *lcTransform) forward(dst, src []float32, scratch []complex64) {
	n := len(dst)
	q, h := n/2, n/4
	x := scratch[:q]
	clear(x)
	for k := 0; k < h; k++ {
		x[h+k] += complex(src[n+2*k], src[2*k])
		x[h-1-k] -= complex(src[2*k+1], src[n+2*k+1])
		x[k] += complex(src[q+2*k], -src[n+q+2*k])
		x[q-1-k] += complex(src[n+q+2*k+1], -src[q+2*k+1])
	}
	for k, z := range t.twiddle {
		x[k] *= complex(real(z), -imag(z))
	}
	t.fft(x, false)
	for k, z := range t.twiddle {
		v := x[k] * complex(real(z), -imag(z)) * complex(float32(2*n), 0)
		dst[n-1-2*k], dst[2*k] = real(v), imag(v)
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
			// The first butterfly in each group has a unit root.
			a, b := x[start], x[start+half]
			x[start], x[start+half] = a+b, a-b
			for k := 1; k < half; k++ {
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

// windowLong applies the long or transition window in either direction.
// prev and cur are the shapes of the left and right halves respectively.
func (t *lcFilterTables) windowLong(buf []float32, seq, prev, cur int) {
	left, right := buf[:AUTime], buf[AUTime:]
	if seq == lcStop {
		clear(left[:448])
		for k := range 128 {
			left[448+k] *= t.shortWin[prev][k]
		}
	} else {
		for k := range left {
			left[k] *= t.longWin[prev][k]
		}
	}
	if seq == lcStart {
		for k := range 128 {
			right[448+k] *= t.shortWin[cur][127-k]
		}
		clear(right[576:])
	} else {
		for k := range right {
			right[k] *= t.longWin[cur][AUTime-1-k]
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
		t.windowLong(buf, i.seq, prev, cur)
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
