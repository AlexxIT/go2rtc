package opus

// silkLTP holds the pitch lag (samples), five Q7 prediction coefficients
// for each subframe and the Q14 scaling factor for the LTP history.
type silkLTP struct {
	lags   [4]int
	coeffs [4][5]int8
	scale  int32
}

// decodeSILKLTP reads the parameters of a voiced SILK frame (RFC 6716,
// section 4.2.7.6). sampleRate is the SILK rate (8000, 12000 or 16000),
// and subframes is 2 or 4. The caller retains the returned primary lag
// per channel and frame type (regular or LBRR).
//
// relative requires a preceding voiced, coded frame of the same type in
// this Opus frame. readScale is independent of relative: it is true for
// the first time interval or an LBRR frame following an uncoded LBRR frame.
func decodeSILKLTP(d *rangeDecoder, sampleRate, subframes int, relative, readScale bool, previous int) (ltp silkLTP, primary int) {
	minLag := sampleRate / 500
	maxLag := minLag * 9
	step := minLag / 4

	delta := 0
	if relative {
		delta = d.decodeICDF(silkPitchDeltaICDF[:], 8)
	}
	if delta == 0 {
		hi := d.decodeICDF(silkPitchLagICDF[:], 8)
		lo := d.decodeICDF(silkPitchLowICDF[(sampleRate-8000)/4000], 8)
		primary = minLag + hi*step + lo
	} else {
		// Preserve the unclamped lag for relative coding of the next frame.
		primary = previous + delta - 9
	}

	contour := 0
	if subframes == 4 {
		contour++
	}
	if sampleRate != 8000 {
		contour += 2
	}
	index := d.decodeICDF(silkPitchContourICDF[contour], 8)
	for i := 0; i < subframes; i++ {
		ltp.lags[i] = min(maxLag, max(minLag, primary+int(silkPitchContours[contour][index][i])))
	}

	periodicity := d.decodeICDF([]uint8{179, 99, 0}, 8)
	for i := 0; i < subframes; i++ {
		index = d.decodeICDF(silkLTPICDF[periodicity], 8)
		ltp.coeffs[i] = silkLTPCodebook[periodicity][index]
	}

	ltp.scale = 15565
	if readScale {
		index = d.decodeICDF([]uint8{128, 64, 0}, 8)
		ltp.scale = [...]int32{15565, 12288, 8192}[index]
	}
	return
}
