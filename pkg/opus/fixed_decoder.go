package opus

import (
	"errors"
	"io"
	"math"
	"time"
)

// FixedDecoder decodes to a fixed PCM sample rate and channel count.
// Create it with NewDecoder. Like Decoder, it is not safe for concurrent use.
// Conceal recovers explicitly reported losses using SILK, CELT, Hybrid or PCM concealment.
// DecodeFEC can recover complete or supported partial SILK and Hybrid LBRR.
type FixedDecoder struct {
	decoder        Decoder
	rate, channels int
	history        [2][96]int16
	plc            pcmPLC
}

// NewDecoder creates a decoder with fixed output rate (8, 12, 16, 24 or 48 kHz)
// and one or two interleaved channels. At lower rates a streaming low-pass
// filter and decimator add 1 ms of delay. The native-rate Decoder remains
// available for callers that handle resampling themselves.
func NewDecoder(sampleRate, channels int) (*FixedDecoder, error) {
	switch sampleRate {
	case 8000, 12000, 16000, 24000, 48000:
	default:
		return nil, errors.New("opus: unsupported decoder sample rate")
	}
	if channels != 1 && channels != 2 {
		return nil, errors.New("opus: expected one or two channels")
	}
	return &FixedDecoder{rate: sampleRate, channels: channels}, nil
}

// Reset discards all decoding and resampling history, retaining the format.
func (d *FixedDecoder) Reset() {
	*d = FixedDecoder{rate: d.rate, channels: d.channels}
}

// Decode returns the total number of interleaved int16 samples written.
// dst must hold up to 120 ms at the configured output rate and channel count.
// After PCM concealment, the first 2.5 ms are crossfaded into decoded audio.
// On error the output and decoder history are unchanged.
func (d *FixedDecoder) Decode(dst []int16, packet []byte) (int, error) {
	if d.rate == 0 {
		return 0, errors.New("opus: uninitialized fixed decoder")
	}

	// Decode at 48 kHz, including SILK resampling before transition mixing.
	// Keep the native decoder's transactional behavior for short buffers too.
	next := d.decoder
	var pcm [11520]int16
	n, _, channels, err := next.decode(pcm[:], packet, true)
	if err != nil {
		return 0, err
	}
	return d.writePCM(dst, pcm[:n], channels, &next)
}

// Convert decoded 48 kHz audio and commit the decoder state only on success.
func (d *FixedDecoder) writePCM(dst, pcm []int16, channels int, next *Decoder) (int, error) {
	frames := len(pcm) / channels
	ratio := 48000 / d.rate
	samples := frames / ratio * d.channels
	if len(dst) < samples {
		return 0, io.ErrShortBuffer
	}

	// Convert channel layout before downsampling, so the low-pass history
	// follows the configured output layout rather than the packet layout.
	var work [5760 + 96]int16
	for c := 0; c < d.channels; c++ {
		copy(work[:96], d.history[c][:])
		for i := 0; i < frames; i++ {
			x := pcm[i*channels]
			if channels == 2 {
				if d.channels == 1 {
					x = int16((int32(x) + int32(pcm[i*2+1])) >> 1)
				} else {
					x = pcm[i*2+c]
				}
			}
			work[96+i] = x
		}
		if ratio == 1 {
			for i := 0; i < frames; i++ {
				dst[i*d.channels+c] = work[96+i]
			}
		} else {
			coeffs := &fixedDecoderFIR[ratio]
			for i := 0; i < frames/ratio; i++ {
				var v float64
				for j, coef := range coeffs {
					v += coef * float64(work[i*ratio+j])
				}
				dst[i*d.channels+c] = int16(max(-32768, min(32767, math.RoundToEven(v))))
			}
			copy(d.history[c][:], work[frames:frames+96])
		}
	}
	d.decoder = *next
	d.plc.decoded(dst[:samples], d.rate, d.channels)
	return samples, nil
}

// Conceal generates PCM for a lost packet of known duration (2.5 to 120 ms,
// in 2.5 ms increments). The result counts interleaved samples, like Decode.
// SILK and Hybrid losses in 10 ms increments advance codec prediction
// and resampling state. Nonperiodic CELT losses use spectral noise concealment.
// Other losses use PCM extrapolation, fading to silence. Before Decode, output is silent.
// On error the output and decoder history are unchanged.
func (d *FixedDecoder) Conceal(dst []int16, duration time.Duration) (int, error) {
	if d.rate == 0 {
		return 0, errors.New("opus: uninitialized fixed decoder")
	}
	if duration < 2500*time.Microsecond || duration > 120*time.Millisecond || duration%(2500*time.Microsecond) != 0 {
		return 0, errors.New("opus: invalid loss duration")
	}
	samples := int(duration*time.Duration(d.rate)/time.Second) * d.channels
	if len(dst) < samples {
		return 0, io.ErrShortBuffer
	}

	// Do not resume native prediction partway through a gap after PCM
	// concealment, or while a CELT transition is pending.
	mode := d.decoder.mode
	native := mode == "celt" || ((mode == "silk" || mode == "hybrid") && duration%(10*time.Millisecond) == 0)
	if native && !d.decoder.prevRedundancy && d.plc.lost == 0 {
		// Randomized spectral noise is a poor replacement for periodic audio.
		// Keep the existing PCM pitch PLC until CELT pitch PLC is implemented.
		// Select once per gap, not from already concealed audio.
		if mode == "celt" && d.decoder.celt.lossDuration == 0 && d.plc.pitch(d.rate, d.channels) != 0 {
			d.plc.conceal(dst[:samples], d.rate, d.channels)
			return samples, nil
		}

		next := d.decoder
		var pcm [11520]int16
		channels := next.silk.count
		if mode == "celt" {
			channels = next.celt.channels
		}
		out := pcm[:int(duration*48000/time.Second)*channels]
		if mode == "celt" {
			next.concealCELT(out)
		} else {
			next.concealSILK(out)
		}
		return d.writePCM(dst, out, channels, &next)
	}

	d.plc.conceal(dst[:samples], d.rate, d.channels)
	return samples, nil
}

// Causal, unity-DC-gain windowed-sinc decimation filters. Their cutoff
// leaves room for the transition band below the output Nyquist frequency.
// These are output conversion filters, not the libopus native-rate decoder.
var fixedDecoderFIR = func() (table [7][97]float64) {
	for _, ratio := range [...]int{2, 3, 4, 6} {
		var sum float64
		cutoff := .45 / float64(ratio)
		for j := range table[ratio] {
			x := float64(j - 48)
			v := 2 * cutoff
			if x != 0 {
				v = math.Sin(2*math.Pi*cutoff*x) / (math.Pi * x)
			}
			v *= .5 + .5*math.Cos(math.Pi*x/48)
			table[ratio][j] = v
			sum += v
		}
		for j := range table[ratio] {
			table[ratio][j] /= sum
		}
	}
	return
}()
