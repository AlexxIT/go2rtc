package h264

import "github.com/AlexxIT/go2rtc/pkg/v2/h26x"

type sliceHeader struct {
	sps       *sps
	pps       *pps
	frameNum  uint32
	firstMB   uint32
	pocLSB    uint32
	delta0    int32
	delta1    int32
	idrPicID  uint32
	ppsID     uint8
	ref       bool
	idr       bool
	field     bool
	bottom    bool
	redundant bool
}

func (p *Parser) parseSlice(typ byte, nal []byte) (sliceHeader, error) {
	r := h26x.NewRBSP(nal[1:])
	h := sliceHeader{firstMB: r.UE(), ref: nal[0]&0x60 != 0, idr: typ == nalIDR}
	sliceType, ppsID := r.UE(), r.UE()
	if r.Err() != nil || sliceType > 9 || ppsID >= uint32(len(p.pps)) ||
		(h.idr && (!h.ref || (sliceType%5 != 2 && sliceType%5 != 4))) || !r.MoreData() {
		return sliceHeader{}, errSlice
	}

	// H.264 §7.4.1.2.1 activates a PPS by slice reference. The PPS in turn
	// identifies the SPS that determines the rest of the slice-header layout.
	h.ppsID = uint8(ppsID)
	h.pps = p.pps[ppsID]
	if h.pps == nil {
		return h, nil
	}
	if h.pps == &fmoPPS {
		return sliceHeader{}, errFMO
	}
	h.sps = p.sps[h.pps.spsID]
	if h.sps == nil {
		return h, nil
	}

	if h.sps.separatePlanes && r.Bits(2) == 3 {
		return sliceHeader{}, errSlice
	}
	h.frameNum = r.Bits(h.sps.frameBits)
	if !h.sps.frameOnly {
		h.field = r.Bits(1) != 0
		if h.field {
			h.bottom = r.Bits(1) != 0
		}
	}
	if h.idr {
		h.idrPicID = r.UE()
		if h.idrPicID > 65535 || h.frameNum != 0 {
			return sliceHeader{}, errSlice
		}
	}

	switch h.sps.pocType {
	case 0:
		h.pocLSB = r.Bits(h.sps.pocBits)
		if h.pps.bottomPOC && !h.field {
			h.delta1 = r.SE()
		}
	case 1:
		if !h.sps.deltaAlwaysZero {
			h.delta0 = r.SE()
			if h.pps.bottomPOC && !h.field {
				h.delta1 = r.SE()
			}
		}
	}
	if h.pps.redundantPicCnt {
		count := r.UE()
		if count > 127 {
			return sliceHeader{}, errSlice
		}
		h.redundant = count != 0
	}

	// At least one bit must remain for slice syntax or rbsp_trailing_bits.
	if r.Err() != nil || (!r.MoreData() && r.TrailingBits() != nil) {
		return sliceHeader{}, errSlice
	}
	return h, nil
}

type pictureRelation uint8

const (
	samePicture pictureRelation = iota
	differentPicture
	unknownPicture
)

// comparePicture implements H.264 section 7.4.1.2.4. A difference in the
// fields before the PPS lookup can establish a boundary even without sets.
func (h sliceHeader) comparePicture(prev sliceHeader) pictureRelation {
	if h.ppsID != prev.ppsID || h.ref != prev.ref || h.idr != prev.idr {
		return differentPicture
	}
	if h.sps != prev.sps || h.pps != prev.pps {
		// An out-of-band update can change the syntax for a reused ID.
		return differentPicture
	}
	if h.sps == nil {
		return unknownPicture
	}
	if h.frameNum != prev.frameNum || h.field != prev.field || (h.field && h.bottom != prev.bottom) ||
		(h.idr && h.idrPicID != prev.idrPicID) {
		return differentPicture
	}
	switch h.sps.pocType {
	case 0:
		if h.pocLSB != prev.pocLSB || h.delta1 != prev.delta1 {
			return differentPicture
		}
	case 1:
		if h.delta0 != prev.delta0 || h.delta1 != prev.delta1 {
			return differentPicture
		}
	}
	return samePicture
}
