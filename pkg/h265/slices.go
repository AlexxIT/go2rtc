package h265

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
	"github.com/pion/rtp"
)

// maxPictureSize limits the memory used for one joined access unit.
const maxPictureSize = 5 * 1024 * 1024

// sliceJoiner fixes cameras that set the RTP marker bit after every slice (and
// may give every slice its own timestamp), so one picture leaves the
// depacketizer as several access units. Decoders like MSE then show only the
// first slice.
//
// Until it is known how the camera works, the access unit that arrived last is
// held back. If the next one begins a new picture, the stream is left alone from
// then on. If it begins with a later slice, slices are collected until the next
// picture begins, which delays the output by one frame. Holding back the first
// unit matters: viewers start with a keyframe, and half a keyframe stays visible
// until the next one.
type sliceJoiner struct {
	handler core.HandlerFunc

	split   bool // the stream is known to deliver pictures in pieces
	whole   bool // the stream is known to deliver whole pictures
	started bool // the last unit began a picture and nothing was lost since

	pending *rtp.Packet // header of the collected picture or the unit held back
	buf     []byte      // AVCC NAL units of the collected picture
}

// lost drops the collected picture, because it may be incomplete.
func (j *sliceJoiner) lost() {
	j.started = false
	j.pending = nil
}

func (j *sliceJoiner) push(packet *rtp.Packet) {
	first, ok := startsPicture(packet.Payload)

	switch {
	case j.split:
		j.collect(packet, ok && first)

	case j.whole:
		if ok {
			// The first piece is already gone, so this one passes through too.
			j.split = !first && j.started
			j.started = first
		}
		j.handler(packet)

	default:
		j.detect(packet, first, ok)
	}
}

// detect holds back one unit until the next one shows how the camera works.
func (j *sliceJoiner) detect(packet *rtp.Packet, first, ok bool) {
	switch {
	case !ok:
		// Nothing to learn from a unit without a slice.
		j.flush()
		j.handler(packet)

	case j.pending == nil:
		j.hold(packet)
		j.started = first

	case first && !j.started:
		// The unit held back is the rest of a picture that began before the
		// viewer was connected.
		j.hold(packet)
		j.started = true

	case !first && j.started:
		j.split = true
		j.append(packet.Payload)

	default:
		// Two beginnings in a row, or a camera which never sets the flag.
		j.whole = true
		j.started = first
		j.flush()
		j.handler(packet)
	}
}

// collect joins the units of one picture until the next picture begins.
func (j *sliceJoiner) collect(packet *rtp.Packet, first bool) {
	if first {
		j.flush()
		j.hold(packet)
	} else if j.pending != nil {
		// Without a beginning the rest of a picture is useless.
		j.append(packet.Payload)
	}
}

// hold starts a new picture. Its first slice defines the timestamp.
func (j *sliceJoiner) hold(packet *rtp.Packet) {
	header := *packet
	header.Marker = true
	j.pending = &header
	j.buf = append(j.buf[:0], packet.Payload...)
}

// flush sends the collected picture.
func (j *sliceJoiner) flush() {
	if j.pending != nil {
		clone := *j.pending
		clone.Payload = j.buf
		j.pending = nil
		j.handler(&clone)
	}
}

// append adds the NAL units of a following slice. Parameter sets are skipped:
// the depacketizer prepends them to every IDR access unit.
func (j *sliceJoiner) append(avcc []byte) {
	for len(avcc) > 0 {
		size := annexb.AVCCNALUSize(avcc)
		if size == 0 || size > len(avcc) {
			return
		}

		switch NALUType(avcc[:size]) {
		case NALUTypeVPS, NALUTypeSPS, NALUTypePPS:
		default:
			j.buf = append(j.buf, avcc[:size]...)
		}

		avcc = avcc[size:]
	}

	if len(j.buf) > maxPictureSize {
		j.pending = nil
	}
}

// startsPicture reads first_slice_segment_in_pic_flag of the first slice in the
// access unit. ok is false if there is no slice.
func startsPicture(avcc []byte) (first, ok bool) {
	for len(avcc) > 0 {
		size := annexb.AVCCNALUSize(avcc)
		if size == 0 || size > len(avcc) {
			break
		}

		// VCL NAL unit types are 0..31, the flag is the first bit after the
		// 4 byte length and the 2 byte NAL unit header.
		if size > 6 && NALUType(avcc[:size]) < 32 {
			return avcc[6]&0x80 != 0, true
		}

		avcc = avcc[size:]
	}

	return false, false
}
