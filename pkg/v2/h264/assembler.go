package h264

import (
	"errors"

	"github.com/AlexxIT/go2rtc/pkg/v2/h26x"
)

const maxAUSize = 16 << 20

var errAUSize = errors.New("h264: access unit exceeds size limit")

// Discontinuity describes how loss affects the picture at a Boundary.
type Discontinuity uint8

const (
	// Continuous is the default for NAL and timing events.
	Continuous Discontinuity = iota
	// DamagedPicture reports loss or corruption affecting this picture.
	DamagedPicture
	// PossibleMissingStart follows a gap that crossed timestamps. The next
	// picture needs a slice starting at macroblock zero to resynchronize.
	PossibleMissingStart
)

// Boundary carries optional transport information for a NAL or a standalone
// timing or loss event. Pass Boundary{} for a NAL without transport framing.
type Boundary struct {
	Timestamp     uint32
	HasTimestamp  bool
	Marker        bool
	Discontinuity Discontinuity
}

// AccessUnit is a picture in four-byte length-prefixed AVCC format. Published
// units own their AVCC storage and may be retained or shared indefinitely.
// Treat AVCC as read-only and construct a new AccessUnit for different bytes.
// The Normalizer fills in RandomAccess, HasParameterSets, and Discardable.
type AccessUnit struct {
	AVCC         []byte
	Timestamp    uint32
	HasTimestamp bool
	RandomAccess RandomAccess

	// HasParameterSets reports whether the primary picture's referenced
	// PPS and SPS were available to the parser. The normalizer supplies
	// them in this AU if the output needs them.
	HasParameterSets bool

	// Discardable reports whether this complete AU carries only a
	// non-reference frame and can be omitted without affecting the decoding
	// of later pictures. This is more restrictive than NonReference.
	Discardable bool

	info pictureInfo
}

// NonReference reports whether the primary coded picture has nal_ref_idc zero
// (H.264 §7.4.1). Its access unit can still carry required decoder state.
func (au AccessUnit) NonReference() bool {
	return au.info.hasVCL && !au.info.first.ref
}

// RecoveryPoint returns the selected recovery message for a normalized AU,
// including one classified as IDR. An immediate point can signal inexact
// recovery.
func (au AccessUnit) RecoveryPoint() (RecoveryPointInfo, bool) {
	return au.info.recovery.info, au.info.recovery.present
}

// ParameterSets returns the read-only SPS and PPS snapshots that belong to
// the primary picture. It returns nil slices when the active pair is unknown.
func (au AccessUnit) ParameterSets() (sps, pps []byte) {
	if au.info.first.sps == nil {
		return nil, nil
	}
	sps, pps = au.info.first.sps.nal, au.info.first.pps.nal
	return sps[:len(sps):len(sps)], pps[:len(pps):len(pps)]
}

type pictureInfo struct {
	first       sliceHeader
	filterBytes int
	recovery    recoveryPoint
	hasVCL      bool
	hasSets     bool
	hasStateNAL bool
}

// Assembler frames complete H.264 NAL units without depending on RTP. Create
// one with NewAssembler. By default a marker on a VCL or suffix NAL can emit
// the picture immediately. Set IgnoreMarker for streams that mark individual
// slices prematurely. Framing then waits for a picture or timestamp boundary,
// a terminating NAL, or Flush.
//
// Without the referenced SPS and PPS, an AU needs an AUD, a trusted ending
// marker, or a common timestamp on every primary slice. The timestamp fallback
// assumes successive pictures have distinct timestamps. Input lacking these
// signals is discarded until framing can be established.
// At startup and after a discontinuity, the first accepted primary slice must
// start at macroblock zero. This camera-stream heuristic also applies to
// pictures with an AUD or a marker.
type Assembler struct {
	IgnoreMarker bool

	parser       *Parser
	onDrop       func()
	buf          []byte
	info         pictureInfo
	timestamp    uint32
	hasTimestamp bool
	damaged      bool
	haveLost     bool
	lost         sliceHeader
	synced       bool
	endSequence  bool
	hasAUD       bool
	pictureTimed bool
}

// NewAssembler creates an assembler. A nil parser creates a private cache.
func NewAssembler(parser *Parser) *Assembler {
	if parser == nil {
		parser = &Parser{}
	}
	return &Assembler{parser: parser}
}

