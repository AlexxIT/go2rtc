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

// celtAllocationCoder shares the bitstream budget rules between encoding and
// decoding. Exactly one range coder is set.
type celtAllocationCoder struct {
	d *rangeDecoder
	e *rangeEncoder
}

func (c celtAllocationCoder) tell() int {
	if c.e != nil {
		return c.e.tell()
	}
	return c.d.tell()
}

func (c celtAllocationCoder) tellFrac() int {
	if c.e != nil {
		return c.e.tellFrac()
	}
	return c.d.tellFrac()
}

func (c celtAllocationCoder) budget() int {
	if c.e != nil {
		return len(c.e.data) * 8
	}
	return len(c.d.data) * 8
}

func (c celtAllocationCoder) bit(value bool, logp uint) bool {
	if c.e != nil {
		c.e.encodeBit(value, logp)
		return value
	}
	return c.d.decodeBit(logp)
}

func (c celtAllocationCoder) icdf(value int, table []uint8, precision uint) int {
	if c.e != nil {
		c.e.encodeICDF(value, table, precision)
		return value
	}
	return c.d.decodeICDF(table, precision)
}

func (c celtAllocationCoder) uniform(value, total uint32) uint32 {
	if c.e != nil {
		c.e.encodeUint(value, total)
		return value
	}
	return c.d.decodeUint(total)
}

// decodeCELTTimeFrequency decodes differential per-band resolution flags
// and the optional global selector, in bitstream order.
func decodeCELTTimeFrequency(d *rangeDecoder, f celtFrame, transient bool) [celtBandCount]int {
	return celtAllocationCoder{d: d}.timeFrequency(f, transient, [celtBandCount]bool{}, false)
}

// encodeCELTTimeFrequency accepts the desired absolute binary TF flags
// (before table mapping) and returns the actual TF changes. If the budget
// runs out, subsequent flags retain the previous value.
func encodeCELTTimeFrequency(e *rangeEncoder, f celtFrame, transient bool, flags [celtBandCount]bool, selectTF bool) [celtBandCount]int {
	return celtAllocationCoder{e: e}.timeFrequency(f, transient, flags, selectTF)
}

func (c celtAllocationCoder) timeFrequency(f celtFrame, transient bool, flags [celtBandCount]bool, selectTF bool) (tf [celtBandCount]int) {
	budget := c.budget()
	logp, nextLogp, base := uint(4), uint(5), 0
	if transient {
		logp, nextLogp, base = 2, 4, 4
	}

	reserve := f.lm > 0 && c.tell()+int(logp)+1 <= budget
	if reserve {
		budget--
	}

	current, changed := 0, 0
	for i := f.start; i < f.end; i++ {
		if c.tell()+int(logp) <= budget && c.bit(flags[i] != (current != 0), logp) {
			current ^= 1
		}
		tf[i] = current
		changed |= current
		logp = nextLogp
	}

	row := &celtTFSelect[f.lm]
	if reserve && row[base+changed] != row[base+2+changed] && c.bit(selectTF, 1) {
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
func decodeCELTAllocation(d *rangeDecoder, f celtFrame, transient bool) celtAllocation {
	return celtAllocationCoder{d: d}.allocation(f, transient, celtAllocation{})
}

// encodeCELTAllocation signals the requested spreading, trim and boosts.
// The actual boosts are multiples of each band's boost quantum and may be
// limited by the remaining budget. Boosting stops once the cap is reached.
// Other fields are derived here.
func encodeCELTAllocation(e *rangeEncoder, f celtFrame, transient bool, requested celtAllocation) celtAllocation {
	return celtAllocationCoder{e: e}.allocation(f, transient, requested)
}

func (c celtAllocationCoder) allocation(f celtFrame, transient bool, requested celtAllocation) (a celtAllocation) {
	budget := c.budget()
	a.spread = celtSpreadNormal
	if c.tell()+4 <= budget {
		a.spread = c.icdf(requested.spread, []uint8{25, 23, 2, 0}, 5)
	}

	budget *= celtBit
	logp := uint(6)
	for i := f.start; i < f.end; i++ {
		width := f.channels * (celtBands[i+1] - celtBands[i]) << f.lm
		a.caps[i] = (int(celtAllocationCaps[2*f.lm+f.channels-1][i]) + 64) * width / 4
		quanta := min(width*celtBit, max(6*celtBit, width))

		p := logp
		for c.tellFrac()+int(p)*celtBit < budget && a.boosts[i] < a.caps[i] {
			if !c.bit(a.boosts[i] < requested.boosts[i], p) {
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
	if c.tellFrac()+6*celtBit <= budget {
		a.trim = c.icdf(requested.trim, []uint8{126, 124, 119, 109, 87, 41, 19, 9, 4, 2, 0}, 7)
	}

	// Reserve the termination bit and, for sufficiently long transient
	// frames, the anti-collapse flag decoded after the spectral coefficients.
	a.bits = c.budget()*celtBit - c.tellFrac() - 1
	a.antiCollapse = transient && f.lm >= 2 && a.bits >= (f.lm+2)*celtBit
	if a.antiCollapse {
		a.bits -= celtBit
	}
	return
}
