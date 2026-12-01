package h264

import (
	"bytes"
	"errors"
	"slices"

	"github.com/AlexxIT/go2rtc/pkg/v2/h26x"
)

const (
	maxPSSize = 64 << 10
	maxSPS    = 32
	maxPPS    = 256
)

var (
	errSPS   = errors.New("h264: invalid SPS")
	errPPS   = errors.New("h264: invalid PPS")
	errFMO   = errors.New("h264: PPS slice groups (FMO) are unsupported")
	errSlice = errors.New("h264: invalid slice header")
)

// Parser caches immutable parameter set versions by ID. Its zero value is
// ready to use. AddParameterSet can seed it with out-of-band SPS and PPS NALs.
type Parser struct {
	sps [maxSPS]*sps
	pps [maxPPS]*pps
}

// AddParameterSet reads and stores one complete SPS or PPS, including its
// NAL header. The caller retains ownership of nal.
func (p *Parser) AddParameterSet(nal []byte) error {
	typ, err := nalType(nal)
	if err != nil {
		return err
	}
	return p.addParameterSet(typ, nal)
}

func (p *Parser) addParameterSet(typ byte, nal []byte) error {
	if len(nal) > maxPSSize || nal[0]&0x60 == 0 {
		return errNAL
	}
	// Cameras can pad parameter sets with zero bytes. Parse the RBSP before
	// the padding and keep the received NAL intact for retransmission.
	r := h26x.NewRBSP(bytes.TrimRight(nal[1:], "\x00"))

	switch typ {
	case nalSPS:
		profile := r.Bits(8)
		constraints := r.Bits(8)
		level := r.Bits(8)
		id := r.UE()
		if r.Err() != nil || id >= uint32(len(p.sps)) || constraints&3 != 0 {
			return errSPS
		}
		if old := p.sps[id]; old != nil && bytes.Equal(old.nal, nal) {
			return nil
		}
		set, err := parseSPS(&r, profile)
		if err != nil {
			return err
		}
		set.nal = slices.Clone(nal)
		set.id = uint8(id)
		set.format.Compatibility, set.format.Level = uint8(constraints), uint8(level)
		p.sps[id] = &set
	case nalPPS:
		id, spsID := r.UE(), r.UE()
		if r.Err() != nil || id >= uint32(len(p.pps)) || spsID >= uint32(len(p.sps)) {
			return errPPS
		}
		if old := p.pps[id]; old != nil && bytes.Equal(old.nal, nal) {
			return nil
		}
		set, err := parsePPS(&r)
		if err != nil {
			if err == errFMO {
				p.pps[id] = &fmoPPS
			}
			return err
		}
		set.spsID = uint8(spsID)
		set.id = uint8(id)
		set.nal = slices.Clone(nal)
		p.pps[id] = &set
	default:
		return errNAL
	}
	return nil
}

// Reset forgets in-band and out-of-band parameter sets. Previously assembled
// access units retain the parameter set versions used by their pictures.
func (p *Parser) Reset() { *p = Parser{} }
