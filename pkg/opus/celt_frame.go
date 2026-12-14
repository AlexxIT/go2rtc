package opus

// See celt_energy_tables.go for the libopus copyright and license notice.

// Band boundaries in MDCT bins for a 2.5 ms block at 48 kHz.
// A long frame scales these boundaries by 1 << lm.
var celtBands = [...]int{0, 1, 2, 3, 4, 5, 6, 7, 8, 10, 12, 14, 16, 20, 24, 28, 34, 40, 48, 60, 78, 100}

const celtBandCount = len(celtBands) - 1

type celtFrame struct {
	lm, start, end, channels int
}

// CELT always operates at 48 kHz internally, including the CELT portion
// of a hybrid frame. SILK-only configurations have no CELT bands.
func celtFrameFromTOC(toc byte) (f celtFrame, ok bool) {
	config := toc >> 3
	f.channels = int(parseChannels(toc >> 2 & 1))
	switch {
	case config >= 16:
		f.lm = int(config & 3)
		f.end = [...]int{13, 17, 19, 21}[(config-16)>>2]
	case config >= 12:
		f.lm = 2 + int(config&1)
		f.start = 17
		f.end = 19 + int((config>>1)&1)*2
	default:
		return celtFrame{}, false
	}
	return f, true
}

func (f celtFrame) samples() int { return 120 << f.lm }

type celtHeader struct {
	silence, transient, intra bool
	pitch, gain, tapset       int // gain in units of 3/32
}

// decodeCELTHeader reads the flags preceding the coarse energy envelope.
// In hybrid mode the range decoder has already consumed the SILK symbols.
func decodeCELTHeader(d *rangeDecoder, f celtFrame) (h celtHeader) {
	budget := len(d.data) * 8
	tell := d.tell()
	h.silence = tell >= budget || (tell == 1 && d.decodeBit(15))
	if h.silence {
		// A silence frame consumes the remaining bit budget without reading it.
		d.totalBits += budget - d.tell()
		return h
	}

	if f.start == 0 && d.tell()+16 <= budget && d.decodeBit(1) {
		octave := int(d.decodeUint(6))
		h.pitch = (16 << octave) + int(d.rawBits(4+octave)) - 1
		h.gain = int(d.rawBits(3)) + 1
		if d.tell()+2 <= budget {
			h.tapset = d.decodeICDF([]uint8{2, 1, 0}, 2)
		}
	}

	if f.lm > 0 && d.tell()+3 <= budget {
		h.transient = d.decodeBit(3)
	}
	if d.tell()+3 <= budget {
		h.intra = d.decodeBit(3)
	}
	return h
}
