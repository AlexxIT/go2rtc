// Package aec removes a loudspeaker's echo from a microphone signal when the signal the speaker
// played (the reference) is known, sample-aligned with the microphone. Some cameras report both
// during two-way talk, for example Reolink cameras in mixAudioStream talk mode.
//
// It is a partitioned-block frequency-domain adaptive filter (overlap-save) with a foreground and a
// background copy, so speech near the microphone during a talk (double talk) does not wreck the echo
// path estimate, followed by a coherence-based residual echo suppressor per frequency bin. Written
// for 16 kHz mono; the filter covers echo delays up to 160 ms.
package aec

import (
	"errors"
	"math"
	"math/cmplx"
)

const (
	// Block is the number of samples processed at a time (16 ms at 16 kHz).
	Block   = 256
	fftSize = 2 * Block
	// partitions cover 160 ms of echo path: on a Reolink Video Doorbell the echo arrives 81 ms after
	// the reference, and the rest is room for its tail
	partitions = 10

	mu          = 1.0   // adaptation step of the background filter, normalised over all partitions
	delta       = 1e4   // regularisation of the per-bin normalisation
	gMin        = 0.1   // strongest suppression of a residual echo bin (-20 dB)
	over        = 3.0   // exponent on the coherence gain: higher suppresses residual echo harder
	alpha       = 0.8   // smoothing of the spectra per block
	worseBlocks = 30    // blocks of both filters doing 25 % worse than nothing before they restart (0.5 s)
	floor       = 1e-10 // keeps divisions finite
)

// Canceller holds the state of one echo canceller. Use New, and a new Canceller for each talk
// session. A Canceller is not safe for concurrent use.
type Canceller struct {
	f   *fft
	reg float64

	xPrev [Block]float64           // previous reference block
	xs    [partitions][]complex128 // reference spectra, newest first
	wf    [partitions][]complex128 // foreground filter (produces the output)
	wb    [partitions][]complex128 // background filter (always adapts)
	power []float64                // smoothed reference power per bin

	df, db, dd float64 // smoothed block energies: foreground error, background error, microphone
	better     int     // consecutive blocks the background beat the foreground
	worse      int     // consecutive blocks both filters did worse than no filter

	// residual suppressor
	ePrev, dPrev  [Block]float64 // previous linear error and microphone blocks
	xHist         []float64      // recent reference, long enough for the filter span
	delay         int            // echo delay read from the filter (samples)
	blocks        int
	sxx, see, sdd []float64        // smoothed power spectra
	sxe, sde      []complex128     // smoothed cross spectra
	win           [fftSize]float64 // sqrt-Hann, analysis and synthesis
	olap          [Block]float64   // overlap-add tail
	gain          []float64        // smoothed suppression gain per bin

	buf, errSpec []complex128 // scratch
	sE, sD, sX   []complex128 // scratch of the suppressor
}

// New returns a canceller. delayHint is the expected echo delay in samples, or 0 when unknown; the
// canceller measures it anyway, a hint only helps the first second of the first talk (1289 on a
// Reolink Video Doorbell PoE).
func New(delayHint int) *Canceller {
	bins := fftSize/2 + 1
	c := &Canceller{
		f:       newFFT(fftSize),
		power:   make([]float64, fftSize),
		gain:    make([]float64, bins),
		buf:     make([]complex128, fftSize),
		errSpec: make([]complex128, fftSize),
		sE:      make([]complex128, fftSize),
		sD:      make([]complex128, fftSize),
		sX:      make([]complex128, fftSize),
	}
	for p := 0; p < partitions; p++ {
		c.xs[p] = make([]complex128, fftSize)
		c.wf[p] = make([]complex128, fftSize)
		c.wb[p] = make([]complex128, fftSize)
	}
	for i := range c.win {
		c.win[i] = math.Sqrt(0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/fftSize))
	}
	for i := range c.gain {
		c.gain[i] = 1
	}
	c.xHist = make([]float64, (partitions+2)*Block)
	c.sxx, c.see, c.sdd = make([]float64, bins), make([]float64, bins), make([]float64, bins)
	c.sxe, c.sde = make([]complex128, bins), make([]complex128, bins)
	if delayHint > 0 && delayHint < partitions*Block {
		c.delay = delayHint
	}
	return c
}

