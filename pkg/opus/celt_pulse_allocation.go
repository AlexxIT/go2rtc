package opus

// See celt_energy_tables.go for the libopus copyright and license notice.

// Pulse costs in eighths of a bit minus one, indexed by vector size and
// pseudo-pulse index minus one. The standard mode has only 23 distinct
// sizes, including the half bands used by recursive partitioning.
var celtPulseCosts = [celtMaxBandSize + 1][]uint8{
	1:   {7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7},
	2:   {15, 23, 28, 31, 34, 36, 38, 39, 41, 42, 43, 44, 45, 46, 47, 47, 49, 50, 51, 52, 53, 54, 55, 55, 57, 58, 59, 60, 61, 62, 63, 63, 65, 66, 67, 68, 69, 70, 71, 71},
	3:   {20, 33, 41, 48, 53, 57, 61, 64, 66, 69, 71, 73, 75, 76, 78, 80, 82, 85, 87, 89, 91, 92, 94, 96, 98, 101, 103, 105, 107, 108, 110, 112, 114, 117, 119, 121, 123, 124, 126, 128},
	4:   {23, 39, 51, 60, 67, 73, 79, 83, 87, 91, 94, 97, 100, 102, 105, 107, 111, 115, 118, 121, 124, 126, 129, 131, 135, 139, 142, 145, 148, 150, 153, 155, 159, 163, 166, 169, 172, 174, 177, 179},
	6:   {28, 49, 65, 78, 89, 99, 107, 114, 120, 126, 132, 136, 141, 145, 149, 153, 159, 165, 171, 176, 180, 185, 189, 192, 199, 205, 211, 216, 220, 225, 229, 232, 239, 245, 251},
	8:   {31, 55, 75, 91, 105, 117, 128, 138, 146, 154, 161, 168, 174, 180, 185, 190, 200, 208, 215, 222, 229, 235, 240, 245, 255},
	9:   {33, 58, 79, 97, 112, 125, 137, 148, 157, 166, 174, 182, 189, 195, 201, 207, 217, 227, 235, 243, 251},
	11:  {35, 63, 86, 106, 123, 139, 152, 165, 177, 187, 197, 206, 214, 222, 230, 237, 250},
	12:  {36, 65, 89, 110, 128, 144, 159, 173, 185, 196, 207, 217, 226, 234, 242, 250},
	16:  {39, 71, 99, 123, 144, 164, 182, 198, 214, 228, 241, 253},
	18:  {41, 74, 103, 128, 151, 172, 191, 209, 225, 241, 255},
	22:  {43, 79, 110, 138, 163, 186, 207, 227, 246},
	24:  {44, 81, 113, 142, 168, 192, 214, 235, 255},
	32:  {47, 87, 123, 155, 184, 212, 237},
	36:  {49, 90, 127, 160, 191, 220, 247},
	44:  {51, 95, 134, 170, 203, 234},
	48:  {52, 97, 137, 174, 208, 240},
	64:  {55, 103, 147, 187, 224},
	72:  {57, 106, 151, 192, 231},
	88:  {59, 111, 158, 202, 243},
	96:  {60, 113, 161, 206, 248},
	144: {65, 122, 175, 224},
	176: {67, 127, 182, 234},
}

// celtPulseCount expands a pseudo-pulse index into the actual number of
// pulses. Larger indices sample the codebooks at progressively wider steps.
func celtPulseCount(q int) int {
	if q < 8 {
		return q
	}
	return (8 + (q & 7)) << ((q >> 3) - 1)
}

func celtPulseCost(n, q int) int {
	if q == 0 {
		return 0
	}
	return int(celtPulseCosts[n][q-1]) + 1
}

// celtBitsToPulses selects the nearest pseudo-pulse index. Ties prefer the
// lower index; duplicate costs must retain the reference search order.
func celtBitsToPulses(n, bits int) int {
	lo, hi := 0, len(celtPulseCosts[n])
	for lo+1 < hi {
		mid := (lo + hi + 1) / 2
		if celtPulseCost(n, mid) >= bits {
			hi = mid
		} else {
			lo = mid
		}
	}

	if bits-celtPulseCost(n, lo) <= celtPulseCost(n, hi)-bits {
		return lo
	}
	return hi
}

// celtSelectPulses also enforces the remaining frame budget. The nearest
// codebook can cost more than the nominal band allocation.
func celtSelectPulses(n, bits, remaining int) (k, cost int) {
	q := celtBitsToPulses(n, bits)
	for q > 0 && celtPulseCost(n, q) > remaining {
		q--
	}
	return celtPulseCount(q), celtPulseCost(n, q)
}

// celtShouldSplit reports whether a partition needs more bits than its
// largest codebook can use. LM=-1 is the smallest recursive partition.
func celtShouldSplit(n, lm, bits int) bool {
	if lm == -1 || n <= 2 {
		return false
	}
	// The reference threshold uses the cached cost minus one, not the
	// actual cost: a margin of 1.5 bits in the compressed representation.
	costs := celtPulseCosts[n]
	return bits > int(costs[len(costs)-1])+12
}
