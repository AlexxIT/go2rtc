package opus

import (
	"errors"
	"math"
)

// A Hybrid frame can contain a separate 5 ms CELT frame after its main
// range-coded payload. The main decoder must read raw bits from the shortened
// payload, while preserving the range state already read from the front.
func decodeHybridRedundancy(r *rangeDecoder) (data []byte, toSILK bool, err error) {
	if r.tell()+37 > len(r.data)*8 || !r.decodeBit(12) {
		return nil, false, nil
	}
	toSILK = r.decodeBit(1)
	n := int(r.decodeUint(256)) + 2
	end := len(r.data) - n
	if end < 0 || end*8 < r.tell() || r.failed {
		return nil, false, errors.New("opus: invalid transition redundancy")
	}
	data = r.data[end:]
	r.data = r.data[:end]
	return data, toSILK, nil
}

func (d *Decoder) decodeRedundancy(data []byte, f celtFrame, dst []int16) error {
	r := newRangeDecoder(data)
	f.lm, f.start = 1, 0
	return d.celt.decode(&r, f, dst[:240*f.channels])
}

// Fade the last 2.5 ms of one signal into the first 2.5 ms of the other.
func celtTransitionFade(dst, next []int16, channels int) {
	for i := 0; i < 120; i++ {
		w := celtWindow[i] * celtWindow[i]
		for c := 0; c < channels; c++ {
			j := i*channels + c
			dst[j] = int16(math.RoundToEven(float64((1-w)*float32(dst[j]) + w*float32(next[j]))))
		}
	}
}

// CELT and Hybrid have the same output rate. Commit a complete packet only
// after all its frames (including any redundant frames) have been decoded.
func (d *Decoder) decodeCELTPacket(dst []int16, frames [][]byte, f celtFrame, mode string) error {
	next := *d
	var pcm [11520]int16
	samples := f.samples() * f.channels
	for i, frame := range frames {
		r := newRangeDecoder(frame)
		out := pcm[i*samples : (i+1)*samples]
		if mode == "hybrid" {
			if next.mode == "celt" {
				next.silk = silkDecoder{}
				next.resampler = [2]silkResampler48{}
			}
			if err := next.decodeHybrid(&r, f, out); err != nil {
				return err
			}
		} else {
			if next.mode != "" && next.mode != "celt" && !next.prevRedundancy {
				next.celt = celtDecoder{}
			}
			if err := next.celt.decode(&r, f, out); err != nil {
				return err
			}
			next.prevRedundancy = false
			next.finalRange = r.rng
		}
		next.mode = mode
	}
	copy(dst, pcm[:samples*len(frames)])
	*d = next
	return nil
}
