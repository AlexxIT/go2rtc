package opus

import (
	"errors"
	"math"
)

// encodeSILKPulses is the inverse of decodeSILKPulses. The caller supplies
// complete 16-sample shell blocks (including any padding).
func encodeSILKPulses(e *rangeEncoder, pulses []int16, signal, offset int) error {
	if len(pulses) == 0 || len(pulses) > 320 || len(pulses)%16 != 0 {
		return errors.New("opus: invalid pulse block length")
	}

	var magnitudes [320]int16
	for i, p := range pulses {
		if p == -32768 {
			return errors.New("opus: pulse out of range")
		}
		if p < 0 {
			p = -p
		}
		magnitudes[i] = p
	}

	blocks := len(pulses) / 16
	var counts, shifts [20]int
	var histogram [18]int
	for i := 0; i < blocks; i++ {
		block := magnitudes[i*16 : i*16+16]
		for {
			count := 0
			for _, p := range block {
				count += int(p) >> shifts[i]
			}
			if count <= 16 {
				counts[i] = count
				break
			}
			if shifts[i] == 10 {
				return errors.New("opus: pulse block out of range")
			}
			shifts[i]++
		}
		if shifts[i] == 0 {
			histogram[counts[i]]++
		} else {
			histogram[17]++
		}
	}

	// Only the rate symbol and initial counts depend on the rate level.
	// Choose the least expensive distribution without trying multiple encodes.
	rate := silkPulseRate(signal, histogram)
	e.encodeICDF(rate, silkPulseRateICDF[signal>>1][:], 8)
	for i := 0; i < blocks; i++ {
		if shifts[i] == 0 {
			e.encodeICDF(counts[i], silkPulseCountICDF[rate][:], 8)
			continue
		}
		e.encodeICDF(17, silkPulseCountICDF[rate][:], 8)
		for j := 1; j < shifts[i]; j++ {
			e.encodeICDF(17, silkPulseCountICDF[9][:], 8)
		}
		table := silkPulseCountICDF[9][:]
		if shifts[i] == 10 {
			table = table[1:]
		}
		e.encodeICDF(counts[i], table, 8)
	}

	for i := 0; i < blocks; i++ {
		var shell [16]int16
		for j := range shell {
			shell[j] = magnitudes[i*16+j] >> shifts[i]
		}
		encodeSILKShell(e, shell[:], counts[i], 3)
	}

	for i := 0; i < blocks; i++ {
		for _, p := range magnitudes[i*16 : i*16+16] {
			for bit := shifts[i] - 1; bit >= 0; bit-- {
				e.encodeICDF(int(p>>bit)&1, []uint8{120, 0}, 8)
			}
		}
	}

	for i := 0; i < blocks; i++ {
		table := []uint8{silkPulseSignICDF[signal*2+offset][min(counts[i], 6)], 0}
		for _, p := range pulses[i*16 : i*16+16] {
			if p < 0 {
				e.encodeICDF(0, table, 8)
			} else if p > 0 {
				e.encodeICDF(1, table, 8)
			}
		}
	}
	return nil
}

func silkPulseRate(signal int, histogram [18]int) int {
	best, bestCost := 0, math.Inf(1)
	for rate, table := range silkPulseCountICDF[:9] {
		cost := silkSymbolCost(rate, silkPulseRateICDF[signal>>1][:])
		for symbol, n := range histogram {
			if n != 0 {
				cost += float64(n) * silkSymbolCost(symbol, table[:])
			}
		}
		if cost < bestCost {
			best, bestCost = rate, cost
		}
	}
	return best
}

// Cache the cost of each possible Q8 symbol frequency. The same
// probabilities are used for every frame and every bitrate retry.
var silkSymbolCosts = func() (costs [257]float64) {
	for i := range costs {
		costs[i] = 8 - math.Log2(float64(i))
	}
	return
}()

func silkSymbolCost(symbol int, table []uint8) float64 {
	upper := 256
	if symbol > 0 {
		upper = int(table[symbol-1])
	}
	return silkSymbolCosts[upper-int(table[symbol])]
}

func encodeSILKShell(e *rangeEncoder, pulses []int16, count, level int) {
	if count == 0 || len(pulses) == 1 {
		return
	}
	half := len(pulses) / 2
	left := 0
	for _, p := range pulses[:half] {
		left += int(p)
	}
	offset := (count - 1) * (count + 2) / 2
	e.encodeICDF(left, silkShellICDF[level][offset:offset+count+1], 8)
	encodeSILKShell(e, pulses[:half], left, level-1)
	encodeSILKShell(e, pulses[half:], count-left, level-1)
}
