package opus

import "math"

// quantizeSILKLSF searches the WB codebook for an active, unvoiced frame.
// A backward greedy search replaces the reference encoder's trellis search.
func quantizeSILKLSF(lsf [16]int32) (best silkLSFIndices) {
	// Penalize expensive symbols so small improvements in spectral error
	// do not spend disproportionate amounts of the packet's bit budget.
	const rateWeight = 128 * 128 // squared Q15 units per bit
	var costs [8][21]float64
	var residuals [21]int32
	for q := -10; q <= 10; q++ {
		residuals[q+10] = silkLSFResidual(int32(q), 9830)
		for i := range costs {
			costs[i][q+10] = silkLSFSymbolCost(q, silkLSFStage2ICDF[i+8][:])
		}
	}

	bestCost := math.Inf(1)
	for stage1, cb := range silkLSFCodebookWB {
		indices := silkLSFIndices{stage1: stage1, interp: 4}
		selection := silkLSFPredSelectWB[stage1]
		rate := silkSymbolCost(stage1, silkLSFStage1ICDF[2][:])
		var residual int32
		for i := len(cb) - 1; i >= 0; i-- {
			if i < len(cb)-1 {
				pred := silkLSFPredWB[i+int(selection>>i&1)*(len(cb)-1)]
				residual = residual * int32(pred) >> 8
			}

			weight := silkLSFCodebookWeight(cb[:], i)
			center := int32(cb[i]) << 7
			cost := costs[silkLSFSelectWB[stage1][i]-'i'][:]
			bestSymbol, symbolCost := 0, math.Inf(1)
			for j, r := range residuals {
				frequency := center + ((residual+r)<<14)/weight
				diff := float64(lsf[i] - frequency)
				if score := diff*diff + rateWeight*cost[j]; score < symbolCost {
					bestSymbol, symbolCost = j, score
				}
			}
			indices.stage2[i] = int8(bestSymbol - 10)
			residual += residuals[bestSymbol]
			rate += cost[bestSymbol]
		}

		// Rank the actual stable vectors, not the intermediate residuals.
		decoded := reconstructSILKLSF(indices, true)
		score := rateWeight * rate
		for i, v := range decoded {
			diff := float64(lsf[i] - v)
			score += diff * diff
		}
		if score < bestCost {
			best, bestCost = indices, score
		}
	}
	return
}

func silkLSFSymbolCost(q int, table []uint8) float64 {
	symbol := q + 4
	cost := silkSymbolCost(min(8, max(0, symbol)), table)
	if symbol <= 0 {
		cost += silkSymbolCost(-symbol, []uint8{100, 40, 16, 7, 3, 1, 0})
	} else if symbol >= 8 {
		cost += silkSymbolCost(symbol-8, []uint8{100, 40, 16, 7, 3, 1, 0})
	}
	return cost
}
