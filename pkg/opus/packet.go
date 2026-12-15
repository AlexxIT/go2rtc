package opus

import (
	"errors"
	"time"
)

// splitFrames splits an Opus packet into compressed frames without copying them.
// The TOC byte and any padding are excluded from the returned slices.
// https://datatracker.ietf.org/doc/html/rfc6716#section-3.2
func splitFrames(b []byte) ([][]byte, error) {
	if len(b) == 0 {
		return nil, errors.New("opus: empty packet")
	}

	toc := b[0]
	b = b[1:]

	var count int
	var vbr bool

	switch toc & 3 {
	case 0:
		count = 1
	case 1:
		count = 2
	case 2:
		count, vbr = 2, true
	case 3:
		if len(b) == 0 {
			return nil, errors.New("opus: missing frame count")
		}

		count = int(b[0] & 0x3F)
		vbr = b[0]&0x80 != 0
		padded := b[0]&0x40 != 0
		b = b[1:]

		if count == 0 || count > 48 || time.Duration(count)*parseFrameSize(toc>>3) > 120*time.Millisecond {
			return nil, errors.New("opus: invalid frame count")
		}

		// Each padding length byte of 255 adds 254 bytes of padding
		// and is followed by another length byte.
		if padded {
			padding := 0
			for {
				if len(b) == 0 {
					return nil, errors.New("opus: missing padding length")
				}

				n := int(b[0])
				b = b[1:]

				if n == 255 {
					padding += 254
				} else {
					padding += n
				}
				if padding > len(b) {
					return nil, errors.New("opus: invalid padding length")
				}
				if n != 255 {
					break
				}
			}
			b = b[:len(b)-padding]
		}
	}

	var sizes [48]int
	if vbr {
		// All but the last frame have an explicit length. The last
		// frame consumes the remaining payload.
		total := 0
		for i := 0; i < count-1; i++ {
			size, n := readFrameSize(b)
			if n == 0 {
				return nil, errors.New("opus: missing frame length")
			}
			sizes[i] = size
			total += size
			b = b[n:]
		}
		sizes[count-1] = len(b) - total
	} else {
		if len(b)%count != 0 {
			return nil, errors.New("opus: unequal CBR frame sizes")
		}
		for i := 0; i < count; i++ {
			sizes[i] = len(b) / count
		}
	}

	// A compressed frame can contain 0 to 1275 bytes.
	frames := make([][]byte, count)
	for i, size := range sizes[:count] {
		if size < 0 || size > 1275 || size > len(b) {
			return nil, errors.New("opus: invalid frame length")
		}
		frames[i] = b[:size]
		b = b[size:]
	}
	return frames, nil
}

// PacketSamples reports the packet duration in 48 kHz RTP clock ticks.
// A zero result means the TOC or frame count is invalid. The compressed
// frame lengths and contents are not validated.
func PacketSamples(b []byte) int {
	if len(b) == 0 {
		return 0
	}

	count := int(parseFrames(b[0] & 3))
	if count == 0xFF {
		if len(b) < 2 {
			return 0
		}
		count = int(b[1] & 0x3F)
	}

	samples := int(parseFrameSize(b[0]>>3)*48000/time.Second) * count
	if count == 0 || count > 48 || samples > 5760 {
		return 0
	}
	return samples
}

// readFrameSize returns the frame size and the number of bytes consumed.
// A zero byte count indicates a truncated length field.
func readFrameSize(b []byte) (size, n int) {
	if len(b) == 0 {
		return 0, 0
	}
	if b[0] < 252 {
		return int(b[0]), 1
	}
	if len(b) < 2 {
		return 0, 0
	}
	return int(b[0]) + 4*int(b[1]), 2
}