// Push consumes a complete NAL. Pass nil for a standalone Boundary event.
// The assembler transfers the completed buffer to emit. The input NAL may be
// reused as soon as Push returns.
// A malformed or unsupported NAL returns an error and can drop its picture.
// An invalid SEI payload is kept without its invalid recovery metadata.
func (a *Assembler) Push(nal []byte, b Boundary, emit func(AccessUnit)) error {
	if b.HasTimestamp {
		// RTP sampling timestamps can decrease in decoding order (RFC 6184
		// §5.1), but a change can close the pending picture.
		if a.hasTimestamp && a.timestamp != b.Timestamp {
			if a.info.hasVCL {
				a.finish(emit, false)
			} else if a.damaged {
				a.clearPicture()
			}
			// Unattached prefix NALs can have their own timestamps.
		}
		a.timestamp, a.hasTimestamp = b.Timestamp, true
	}

	switch b.Discontinuity {
	case DamagedPicture:
		a.damage()
	case PossibleMissingStart:
		a.synced = false
	}
	if nal == nil {
		return nil
	}

	typ, err := nalType(nal)
	if err != nil {
		a.damage()
		return err
	}
	if a.endSequence && typ != nalEnd {
		a.finish(emit, false)
	}

	switch typ {
	case nalSlice, nalIDR:
		if err = a.pushSlice(typ, nal, b.HasTimestamp, emit); err != nil {
			return err
		}
	case nalFiller, nalEndSeq, nalEnd:
		if !a.info.hasVCL {
			if typ != nalFiller {
				a.clearPicture()
			}
			return nil
		}
		a.endSequence = typ == nalEndSeq
		a.info.hasStateNAL = a.info.hasStateNAL || typ != nalFiller
	case nalAUD, nalSPS, nalPPS, nalSEI:
		// H.264 §7.4.1.2.3 places these NAL units before the primary picture.
		// Close any pending picture before updating the parameter-set cache.
		if a.info.hasVCL {
			a.finish(emit, false)
		}
		if typ == nalAUD || (a.damaged && a.haveLost) {
			a.clearPicture()
		}

		if typ == nalSPS || typ == nalPPS {
			if err = a.parser.addParameterSet(typ, nal); err != nil {
				a.damage()
				return err
			}
		}
		if a.damaged {
			return nil
		}

		switch typ {
		case nalAUD:
			a.hasAUD = true
		case nalSPS, nalPPS:
			a.info.hasSets = true
		case nalSEI:
			a.info.hasStateNAL = true
			a.info.recovery.readSEI(nal)
		}
	}

	marker := !a.IgnoreMarker && b.Marker
	if a.damaged {
		// The ending marker can close a damaged picture. Keep synchronization
		// disabled so the following picture still has to start at MB zero.
		if marker && (typ == nalSlice || typ == nalIDR) {
			a.clearPicture()
		}
		return nil
	}
	if (typ == nalSlice || typ == nalIDR) && !a.info.hasVCL {
		return nil
	}

	if len(nal)+4 > maxAUSize-len(a.buf) {
		a.damage()
		return errAUSize
	}
	if typ == nalAUD || typ == nalFiller {
		a.info.filterBytes += len(nal) + 4
	}
	a.buf, _ = h26x.AppendAVCC(a.buf, nal)

	// Keep an unmarked end-of-sequence attached so a following end-of-stream
	// NAL can share the same AU. Some cameras also mark standalone prefix
	// NAL units, so a marker can close an AU only after primary VCL.
	if a.info.hasVCL && (marker || typ == nalEnd) {
		a.finish(emit, marker)
	}
	return nil
}

func (a *Assembler) pushSlice(typ byte, nal []byte, timed bool, emit func(AccessUnit)) error {
	h, err := a.parser.parseSlice(typ, nal)
	if err != nil {
		a.damage()
		return err
	}
	if h.redundant {
		a.info.hasStateNAL = true
		return nil
	}

	if a.damaged {
		// With no surviving header, remember the next slice for comparisons.
		// A boundary or a provably different picture can end quarantine.
		if !a.haveLost {
			a.lost, a.haveLost = h, true
			return nil
		}
		if h.comparePicture(a.lost) != differentPicture {
			return nil
		}
		a.clearPicture()
	}

	if a.info.hasVCL {
		switch h.comparePicture(a.info.first) {
		case differentPicture:
			a.finish(emit, false)
		case unknownPicture:
			a.pictureTimed = a.pictureTimed && timed
		}
	}

	if !a.synced {
		// Joining a camera stream can expose the end of a picture first,
		// even with a valid timestamp and marker. Require MB zero until a
		// picture starts cleanly. Once synced, compare slice headers instead.
		if h.firstMB != 0 {
			a.damage()
			a.lost, a.haveLost = h, true
			return nil
		}
		a.synced = true
	}

	if !a.info.hasVCL {
		a.info.first, a.info.hasVCL = h, true
		a.pictureTimed = timed
	}
	return nil
}

// Flush emits a pending picture and discards unattached prefix data. It
// retains parameter sets and requires synchronization on subsequent input.
func (a *Assembler) Flush(emit func(AccessUnit)) {
	a.finish(emit, false)
	a.Reset()
}

// Reset discards pending data and transport state. Cached parameter sets
// survive, and the next picture starts synchronization afresh.
func (a *Assembler) Reset() {
	a.clearPicture()
	a.hasTimestamp, a.timestamp = false, 0
	a.synced = false
}

func (a *Assembler) damage() {
	if a.info.hasVCL {
		a.lost, a.haveLost = a.info.first, true
	}
	a.buf = a.buf[:0]
	a.info = pictureInfo{}
	a.endSequence, a.damaged = false, true
	a.hasAUD, a.pictureTimed, a.synced = false, false, false
	a.reportDrop()
}

func (a *Assembler) reportDrop() {
	if a.onDrop != nil {
		a.onDrop()
	}
}

func (a *Assembler) clearPicture() {
	a.buf = a.buf[:0]
	a.info = pictureInfo{}
	a.damaged, a.haveLost, a.lost = false, false, sliceHeader{}
	a.endSequence, a.hasAUD, a.pictureTimed = false, false, false
}

func (a *Assembler) finish(emit func(AccessUnit), marker bool) {
	if a.info.hasVCL {
		if a.info.first.sps != nil || a.hasAUD || a.pictureTimed || marker {
			au := AccessUnit{
				AVCC:         a.buf[:len(a.buf):len(a.buf)],
				Timestamp:    a.timestamp,
				HasTimestamp: a.hasTimestamp,
				info:         a.info,
			}
			a.buf = nil
			a.clearPicture()
			emit(au)
			return
		} else {
			// A discarded, unframed picture cannot establish synchronization.
			a.synced = false
			a.reportDrop()
		}
	}
	a.clearPicture()
}
