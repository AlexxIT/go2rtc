package nut

import (
	"encoding/binary"
	"io"
	"math"
	"slices"
)

const (
	// Use the conventional NUT syncpoint distance. A single frame may be larger.
	muxDistance = 32767

	// Absolute coded PTS values are biased by 1 << muxPTSShift.
	muxPTSShift = 14

	muxFrameFlags = flagStream | flagPTS | flagSize | flagCRC
)

// Muxer writes sequential NUT v3 streams. It does not write an index or
// support seeking. Calls to WriteFrame must be serialized by the caller.
// A write error is terminal: a partially written packet cannot be retried.
type Muxer struct {
	w io.Writer

	baseIDs   []uint8 // stream ID to time base ID
	baseCount uint64
	distance  int // bytes since the last syncpoint, or -1 before the first

	// Reuse scratch space across writes. io.Writer may cause local arrays
	// to escape to the heap, but it must not retain the supplied slices.
	frameHeader [64]byte
	startHeader [24]byte
	syncBody    [24]byte

	err error
}

// NewMuxer writes the container and stream headers. Payloads and codec
// configuration must already use the representation described by the stream headers.
func NewMuxer(w io.Writer, streams []Stream) (*Muxer, error) {
	if len(streams) == 0 {
		return nil, errInvalid
	}
	return newMuxer(w, streams)
}

func newMuxer(w io.Writer, streams []Stream) (*Muxer, error) {
	if len(streams) > 256 {
		return nil, errInvalid
	}

	m := &Muxer{
		w:        w,
		baseIDs:  make([]uint8, len(streams)),
		distance: -1,
	}

	// Validate every stream before writing anything to the pipe.
	// Tracks with the same clock share a time base in the main header.
	var bases []TimeBase
	for i, s := range streams {
		if (len(s.Tag) != 2 && len(s.Tag) != 4) ||
			len(s.Extra) > maxHeader-64 ||
			s.TimeBase.Num == 0 || s.TimeBase.Num > math.MaxInt32 ||
			s.TimeBase.Den == 0 || s.TimeBase.Den > math.MaxInt32 {
			return nil, errInvalid
		}

		switch s.Class {
		case classVideo:
			if s.Width == 0 || s.Height == 0 {
				return nil, errInvalid
			}

		case classAudio:
			if s.SampleRate == 0 || s.SampleRate > 768000 || s.Channels == 0 {
				return nil, errInvalid
			}

		default:
			return nil, errInvalid
		}

		j := slices.Index(bases, s.TimeBase)
		if j < 0 {
			j = len(bases)
			bases = append(bases, s.TimeBase)
		}
		m.baseIDs[i] = uint8(j)
	}

	// A speaker-only pipe has no media timestamps, but NUT still requires
	// one time base for the syncpoint following its metadata.
	if len(bases) == 0 {
		bases = []TimeBase{{1, 1000}}
	}

	m.baseCount = uint64(len(bases))

	initCRC()
	m.write([]byte(fileID))

	// Main header: version, stream count, max_distance, time base count.
	b := appendFields(nil, 3, uint64(len(streams)), muxDistance, m.baseCount)
	for _, tb := range bases {
		b = appendFields(b, uint64(tb.Num), uint64(tb.Den))
	}

	if len(streams) == 0 {
		// No frame codes are valid in a speaker-only header.
		b = appendFields(b, flagInvalid, 6, 0, 1, 0, 0, 0, 255)
	} else {
		// Only two frame codes are needed: ordinary and key frames. Both carry
		// the stream ID, absolute PTS, size and header CRC. Code 'N' is reserved
		// by the format and skipped automatically when expanding the table.
		b = appendFields(b, flagInvalid, 0)           // code 0
		b = appendFields(b, muxFrameFlags, 0)         // code 1
		b = appendFields(b, muxFrameFlags|flagKey, 0) // code 2

		// Mark the remaining 252 codes invalid in a single run (excluding 'N').
		// Six fields: pts_delta, size_mul, stream_id, size_lsb, reserved_count, count.
		b = appendFields(b, flagInvalid, 6, 0, 1, 0, 0, 0, 252)
	}
	b = appendFields(b, 0) // no elision prefixes
	m.writeHeader(mainCode, b)

	// Write one stream header for each registered track.
	for i, s := range streams {
		b = appendFields(b[:0], uint64(i), uint64(s.Class), uint64(len(s.Tag)))
		b = append(b, s.Tag...)

		// Frame CRC is always present, so max_pts_distance does not limit
		// the actual timestamps we write.
		b = appendFields(b,
			uint64(m.baseIDs[i]),   // time_base_id
			muxPTSShift,            // msb_pts_shift
			uint64(s.TimeBase.Den), // max_pts_distance
			0,                      // decode_delay
			0,                      // stream_flags
			uint64(len(s.Extra)),   // codec_specific_data length
		)
		b = append(b, s.Extra...)

		if s.Class == classVideo {
			// Unknown sample aspect ratio and colorspace.
			b = appendFields(b, uint64(s.Width), uint64(s.Height), 0, 0, 0)
		} else {
			// Integer sample rate (numerator, denominator) and channels.
			b = appendFields(b, uint64(s.SampleRate), 1, uint64(s.Channels))
		}

		m.writeHeader(streamCode, b)
	}

	if m.err != nil {
		return nil, m.err
	}

	return m, nil
}

