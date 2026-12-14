package opus

import "errors"

// decodeHybrid reads both layers from a single range decoder. The SILK
// layer always uses 16 kHz, and CELT starts at band 17 (8 kHz).
func (d *Decoder) decodeHybrid(r *rangeDecoder, f celtFrame, dst []int16) error {
	var native [320 * 2]int16
	n := f.samples() / 3
	d.prepareSILKResampler(16000, f.channels)
	d.silk.decode(r, native[:n*f.channels], 16000, n/80, 1, f.channels)
	if r.failed || r.tell() > len(r.data)*8 {
		return errors.New("opus: invalid hybrid SILK layer")
	}

	redundant, toSILK, err := decodeHybridRedundancy(r)
	if err != nil {
		return err
	}
	var transition [480]int16
	var redundantRange uint32
	if len(redundant) != 0 && toSILK {
		if err := d.decodeRedundancy(redundant, f, transition[:]); err != nil {
			return err
		}
		redundantRange = d.celt.seed
	}
	if d.mode != "" && d.mode != "hybrid" && !d.prevRedundancy {
		d.celt = celtDecoder{}
	}

	var low [960 * 2]int16
	for c := 0; c < f.channels; c++ {
		d.resampler[c].process(low[c:f.samples()*f.channels], native[c:n*f.channels], f.channels)
	}
	if err := d.celt.decodeMix(r, f, dst, low[:f.samples()*f.channels]); err != nil {
		return err
	}
	d.prevRedundancy = len(redundant) != 0 && !toSILK
	if d.prevRedundancy {
		d.celt = celtDecoder{}
		if err := d.decodeRedundancy(redundant, f, transition[:]); err != nil {
			return err
		}
		redundantRange = d.celt.seed
		celtTransitionFade(dst[len(dst)-120*f.channels:], transition[120*f.channels:], f.channels)
	} else if len(redundant) != 0 && toSILK {
		copy(dst, transition[:120*f.channels])
		celtTransitionFade(transition[120*f.channels:], dst[120*f.channels:], f.channels)
		copy(dst[120*f.channels:], transition[120*f.channels:240*f.channels])
	}
	d.finalRange = r.rng ^ redundantRange
	return nil
}
