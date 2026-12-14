package opus

// SILK header flags are stored as bit masks, one bit per internal SILK
// frame (up to three), for the mid and side channels respectively.
// A 10 or 20 ms Opus frame contains one SILK frame, 40 ms contains two,
// and 60 ms contains three.
type silkHeader struct {
	vad  [2]uint8
	lbrr [2]uint8
}

// decodeSILKHeader reads VAD and LBRR flags (RFC 6716, sections 4.2.3-4.2.4).
// frames is the number of internal SILK frames, not the Opus packet count.
// frames must be 1..3 and channels must be 1 or 2, as determined by the TOC.
func decodeSILKHeader(d *rangeDecoder, frames, channels int) (h silkHeader) {
	for ch := 0; ch < channels; ch++ {
		for i := 0; i < frames; i++ {
			if d.decodeBit(1) {
				h.vad[ch] |= 1 << i
			}
		}
		if d.decodeBit(1) {
			h.lbrr[ch] = 1
		}
	}

	// All channels' global flags precede the per-frame LBRR masks.
	for ch := 0; ch < channels; ch++ {
		if h.lbrr[ch] == 0 {
			continue
		}
		switch frames {
		case 2:
			h.lbrr[ch] = uint8(d.decodeICDF([]uint8{203, 150, 0}, 8) + 1)
		case 3:
			h.lbrr[ch] = uint8(d.decodeICDF([]uint8{215, 195, 166, 125, 110, 82, 0}, 8) + 1)
		}
	}
	return
}

const (
	silkInactive = iota
	silkUnvoiced
	silkVoiced
)

// decodeSILKFrameType reads the signal and quantization offset types.
// LBRR frames are always active (RFC 6716, section 4.2.7.3).
func decodeSILKFrameType(d *rangeDecoder, active bool) (signalType, quantOffset int) {
	var symbol int
	if active {
		symbol = d.decodeICDF([]uint8{232, 158, 10, 0}, 8) + 2
	} else {
		symbol = d.decodeICDF([]uint8{230, 0}, 8)
	}
	return symbol >> 1, symbol & 1
}
