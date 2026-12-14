package opus

// See celt_energy_tables.go for the libopus copyright and license notice.

// CELT allocation uses eighths of a bit to avoid rounding the range coder's
// bit consumption to whole bits.
const celtBit = 8

const (
	celtSpreadNone = iota
	celtSpreadLight
	celtSpreadNormal
	celtSpreadAggressive
)

var celtTFSelect = [4][8]int{
	{0, -1, 0, -1, 0, -1, 0, -1},
	{0, -1, 0, -2, 1, 0, 1, -1},
	{0, -2, 0, -3, 2, 0, 1, -1},
	{0, -2, 0, -3, 3, 0, 1, -1},
}

// Indexed by frame duration and channel count (LM*2+C-1).
// The entries are the reference mode's compressed per-band allocation caps.
var celtAllocationCaps = [8][celtBandCount]uint8{
	{224, 224, 224, 224, 224, 224, 224, 224, 160, 160, 160, 160, 185, 185, 185, 178, 178, 168, 134, 61, 37},
	{224, 224, 224, 224, 224, 224, 224, 224, 240, 240, 240, 240, 207, 207, 207, 198, 198, 183, 144, 66, 40},
	{160, 160, 160, 160, 160, 160, 160, 160, 185, 185, 185, 185, 193, 193, 193, 183, 183, 172, 138, 64, 38},
	{240, 240, 240, 240, 240, 240, 240, 240, 207, 207, 207, 207, 204, 204, 204, 193, 193, 180, 143, 66, 40},
	{185, 185, 185, 185, 185, 185, 185, 185, 193, 193, 193, 193, 193, 193, 193, 183, 183, 172, 138, 65, 39},
	{207, 207, 207, 207, 207, 207, 207, 207, 204, 204, 204, 204, 201, 201, 201, 188, 188, 176, 141, 66, 40},
	{193, 193, 193, 193, 193, 193, 193, 193, 193, 193, 193, 193, 194, 194, 194, 184, 184, 173, 139, 65, 39},
	{204, 204, 204, 204, 204, 204, 204, 204, 201, 201, 201, 201, 198, 198, 198, 187, 187, 175, 140, 66, 40},
}

// decodeCELTTimeFrequency decodes differential per-band resolution flags
// and the optional global selector, in bitstream order.
func decodeCELTTimeFrequency(d *rangeDecoder, f celtFrame, transient bool) (tf [celtBandCount]int) {
	budget := len(d.data) * 8
	logp, nextLogp, base := uint(4), uint(5), 0
	if transient {
		logp, nextLogp, base = 2, 4, 4
	}

	reserve := f.lm > 0 && d.tell()+int(logp)+1 <= budget
	if reserve {
		budget--
	}

	current, changed := 0, 0
	for i := f.start; i < f.end; i++ {
		if d.tell()+int(logp) <= budget && d.decodeBit(logp) {
			current ^= 1
		}
		tf[i] = current
		changed |= current
		logp = nextLogp
	}

	row := &celtTFSelect[f.lm]
	if reserve && row[base+changed] != row[base+2+changed] && d.decodeBit(1) {
		base += 2
	}
	for i := f.start; i < f.end; i++ {
		tf[i] = row[base+tf[i]]
	}
	return
}

type celtAllocation struct {
	caps, boosts [celtBandCount]int // eighths of a bit
	spread, trim int
	bits         int  // remaining budget for allocation, including boosts
	antiCollapse bool // one raw bit reserved for transient frames
}

// decodeCELTAllocation reads the parameters between TF resolution and the
// implicit bit allocation. Boosts reduce the budget for further flags but
// remain available to the allocator itself.
func decodeCELTAllocation(d *rangeDecoder, f celtFrame, transient bool) (a celtAllocation) {
	budget := len(d.data) * 8
	a.spread = celtSpreadNormal
	if d.tell()+4 <= budget {
		a.spread = d.decodeICDF([]uint8{25, 23, 2, 0}, 5)
	}

	budget *= celtBit
	logp := uint(6)
	for i := f.start; i < f.end; i++ {
		width := f.channels * (celtBands[i+1] - celtBands[i]) << f.lm
		a.caps[i] = (int(celtAllocationCaps[2*f.lm+f.channels-1][i]) + 64) * width / 4
		quanta := min(width*celtBit, max(6*celtBit, width))

		p := logp
		for d.tellFrac()+int(p)*celtBit < budget && a.boosts[i] < a.caps[i] {
			if !d.decodeBit(p) {
				break
			}
			a.boosts[i] += quanta
			budget -= quanta
			p = 1
		}
		if a.boosts[i] > 0 && logp > 2 {
			logp--
		}
	}

	a.trim = 5
	if d.tellFrac()+6*celtBit <= budget {
		a.trim = d.decodeICDF([]uint8{126, 124, 119, 109, 87, 41, 19, 9, 4, 2, 0}, 7)
	}

	// Reserve the termination bit and, for sufficiently long transient
	// frames, the anti-collapse flag decoded after the spectral coefficients.
	a.bits = len(d.data)*8*celtBit - d.tellFrac() - 1
	a.antiCollapse = transient && f.lm >= 2 && a.bits >= (f.lm+2)*celtBit
	if a.antiCollapse {
		a.bits -= celtBit
	}
	return
}
