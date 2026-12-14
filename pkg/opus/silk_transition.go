package opus

import (
	"errors"
	"math"
)

// Unlike Hybrid, SILK-only has no redundancy presence or length symbol.
// Any bytes left after rounding up the main range-coded layer belong to CELT.
func decodeSILKRedundancy(r *rangeDecoder) (data []byte, toSILK bool, err error) {
	if r.tell()+17 > len(r.data)*8 {
		return nil, false, nil
	}
	toSILK = r.decodeBit(1)
	end := (r.tell() + 7) / 8
	if r.failed || len(r.data)-end < 2 {
		return nil, false, errors.New("opus: invalid SILK transition redundancy")
	}
	data = r.data[end:]
	r.data = r.data[:end]
	return data, toSILK, nil
}

// Redundant CELT frames in SILK-only use the bandwidth of the SILK packet
// (mediumband uses the wideband CELT bands).
func silkTransitionFrame(rate, channels int) celtFrame {
	end := 17
	if rate == 8000 {
		end = 13
	}
	return celtFrame{lm: 1, end: end, channels: channels}
}

// The public decoder returns native-rate SILK, not delayed 48 kHz SILK.
// Convert the transition audio to that rate. Use a short windowed-sinc
// low-pass before decimation, in particular for mediumband CELT redundancy.
var silkTransitionFIR = func() (table [3][25]float64) {
	for k, ratio := range [...]int{6, 4, 3} {
		var sum float64
		for j := range table[k] {
			x := float64(j - 12)
			a := math.Pi * x / float64(ratio)
			v := 1 / float64(ratio)
			if a != 0 {
				v *= math.Sin(a) / a
			}
			v *= .5 + .5*math.Cos(math.Pi*x/12)
			table[k][j] = v
			sum += v
		}
		for j := range table[k] {
			table[k][j] /= sum
		}
	}
	return
}()

func silkTransitionPCM(dst, src []int16, rate, channels int) {
	ratio := 48000 / rate
	coeffs := &silkTransitionFIR[rate/4000-2]
	for i := 0; i < len(dst)/channels; i++ {
		for c := 0; c < channels; c++ {
			var v float64
			for j, coef := range coeffs {
				p := max(0, min(len(src)/channels-1, i*ratio+j-12))
				v += coef * float64(src[p*channels+c])
			}
			dst[i*channels+c] = int16(max(-32768, min(32767, math.RoundToEven(v))))
		}
	}
}

func silkTransitionFade(dst, next []int16, rate, channels int) {
	for i := 0; i < rate/400; i++ {
		w := celtWindow[i*(48000/rate)]
		w *= w
		for c := 0; c < channels; c++ {
			j := i*channels + c
			dst[j] = int16(math.RoundToEven(float64((1-w)*float32(dst[j]) + w*float32(next[j]))))
		}
	}
}

func (d *Decoder) decodeSILKPacket(dst []int16, frames [][]byte, rate, ms, channels int, fullRate bool) error {
	next := *d
	var pcm [11520]int16
	var native [1920]int16
	samples := rate * ms / 1000 * channels
	outRate := rate
	if fullRate {
		outRate = 48000
	}
	outSamples := outRate * ms / 1000 * channels
	for i, frame := range frames {
		r := newRangeDecoder(frame)
		if next.mode == "celt" {
			next.silk = silkDecoder{}
			next.resampler = [2]silkResampler48{}
		}
		next.prepareSILKResampler(rate, channels)
		out := pcm[i*outSamples : (i+1)*outSamples]
		next.silk.decode(&r, native[:samples], rate, min(ms, 20)/5, max(1, ms/20), channels)
		if fullRate {
			for c := 0; c < channels; c++ {
				next.resampler[c].processRate(out[c:], native[c:samples], channels, rate)
			}
		} else {
			copy(out, native[:samples])
			// Keep the WB resampler warm for a later SILK -> Hybrid transition.
			if rate == 16000 {
				var discard [5760]int16
				for c := 0; c < channels; c++ {
					next.resampler[c].process(discard[c:3*samples], native[c:samples], channels)
				}
			}
		}
		if err := next.finishSILK(&r, out, rate, outRate, channels); err != nil {
			return err
		}
		next.mode = "silk"
	}
	copy(dst, pcm[:len(dst)])
	*d = next
	return nil
}

func (d *Decoder) finishSILK(r *rangeDecoder, dst []int16, rate, outRate, channels int) error {
	data, toSILK, err := decodeSILKRedundancy(r)
	if err != nil {
		return err
	}
	d.finalRange = r.rng
	previous := d.prevRedundancy
	d.prevRedundancy = len(data) != 0 && !toSILK
	if d.mode == "hybrid" && !(len(data) != 0 && toSILK) {
		// Finish the pending MDCT overlap with a silent 2.5 ms frame. The
		// low-pass removes most of the high band before native-rate mixing.
		f := silkTransitionFrame(rate, channels)
		f.lm = 0
		silence := newRangeDecoder([]byte{255, 255})
		var tail [240]int16
		if err := d.celt.decode(&silence, f, tail[:120*channels]); err != nil {
			return err
		}
		var native [240]int16
		n := outRate / 400 * channels
		if outRate == 48000 {
			copy(native[:n], tail[:n])
		} else {
			silkTransitionPCM(native[:n], tail[:120*channels], rate, channels)
		}
		for i, v := range native[:n] {
			dst[i] = int16(max(-32768, min(32767, int(dst[i])+int(v))))
		}
	}
	if len(data) == 0 {
		d.celt = celtDecoder{}
		return nil
	}
	if !toSILK {
		d.celt = celtDecoder{}
	}
	var transition [480]int16
	if err := d.decodeRedundancy(data, silkTransitionFrame(rate, channels), transition[:]); err != nil {
		return err
	}
	d.finalRange ^= d.celt.seed
	if toSILK && d.mode == "silk" && !previous {
		// A lost preceding transition makes this incoming audio unusable.
		return nil
	}
	var native [480]int16
	n := outRate / 200 * channels
	if outRate == 48000 {
		copy(native[:n], transition[:n])
	} else {
		silkTransitionPCM(native[:n], transition[:240*channels], rate, channels)
	}
	half := n / 2
	if toSILK {
		copy(dst, native[:half])
		silkTransitionFade(native[half:n], dst[half:], outRate, channels)
		copy(dst[half:n], native[half:n])
	} else {
		silkTransitionFade(dst[len(dst)-half:], native[half:n], outRate, channels)
	}
	return nil
}
