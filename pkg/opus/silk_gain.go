package opus

// RFC 6716, Tables 11-13 (inverse cumulative distributions).
var silkGainICDF = [3][8]uint8{
	{224, 112, 44, 15, 3, 2, 1, 0},
	{254, 237, 192, 132, 70, 23, 4, 0},
	{255, 252, 226, 155, 61, 11, 2, 0},
}

var silkDeltaGainICDF = [...]uint8{
	250, 245, 234, 203, 71, 50, 42, 38, 35, 33, 31, 29, 28, 27, 26, 25,
	24, 23, 22, 21, 20, 19, 18, 17, 16, 15, 14, 13, 12, 11, 10, 9,
	8, 7, 6, 5, 4, 3, 2, 1, 0,
}

// decodeSILKGains returns the Q16 gain of each 5 ms subframe and the last
// logarithmic gain index. The caller retains that index per channel.
// Use previous = 0 after a reset, and conditional only when the previous
// frame of the same type was coded in this Opus frame.
// subframes must be 2 (10 ms) or 4 (20 ms).
// RFC 6716, section 4.2.7.4.
func decodeSILKGains(d *rangeDecoder, signalType, subframes int, conditional bool, previous int) ([4]int32, int) {
	var gains [4]int32
	for i := 0; i < subframes; i++ {
		if i == 0 && !conditional {
			hi := d.decodeICDF(silkGainICDF[signalType][:], 8)
			lo := d.decodeICDF([]uint8{224, 192, 160, 128, 96, 64, 32, 0}, 8)
			previous = max(hi<<3|lo, previous-16)
		} else {
			delta := d.decodeICDF(silkDeltaGainICDF[:], 8)
			previous = silkDeltaGainIndex(previous, delta)
		}
		gains[i] = silkGainQ16(previous)
	}
	return gains, previous
}

// silkDeltaGainIndex reconstructs the gain index from a delta symbol.
func silkDeltaGainIndex(previous, delta int) int {
	return min(63, max(0, 2*delta-16, previous+delta-4))
}

func silkGainQ16(index int) int32 {
	log := int32((0x1D1C71*index)>>16 + 2090)
	base := int32(1) << (log >> 7)
	frac := log & 127
	// Fixed-point parabolic approximation of the exponential in section 4.2.7.4.
	return base + (frac+(-174*frac*(128-frac)>>16))*(base>>7)
}
