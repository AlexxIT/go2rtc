package opus

// encodeSILKFrame writes a single active, unvoiced, mono WB/20 ms frame.
// gains contains an absolute gain index followed by three delta symbols.
// The caller chooses valid quantized parameters and finishes the range coder.
func encodeSILKFrame(e *rangeEncoder, gains [4]int, lsf silkLSFIndices, seed, offset int, pulses *[320]int16) error {
	e.encodeBit(true, 1)  // VAD
	e.encodeBit(false, 1) // no LBRR
	e.encodeICDF(offset, []uint8{232, 158, 10, 0}, 8)

	e.encodeICDF(gains[0]>>3, silkGainICDF[silkUnvoiced][:], 8)
	e.encodeICDF(gains[0]&7, []uint8{224, 192, 160, 128, 96, 64, 32, 0}, 8)
	for _, delta := range gains[1:] {
		e.encodeICDF(delta, silkDeltaGainICDF[:], 8)
	}

	e.encodeICDF(lsf.stage1, silkLSFStage1ICDF[2][:], 8)
	selection := silkLSFSelectWB[lsf.stage1]
	for i, v := range lsf.stage2 {
		symbol := int(v) + 4
		e.encodeICDF(min(8, max(0, symbol)), silkLSFStage2ICDF[selection[i]-'a'][:], 8)
		if symbol <= 0 {
			e.encodeICDF(-symbol, []uint8{100, 40, 16, 7, 3, 1, 0}, 8)
		} else if symbol >= 8 {
			e.encodeICDF(symbol-8, []uint8{100, 40, 16, 7, 3, 1, 0}, 8)
		}
	}
	e.encodeICDF(lsf.interp, []uint8{243, 221, 192, 181, 0}, 8)
	e.encodeICDF(seed, []uint8{192, 128, 64, 0}, 8)
	return encodeSILKPulses(e, pulses[:], silkUnvoiced, offset)
}
