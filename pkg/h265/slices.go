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
// Access units are passed through unchanged until one that begins a picture is
// followed, without loss, by one that begins with a later slice. From then on
// slices are collected until the next picture begins, which delays the output
// by one frame.
type sliceJoiner struct {
	handler core.HandlerFunc

	split   bool // the stream is known to deliver pictures in pieces
	started bool // the last unit began a picture and nothing was lost since

	pending *rtp.Packet // header of the first slice of the collected picture
	buf     []byte      // AVCC NAL units of the collected picture
}

// lost drops the collected picture, because it may be incomplete.
func (j *sliceJoiner) lost() {
	j.started = false
	j.pending = nil
}

func (j *sliceJoiner) push(packet *rtp.Packet) {
	first, ok := startsPicture(packet.Payload)

	if !j.split {
		if ok {
			// The first piece is already gone, so this one passes through too.
			j.split = !first && j.started
			j.started = first
		}
		j.handler(packet)
		return
	}

	switch {
	case !ok || !first:
		// The rest of the collected picture. Without a beginning it is useless.
		if j.pending == nil {
			return
		}
		j.append(packet.Payload)

	default:
		if j.pending != nil {
			clone := *j.pending
			clone.Payload = j.buf
			j.handler(&clone)
		}

		// The first slice defines the timestamp of the whole picture.
		header := *packet
		header.Marker = true
		j.pending = &header
		j.buf = append(j.buf[:0], packet.Payload...)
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