// Process removes the echo of ref from mic and writes the result to out. All three must have the
// same length, a multiple of Block: the caller buffers to whole blocks. out may be mic itself. The
// output lags the input by Block samples. Delays are counted in samples; the 160 ms span holds at
// 16 kHz.
func (c *Canceller) Process(mic, ref, out []int16) error {
	if len(mic) != len(ref) || len(out) != len(mic) || len(mic)%Block != 0 {
		return errors.New("aec: mic, ref and out must have the same length, a multiple of Block")
	}
	var d, x, e [Block]float64
	for off := 0; off < len(mic); off += Block {
		for i := 0; i < Block; i++ {
			d[i] = float64(mic[off+i])
			x[i] = float64(ref[off+i])
		}
		c.cancel(&d, &x, &e)
		copy(c.xHist, c.xHist[Block:])
		copy(c.xHist[len(c.xHist)-Block:], x[:])
		if c.blocks++; c.blocks%32 == 0 {
			c.estimateDelay()
		}
		res := c.suppress(&d, &e)
		for i, v := range res {
			out[off+i] = int16(math.Max(-32768, math.Min(32767, math.Round(v))))
		}
	}
	return nil
}

// cancel runs both adaptive filters on one block and leaves the foreground error in e.
func (c *Canceller) cancel(d, x, e *[Block]float64) {
	// newest reference spectrum: FFT of the previous and the current block
	last := c.xs[partitions-1]
	copy(c.xs[1:], c.xs[:partitions-1])
	c.xs[0] = last
	for i := 0; i < Block; i++ {
		c.xs[0][i] = complex(c.xPrev[i], 0)
		c.xs[0][Block+i] = complex(x[i], 0)
	}
	copy(c.xPrev[:], x[:])
	c.f.transform(c.xs[0], false)
	var mean float64
	for k := range c.power {
		c.power[k] = 0.9*c.power[k] + 0.1*real(c.xs[0][k]*cmplx.Conj(c.xs[0][k]))
		mean += c.power[k]
	}
	// regularise against the average power, so a bin the reference barely touched (a tone trains
	// one frequency) does not get a huge step when speech reaches it
	c.reg = mean/float64(len(c.power)) + delta

	var eb [Block]float64
	c.filter(c.wb, d, &eb)
	c.filter(c.wf, d, e)

	// adapt the background filter on its own error
	for i := range c.buf {
		c.buf[i] = 0
	}
	for i := 0; i < Block; i++ {
		c.buf[Block+i] = complex(eb[i], 0)
	}
	c.f.transform(c.buf, false)
	copy(c.errSpec, c.buf)
	errSpec := c.errSpec
	for p := 0; p < partitions; p++ {
		for k := range c.buf {
			step := complex(mu/(partitions*c.power[k]+c.reg), 0)
			c.buf[k] = c.wb[p][k] + step*cmplx.Conj(c.xs[p][k])*errSpec[k]
		}
		// gradient constraint: keep the filter causal and Block taps long
		c.f.transform(c.buf, true)
		for i := Block; i < fftSize; i++ {
			c.buf[i] = 0
		}
		c.f.transform(c.buf, false)
		copy(c.wb[p], c.buf)
	}

	// foreground / background control
	var sd, sf, sb float64
	for i := 0; i < Block; i++ {
		sd += d[i] * d[i]
		sf += e[i] * e[i]
		sb += eb[i] * eb[i]
	}
	c.dd = 0.7*c.dd + 0.3*sd
	c.df = 0.7*c.df + 0.3*sf
	c.db = 0.7*c.db + 0.3*sb
	if c.df > 1.25*c.dd+floor && c.db > 1.25*c.dd+floor {
		c.worse++
	} else {
		c.worse = 0
	}
	switch {
	case c.db < 0.7*c.df && c.db < c.dd:
		if c.better++; c.better >= 3 {
			for p := range c.wf {
				copy(c.wf[p], c.wb[p])
			}
			c.df = c.db
			c.better = 0
			// a better foreground: read the echo delay now, not only on the block counter, so the
			// suppressor works from the first second of a talk
			c.estimateDelay()
		}
	case c.worse >= worseBlocks:
		// both filters have done worse than doing nothing for a while: the echo path changed
		// (the speaker got quieter or went silent). Start over; copying the foreground back
		// would lock it up. Until then the background is reset to the foreground every block
		// (the case below), so this takes worseBlocks, about 0.5 s.
		for p := range c.wb {
			clear(c.wb[p])
			clear(c.wf[p])
		}
		c.df, c.db = c.dd, c.dd
		c.better, c.worse = 0, 0
	case c.db > 2*c.dd+floor:
		// the background diverged (speech at the camera): start it again from the foreground
		for p := range c.wb {
			copy(c.wb[p], c.wf[p])
		}
		c.db = c.df
		c.better = 0
	default:
		c.better = 0
	}
}

