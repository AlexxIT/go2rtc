package opus

// searchCELTPulses greedily maximizes the cosine similarity between the
// target spectrum and a signed integer vector with an L1 norm of k.
// The caller supplies a finite, normalized spectrum and a valid pulse count.
func searchCELTPulses(dst []int, x []float32, k int) {
	clear(dst)
	var magnitude [celtMaxBandSize]float64
	for i, v := range x {
		if v < 0 {
			v = -v
		}
		magnitude[i] = float64(v)
	}

	// Adding one pulse changes the dot product by |x[i]| and the squared
	// norm by 2*y[i]+1. Compare squared cosines without square roots.
	var dot, norm float64
	for p := 0; p < k; p++ {
		best := 0
		var bestNum, bestDen float64 = -1, 1
		for i, v := range dst {
			d := dot + magnitude[i]
			num, den := d*d, norm+float64(2*v+1)
			if num*bestDen > bestNum*den {
				best, bestNum, bestDen = i, num, den
			}
		}
		dot += magnitude[best]
		norm += float64(2*dst[best] + 1)
		dst[best]++
	}
	for i, v := range x {
		if v < 0 {
			dst[i] = -dst[i]
		}
	}
}

// encodeCELTPulses ranks a signed pulse vector in CWRS order and encodes
// its uniform index. Invalid vectors leave the range encoder unchanged.
func encodeCELTPulses(e *rangeEncoder, pulses []int, k int) bool {
	var u [celtMaxPulses + 2]uint32
	total := celtPVQRow(len(pulses), k, &u)
	if total == 0 {
		return false
	}

	remaining := k
	for _, v := range pulses {
		if v < -remaining || v > remaining {
			return false
		}
		if v < 0 {
			v = -v
		}
		remaining -= v
	}
	if remaining != 0 {
		return false
	}

	var index uint32
	for _, v := range pulses {
		if k == 0 {
			break
		}
		if v < 0 {
			index += u[k+1]
			v = -v
		}
		k -= v
		index += u[k]
		if k > 0 {
			celtPVQPreviousRow(&u, k)
		}
	}
	e.encodeUint(index, total)
	return !e.failed
}
