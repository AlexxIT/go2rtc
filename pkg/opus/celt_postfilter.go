package opus

import "math"

// See celt_energy_tables.go for the libopus copyright and license notice.

const celtPitchHistory = 1024

// Keep 2048 synthesis samples for CELT PLC pitch search, independently
// of the shorter history required by the encoder pitch filter.
const celtDecodeHistory = 2048

var celtTapGains = [3][3]float32{
	{0.306640625, 0.217041015625, 0.129638671875},
	{0.4638671875, 0.26806640625, 0},
	{0.7998046875, 0.10009765625, 0},
}

type celtPitchFilter struct {
	pitch, gain, tapset int
}

func (p celtPitchFilter) contribution(x []float32, i int) float32 {
	if p.gain == 0 {
		return 0
	}
	j := i - max(15, p.pitch)
	g := celtTapGains[p.tapset]
	return float32(p.gain) * .09375 * (g[0]*x[j] + g[1]*(x[j-1]+x[j+1]) + g[2]*(x[j-2]+x[j+2]))
}

// Filter in place: delayed samples include the output of earlier filter
// iterations. The squared MDCT window crossfades the two pitch filters.
func celtCombFilter(x []float32, start, end int, old, next celtPitchFilter) {
	if old.gain == 0 && next.gain == 0 {
		return
	}
	for i := start; i < end; i++ {
		v := next.contribution(x, i)
		if old != next && i-start < celtOverlap {
			w := celtWindow[i-start]
			w *= w
			v = (1-w)*old.contribution(x, i) + w*v
		}
		x[i] += v
	}
}

type celtPostfilterState struct {
	history      [2][celtDecodeHistory]float32
	memory       [2]float32
	old, current celtPitchFilter
}

// process filters planar MDCT output and writes interleaved 48 kHz PCM.
// History is stored before de-emphasis and is independent of PCM clipping.
func (s *celtPostfilterState) process(f celtFrame, h celtHeader, pcm *[2][960]float32, dst []int16) {
	s.processMix(f, h, pcm, dst, nil)
}

// Mix SILK after CELT de-emphasis, but before final rounding and clipping.
func (s *celtPostfilterState) processMix(f celtFrame, h celtHeader, pcm *[2][960]float32, dst, low []int16) {
	n := f.samples()
	next := celtPitchFilter{h.pitch, h.gain, h.tapset}
	var work [celtDecodeHistory + 960]float32
	for c := 0; c < f.channels; c++ {
		copy(work[:celtDecodeHistory], s.history[c][:])
		copy(work[celtDecodeHistory:], pcm[c][:n])
		celtCombFilter(work[:], celtDecodeHistory, celtDecodeHistory+120, s.old, s.current)
		if f.lm != 0 {
			celtCombFilter(work[:], celtDecodeHistory+120, celtDecodeHistory+n, s.current, next)
		}
		s.writeChannel(work[:n+celtDecodeHistory], c, f.channels, dst, low)
	}

	// The current parameters take effect one short block later. For a
	// 2.5 ms frame, the transition to them is deferred to the next frame.
	s.old, s.current = s.current, next
	if f.lm != 0 {
		s.old = next
	}
}

// Noise concealment does not apply or update the pitch postfilter. It still
// advances the history used by the next decoded frame and the de-emphasis.
func (s *celtPostfilterState) processNoise(f celtFrame, pcm *[2][960]float32, dst []int16) {
	n := f.samples()
	var work [celtDecodeHistory + 960]float32
	for c := 0; c < f.channels; c++ {
		copy(work[:celtDecodeHistory], s.history[c][:])
		copy(work[celtDecodeHistory:], pcm[c][:n])
		s.writeChannel(work[:n+celtDecodeHistory], c, f.channels, dst, nil)
	}
}

func (s *celtPostfilterState) writeChannel(work []float32, c, channels int, dst, low []int16) {
	copy(s.history[c][:], work[len(work)-celtDecodeHistory:])
	m := s.memory[c]
	for i, v := range work[celtDecodeHistory:] {
		v += m
		m = .85 * v
		if low != nil {
			v += float32(low[i*channels+c])
		}
		dst[i*channels+c] = int16(max(-32768, min(32767, math.RoundToEven(float64(v)))))
	}
	s.memory[c] = m
}