// filter computes the echo estimate of w for the current block and leaves d - estimate in e.
func (c *Canceller) filter(w [partitions][]complex128, d, e *[Block]float64) {
	for k := range c.buf {
		var s complex128
		for p := 0; p < partitions; p++ {
			s += w[p][k] * c.xs[p][k]
		}
		c.buf[k] = s
	}
	c.f.transform(c.buf, true)
	for i := 0; i < Block; i++ {
		e[i] = d[i] - real(c.buf[Block+i])
	}
}

// suppress attenuates what is left of the echo in e, bin by bin, by coherence: where the error
// still looks like the (delayed) reference it is echo, where it looks like the microphone it is
// sound at the camera. This holds even where the linear filter falls short (a small speaker
// distorts). It returns the previous output block (overlap-add of 50 % frames).
func (c *Canceller) suppress(d, e *[Block]float64) [Block]float64 {
	E, D, X := c.sE, c.sD, c.sX // every element is written below
	// the reference frame that lines up with the echo in this error frame
	end := len(c.xHist) - c.delay
	for i := 0; i < fftSize; i++ {
		var xv float64
		if j := end - fftSize + i; j >= 0 {
			xv = c.xHist[j]
		}
		X[i] = complex(xv*c.win[i], 0)
	}
	for i := 0; i < Block; i++ {
		E[i] = complex(c.ePrev[i]*c.win[i], 0)
		E[Block+i] = complex(e[i]*c.win[Block+i], 0)
		D[i] = complex(c.dPrev[i]*c.win[i], 0)
		D[Block+i] = complex(d[i]*c.win[Block+i], 0)
	}
	copy(c.ePrev[:], e[:])
	copy(c.dPrev[:], d[:])
	c.f.transform(E, false)
	c.f.transform(D, false)
	c.f.transform(X, false)

	for k := 0; k <= fftSize/2; k++ {
		ee := real(E[k] * cmplx.Conj(E[k]))
		c.sxx[k] = alpha*c.sxx[k] + (1-alpha)*real(X[k]*cmplx.Conj(X[k]))
		c.see[k] = alpha*c.see[k] + (1-alpha)*ee
		c.sdd[k] = alpha*c.sdd[k] + (1-alpha)*real(D[k]*cmplx.Conj(D[k]))
		c.sxe[k] = complex(alpha, 0)*c.sxe[k] + complex(1-alpha, 0)*X[k]*cmplx.Conj(E[k])
		c.sde[k] = complex(alpha, 0)*c.sde[k] + complex(1-alpha, 0)*D[k]*cmplx.Conj(E[k])
		cxe := real(c.sxe[k]*cmplx.Conj(c.sxe[k])) / (c.sxx[k]*c.see[k] + floor)
		cde := real(c.sde[k]*cmplx.Conj(c.sde[k])) / (c.sdd[k]*c.see[k] + floor)
		g := math.Min(cde, 1-cxe)
		g = math.Max(gMin, math.Pow(math.Max(g, 0), over))
		if c.see[k] < 1 {
			// nothing left in this bin (digital silence): no reason to hold the gain down for
			// the first sound after it
			g = 1
		}
		// fall fast, rise a little slower
		if g < c.gain[k] {
			c.gain[k] = g
		} else {
			c.gain[k] = 0.5*c.gain[k] + 0.5*g
		}
		E[k] *= complex(c.gain[k], 0)
		if k > 0 && k < fftSize/2 {
			E[fftSize-k] = cmplx.Conj(E[k])
		}
	}
	c.f.transform(E, true)
	var out [Block]float64
	for i := 0; i < Block; i++ {
		out[i] = c.olap[i] + real(E[i])*c.win[i]
		c.olap[i] = real(E[Block+i]) * c.win[Block+i]
	}
	return out
}

// estimateDelay reads the echo delay from the peak of the foreground filter.
func (c *Canceller) estimateDelay() {
	best, at, sum := 0.0, -1, 0.0
	for p := 0; p < partitions; p++ {
		copy(c.buf, c.wf[p])
		c.f.transform(c.buf, true)
		for i := 0; i < Block; i++ {
			v := math.Abs(real(c.buf[i]))
			sum += v
			if v > best {
				best, at = v, p*Block+i
			}
		}
	}
	// only a clear peak: a filter that is still mostly noise keeps the previous delay
	if at >= 0 && best > 8*sum/float64(partitions*Block) {
		c.delay = at
	}
}
