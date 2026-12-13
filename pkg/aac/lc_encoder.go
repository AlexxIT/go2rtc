package aac

import (
	"math"
	"slices"

	"github.com/AlexxIT/go2rtc/pkg/bits"
)

// Encoder encodes one interleaved PCM frame into a raw AAC-LC access unit.
// It has one frame of algorithmic delay and is not safe for concurrent use.
// It targets an average bitrate ceiling, not constant-size access units.
type Encoder struct {
	rate, channels                        int
	ch                                    []lcEncodeChannel
	seq                                   int
	frameBytes, frameRemainder, remainder int
	fft                                   [512]complex64
	window                                [2048]float32
	ms                                    [64]bool
}

type lcEncodeChannel struct {
	prev              [AUTime]int16
	spec, pow         [AUTime]float32
	quant             [AUTime]int16
	base, scale, cost [64]int
	books             [64]byte
	maxSFB            int
	gain              int
}

// NewEncoder accepts the standard AAC sample rates and one or two channels.
// bitrate is the total target bitrate in bits per second.
func NewEncoder(sampleRate uint32, channels, bitrate int) (*Encoder, error) {
	rate := -1
	for i, hz := range sampleRates[:13] {
		if hz == sampleRate {
			rate = i
			break
		}
	}
	if rate < 0 || channels < 1 || channels > 2 || bitrate < 8000 || int64(bitrate) > int64(sampleRate)*6*int64(channels) {
		return nil, errLCUnsupported
	}
	// Even at the maximum bitrate, bitrate*AUTime fits in a signed 32-bit int.
	// Precompute the byte budget to avoid 64-bit division on each frame.
	n, denom := bitrate*AUTime, int(sampleRate)*8
	return &Encoder{rate: rate, channels: channels, frameBytes: n / denom, frameRemainder: n % denom, ch: make([]lcEncodeChannel, channels)}, nil
}

func (e *Encoder) SampleRate() uint32 { return sampleRates[e.rate] }
func (e *Encoder) Channels() int      { return e.channels }
func (e *Encoder) FrameSize() int     { return AUTime }
func (e *Encoder) Config() []byte {
	return EncodeConfig(TypeAACLC, e.SampleRate(), byte(e.channels), false)
}

// Reset discards the analysis history and bitrate rounding remainder.
func (e *Encoder) Reset() {
	for i := range e.ch {
		clear(e.ch[i].prev[:])
	}
	e.seq, e.remainder = lcLong, 0
}

