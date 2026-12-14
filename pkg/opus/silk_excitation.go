package opus

// decodeSILKExcitation reads one 10 or 20 ms SILK frame's excitation in Q14
// (RFC 6716, sections 4.2.7.7-4.2.7.8). dst has 80, 120, 160, 240 or 320
// samples, as determined by the bandwidth and duration of the frame.
func decodeSILKExcitation(d *rangeDecoder, dst []int32, signalType, quantOffset int) {
	// Use the 8-bit ICDF even for this uniform distribution: rounding differs
	// from decodeUint(4).
	seed := uint32(d.decodeICDF([]uint8{192, 128, 64, 0}, 8))
	var pulses [320]int16
	decodeSILKPulses(d, pulses[:(len(dst)+15)/16*16], signalType, quantOffset)
	reconstructSILKExcitation(dst, pulses[:len(dst)], signalType, quantOffset, seed)
}

// The pulse counts, shell locations, LSBs and signs are coded in separate
// passes over all blocks. For 120 samples the last 8 coded samples are still
// decoded, but not used for synthesis.
func decodeSILKPulses(d *rangeDecoder, pulses []int16, signalType, quantOffset int) {
	blocks := len(pulses) / 16
	var counts, shifts [20]int
	rate := d.decodeICDF(silkPulseRateICDF[signalType>>1][:], 8)
	for i := 0; i < blocks; i++ {
		count := d.decodeICDF(silkPulseCountICDF[rate][:], 8)
		for count == 17 {
			shifts[i]++
			table := silkPulseCountICDF[9][:]
			if shifts[i] == 10 {
				// Rate level 10 excludes the escape symbol, limiting the LSBs.
				table = table[1:]
			}
			count = d.decodeICDF(table, 8)
		}
		counts[i] = count
	}

	for i := 0; i < blocks; i++ {
		decodeSILKShell(d, pulses[i*16:i*16+16], counts[i], 3)
	}

	for i := 0; i < blocks; i++ {
		for j := i * 16; j < i*16+16; j++ {
			for k := 0; k < shifts[i]; k++ {
				pulses[j] = pulses[j]<<1 | int16(d.decodeICDF([]uint8{120, 0}, 8))
			}
		}
	}

	for i := 0; i < blocks; i++ {
		table := []uint8{silkPulseSignICDF[signalType*2+quantOffset][min(counts[i], 6)], 0}
		for j := i * 16; j < i*16+16; j++ {
			if pulses[j] != 0 && d.decodeICDF(table, 8) == 0 {
				pulses[j] = -pulses[j]
			}
		}
	}
}

// Split the count recursively, in bitstream order (left subtree first).
// The depth is at most four, and zero-count branches consume no bits.
func decodeSILKShell(d *rangeDecoder, dst []int16, count, level int) {
	if count == 0 {
		clear(dst)
		return
	}
	if len(dst) == 1 {
		dst[0] = int16(count)
		return
	}
	// The tables concatenate distributions of lengths 2, 3, ..., 17.
	offset := (count - 1) * (count + 2) / 2
	left := d.decodeICDF(silkShellICDF[level][offset:offset+count+1], 8)
	half := len(dst) / 2
	decodeSILKShell(d, dst[:half], left, level-1)
	decodeSILKShell(d, dst[half:], count-left, level-1)
}

func reconstructSILKExcitation(dst []int32, pulses []int16, signalType, quantOffset int, seed uint32) {
	// The RFC expresses excitation in Q23 relative to normalized PCM.
	// Q14 here is relative to the integer pulse, as in the SILK reference.
	offset := [2][2]int32{{100 << 4, 240 << 4}, {32 << 4, 100 << 4}}[signalType>>1][quantOffset]
	for i, pulse := range pulses {
		v := silkPulseQ14(pulse, offset)

		// Unsigned arithmetic implements the specified modulo 2^32 LCG.
		seed = seed*196314165 + 907633515
		if seed>>31 != 0 {
			v = -v
		}
		seed += uint32(int32(pulse))
		dst[i] = v
	}
}

// silkPulseQ14 reconstructs a pulse before pseudorandom sign inversion.
func silkPulseQ14(pulse int16, offset int32) int32 {
	v := int32(pulse) << 14
	if pulse > 0 {
		v -= 80 << 4
	} else if pulse < 0 {
		v += 80 << 4
	}
	return v + offset
}
