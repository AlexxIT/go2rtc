package opus

// silkLSFIndices holds the two-stage vector quantization indices for the
// normalized line spectral frequencies (LSFs), not the coefficients themselves.
type silkLSFIndices struct {
	stage1 int
	stage2 [16]int8 // only the first 10 entries are used for NB/MB
	interp int      // Q2 interpolation weight, 4 means no interpolation
}

// decodeSILKLSF reads the two-stage LSF indices and interpolation weight
// (RFC 6716, sections 4.2.7.5.1, 4.2.7.5.2 and 4.2.7.5.5).
// wideband selects the order-16 codebook instead of the order-10 NB/MB one.
func decodeSILKLSF(d *rangeDecoder, signalType int, wideband bool, subframes int) (lsf silkLSFIndices) {
	table := signalType >> 1 // inactive and unvoiced share a table
	if wideband {
		table += 2
	}
	lsf.stage1 = d.decodeICDF(silkLSFStage1ICDF[table][:], 8)

	selection := silkLSFSelectNB[lsf.stage1]
	if wideband {
		selection = silkLSFSelectWB[lsf.stage1]
	}
	for i := 0; i < len(selection); i++ {
		cdf := silkLSFStage2ICDF[selection[i]-'a'][:]
		v := d.decodeICDF(cdf, 8) - 4
		if v == -4 {
			v -= d.decodeICDF([]uint8{100, 40, 16, 7, 3, 1, 0}, 8)
		} else if v == 4 {
			v += d.decodeICDF([]uint8{100, 40, 16, 7, 3, 1, 0}, 8)
		}
		lsf.stage2[i] = int8(v)
	}

	lsf.interp = 4
	if subframes == 4 {
		// After a reset, synthesis ignores this value but still consumes it.
		lsf.interp = d.decodeICDF([]uint8{243, 221, 192, 181, 0}, 8)
	}
	return
}