// Encode appends a raw access unit. src must contain exactly FrameSize()*Channels()
// samples. To drain the delayed audio at end of stream, encode one zero frame.
func (e *Encoder) Encode(dst []byte, src []int16) ([]byte, error) {
	if len(src) != AUTime*e.channels {
		return dst, errLCData
	}
	// Detect a sudden rise in energy in 128-sample blocks. The second half of
	// the analysis window supplies the lookahead needed for a long-start window.
	attack := false
	for ch := range e.ch {
		if lcAttack(e.ch[ch].prev[:], src[ch:], e.channels) {
			attack = true
		}
	}
	switch e.seq {
	case lcStart:
		e.seq = lcShort
	case lcShort:
		if !attack {
			e.seq = lcStop
		}
	default:
		if attack {
			e.seq = lcStart
		} else {
			e.seq = lcLong
		}
	}
	bands, windows := lcLongBands[e.rate], 1
	if e.seq == lcShort {
		bands, windows = lcShortBands[e.rate], 8
	}
	for ch := range e.ch {
		e.analyze(&e.ch[ch], src[ch:], e.channels)
	}
	clear(e.ms[:])
	if e.channels == 2 {
		e.stereo(bands, windows)
	}
	for ch := range e.ch {
		e.ch[ch].prepare(bands, windows)
	}
	budget := e.nextBudget()
	// The budget is deliberately a ceiling; silence needs only a small AU.
	// Raise the common quantization offset until the complete coded AU fits.
	lo, hi := -24, 256
	for lo < hi {
		mid := lo + (hi-lo)/2
		if e.quantize(bands, windows, mid) <= budget {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	n := e.quantize(bands, windows, lo)
	// At the maximum offset every coefficient quantizes to zero and the
	// minimum bitrate guarantees room for the channel headers.
	if n > budget {
		return dst, errLCData
	}
	// All size decisions precede writing, so the caller's buffer is never grown
	// repeatedly during the quantizer search.
	dst = slices.Grow(dst, n/8)
	w := bits.NewWriter(dst)
	if e.channels == 1 {
		w.WriteBits8(0, 3) // SCE
		w.WriteBits8(0, 4) // element tag
		e.writeChannel(w, &e.ch[0], bands, windows, false)
	} else {
		w.WriteBits8(1, 3) // CPE
		w.WriteBits8(0, 4)
		w.WriteBit(1) // common window
		maxSFB := max(e.ch[0].maxSFB, e.ch[1].maxSFB)
		e.writeInfo(w, maxSFB)
		mask := e.msMask(maxSFB)
		w.WriteBits8(byte(mask), 2)
		if mask == 1 {
			for s := 0; s < maxSFB; s++ {
				w.WriteBool(e.ms[s])
			}
		}
		for ch := range e.ch {
			e.writeChannel(w, &e.ch[ch], bands, windows, true)
		}
	}
	w.WriteBits8(7, 3) // END, zero padding in bits.Writer
	return w.Bytes(), nil
}

func (e *Encoder) nextBudget() int {
	// Carry fractional bits between frames, but do not borrow from later frames.
	budget := e.frameBytes * 8
	e.remainder += e.frameRemainder
	if denom := int(e.SampleRate()) * 8; e.remainder >= denom {
		e.remainder -= denom
		budget += 8
	}
	return budget
}

func lcAttack(prev []int16, src []int16, stride int) bool {
	var last uint64
	for _, v := range prev[896:] {
		last += uint64(int32(v) * int32(v))
	}
	for b := 0; b < 8; b++ {
		var energy uint64
		for k := 0; k < 128; k++ {
			v := int32(src[(b*128+k)*stride])
			energy += uint64(v * v)
		}
		// Ignore low-level changes; compare adjacent block energies, not peaks.
		if energy > 16*last && energy > 128*256*256 {
			return true
		}
		last = energy
	}
	return false
}

func (e *Encoder) analyze(c *lcEncodeChannel, src []int16, stride int) {
	t := lcFilterbank()
	// The long input is previous PCM followed by current PCM.
	for k := range c.prev {
		v := src[k*stride]
		e.window[k], e.window[AUTime+k] = float32(c.prev[k]), float32(v)
		c.prev[k] = v
	}
	if e.seq == lcShort {
		var tmp [256]float32
		for w := 0; w < 8; w++ {
			off := 448 + w*128
			for k := 0; k < 128; k++ {
				tmp[k] = e.window[off+k] * t.shortWin[0][k]
				tmp[128+k] = e.window[off+128+k] * t.shortWin[0][127-k]
			}
			t.short.forward(c.spec[w*128:(w+1)*128], tmp[:], e.fft[:])
		}
		return
	}
	for k := 0; k < 1024; k++ {
		if e.seq == lcStop {
			if k < 448 {
				e.window[k] = 0
			} else if k < 576 {
				e.window[k] *= t.shortWin[0][k-448]
			}
		} else {
			e.window[k] *= t.longWin[0][k]
		}
		if e.seq == lcStart {
			if k >= 576 {
				e.window[1024+k] = 0
			} else if k >= 448 {
				e.window[1024+k] *= t.shortWin[0][575-k]
			}
		} else {
			e.window[1024+k] *= t.longWin[0][1023-k]
		}
	}
	t.long.forward(c.spec[:], e.window[:], e.fft[:])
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

// Classical M/S stereo: encode correlated bands as (L+R)/2 and (L-R)/2.
func (e *Encoder) stereo(bands []int, windows int) {
	l, r := &e.ch[0].spec, &e.ch[1].spec
	width := AUTime / windows
	for s := 0; s < len(bands)-1; s++ {
		var ll, rr, lr float64
		for w := 0; w < windows; w++ {
			for k := w*width + bands[s]; k < w*width+bands[s+1]; k++ {
				a, b := float64(l[k]), float64(r[k])
				ll += a * a
				rr += b * b
				lr += a * b
			}
		}
		if math.Abs(lr) <= .7*math.Sqrt(ll*rr) {
			continue
		}
		e.ms[s] = true
		for w := 0; w < windows; w++ {
			for k := w*width + bands[s]; k < w*width+bands[s+1]; k++ {
				a, b := l[k], r[k]
				l[k], r[k] = (a+b)*.5, (a-b)*.5
			}
		}
	}
}

// prepare uses a deliberately simple energy masking model: each band's RMS,
// with a small contribution from adjacent bands. No prediction, adaptive
// threshold feedback, or modern rate-distortion search is used.
func (c *lcEncodeChannel) prepare(bands []int, windows int) {
	var energy [64]float64
	var peakEnergy float64
	width := AUTime / windows
	for s := 0; s < len(bands)-1; s++ {
		for w := 0; w < windows; w++ {
			for k := w*width + bands[s]; k < w*width+bands[s+1]; k++ {
				v := math.Abs(float64(c.spec[k]))
				energy[s] += v * v
				// x^(3/4) = sqrt(x * sqrt(x)).
				c.pow[k] = float32(math.Sqrt(v * math.Sqrt(v)))
			}
		}
		energy[s] /= float64(windows * (bands[s+1] - bands[s]))
		peakEnergy = max(peakEnergy, energy[s])
	}
	for s := 0; s < len(bands)-1; s++ {
		// A 15 dB energy floor relative to the strongest band avoids spending bits on
		// small spectral leakage from strong tones.
		mask := max(energy[s], peakEnergy*.03)
		if s > 0 {
			mask += .01 * energy[s-1]
		}
		if s+1 < len(bands)-1 {
			mask += .01 * energy[s+1]
		}
		// A fixed relative noise target before bitrate adjustment. The
		// 3/4-power quantizer requires a scale proportional to signal amplitude.
		scale := math.Sqrt(mask) * .053
		if scale < 1 {
			scale = 1
		}
		c.base[s] = max(0, min(255, 100+int(math.Round(4*math.Log2(scale)))))
	}
}
