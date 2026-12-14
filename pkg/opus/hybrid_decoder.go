package opus

import "errors"

// decodeHybrid reads both layers from a single range decoder. The SILK
// layer always uses 16 kHz, and CELT starts at band 17 (8 kHz).
func (d *Decoder) decodeHybrid(r *rangeDecoder, f celtFrame, dst []int16) error {
	var native [320 * 2]int16
	n := f.samples() / 3
	d.silk.decode(r, native[:n*f.channels], 16000, n/80, 1, f.channels)
	if r.failed || r.tell() > len(r.data)*8 {
		return errors.New("opus: invalid hybrid SILK layer")
	}

	// Transition redundancy is a separate 5 ms CELT frame at the end of
	// the payload. It requires mode-transition handling, not normal PVQ.
	if r.tell()+37 <= len(r.data)*8 && r.decodeBit(12) {
		return errors.New("opus: hybrid transition redundancy not supported")
	}

	var low [960 * 2]int16
	for c := 0; c < f.channels; c++ {
		d.resampler[c].process(low[c:f.samples()*f.channels], native[c:n*f.channels], f.channels)
	}
	return d.celt.decodeMix(r, f, dst, low[:f.samples()*f.channels])
}

func (d *Decoder) decodeHybridPacket(dst []int16, frames [][]byte, f celtFrame) error {
	next := *d
	var pcm [48000 * 120 / 1000 * 2]int16
	samples := f.samples() * f.channels
	for i, frame := range frames {
		r := newRangeDecoder(frame)
		if err := next.decodeHybrid(&r, f, pcm[i*samples:(i+1)*samples]); err != nil {
			return err
		}
	}
	copy(dst, pcm[:samples*len(frames)])
	*d = next
	return nil
}