// WriteFrame writes one complete frame without copying its media payload.
// PTS is non-negative and expressed in the stream's time base.
func (m *Muxer) WriteFrame(f Frame) error {
	if m.err != nil {
		return m.err
	}

	// The biased PTS and the packed syncpoint timestamp must both fit.
	if int(f.StreamID) >= len(m.baseIDs) ||
		f.PTS < 0 || f.PTS > maxPTS-(1<<muxPTSShift) ||
		len(f.Data) > maxFrame || f.EOR ||
		uint64(f.PTS) > (math.MaxInt64-255)/m.baseCount {
		return errInvalid
	}

	b := m.frameHeader[:0]

	// Use the full PTS representation instead of tracking wrap state in
	// the muxer. The header CRC protects large packets and PTS jumps.
	code := byte(1)
	if f.Key {
		code = 2
	}

	b = append(b, code)
	b = appendFields(b,
		uint64(f.StreamID),
		uint64(f.PTS)+(1<<muxPTSShift),
		uint64(len(f.Data)),
	)
	b = binary.BigEndian.AppendUint32(b, crc(0, b))

	// FFmpeg checks the distance from the most recent syncpoint at every
	// frame boundary. Large frames need a fresh syncpoint before the next.
	if m.distance < 0 || m.distance+len(b)+len(f.Data) > muxDistance {
		// global_key_pts packs a PTS and its time base ID into one integer.
		pts := uint64(f.PTS)*m.baseCount + uint64(m.baseIDs[f.StreamID])
		s := appendFields(m.syncBody[:0], pts, 0) // zero back_ptr: no seek on a pipe
		m.distance = m.writeHeader(syncCode, s)
	}

	m.write(b)
	m.write(f.Data)
	m.distance += len(b) + len(f.Data)

	return m.err
}

// writeHeader writes a start-code packet, including the optional CRC for
// large forward pointers and the mandatory CRC for the body.
func (m *Muxer) writeHeader(code uint64, body []byte) int {
	b := binary.BigEndian.AppendUint64(m.startHeader[:0], code)
	n := len(body) + 4
	b = appendFields(b, uint64(n))

	if n > 4096 {
		b = binary.BigEndian.AppendUint32(b, crc(0, b))
	}

	m.write(b)
	m.write(body)

	// The start-code header has already been written, so its scratch
	// space can now hold the body checksum.
	binary.BigEndian.PutUint32(m.startHeader[:4], crc(0, body))
	m.write(m.startHeader[:4])

	return len(b) + n
}

// Keep the first transport error. Subsequent writes must not append data to
// an incomplete packet; callers can still correct invalid frame arguments.
func (m *Muxer) write(b []byte) {
	if m.err != nil || len(b) == 0 {
		return
	}

	n, err := m.w.Write(b)
	if err == nil && n != len(b) {
		err = io.ErrShortWrite
	}
	m.err = err
}

// appendFields writes NUT's big-endian base-128 unsigned integers.
// The last byte has its high bit clear; unlike binary.PutUvarint, the
// most significant group is written first.
func appendFields(b []byte, values ...uint64) []byte {
	for _, v := range values {
		var tmp [10]byte
		i := len(tmp) - 1
		tmp[i] = byte(v & 127)

		for v >>= 7; v != 0; v >>= 7 {
			i--
			tmp[i] = byte(v&127) | 128
		}

		b = append(b, tmp[i:]...)
	}

	return b
}
