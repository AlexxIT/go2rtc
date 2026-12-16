// Package nut implements streaming input of the NUT multimedia container.
package nut

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

const (
	Signature = "nut/"
	fileID    = "nut/multimedia container\x00"
)

// Start codes consist of a two-byte ASCII identifier
// followed by six fixed random bytes.
const (
	mainCode   = 0x4e4d7a561f5f04ad // NM
	streamCode = 0x4e5311405bf2f9db // NS
	syncCode   = 0x4e4be4adeeca4569 // NK
	infoCode   = 0x4e49ab68b596ba78 // NI
	indexCode  = 0x4e58dd672f23e64e // NX
)

const (
	classVideo = 0
	classAudio = 1
)

const (
	maxHeader = 4 << 20
	maxFrame  = 64 << 20
	maxPTS    = 1 << 60
)

const (
	flagKey      = 1
	flagEOR      = 2
	flagPTS      = 8
	flagStream   = 16
	flagSize     = 32
	flagCRC      = 64
	flagReserved = 128
	flagHeader   = 1024
	flagMatch    = 2048
	flagCoded    = 4096
	flagInvalid  = 8192

	frameFlags = flagKey | flagEOR | flagPTS | flagStream | flagSize | flagCRC |
		flagReserved | flagHeader | flagMatch | flagCoded
)

var errInvalid = errors.New("nut: invalid data")

// TimeBase describes the duration of one NUT timestamp tick in seconds.
type TimeBase struct {
	Num uint32
	Den uint32
}

// Timestamp rescales a PTS in units of Num/Den seconds to an RTP clock.
// The result wraps modulo 2^32; fractional ticks are truncated toward zero.
func (t TimeBase) Timestamp(pts int64, rate uint32) uint32 {
	if t.Den == 0 {
		return 0
	}

	// Same clock rate, e.g. Opus: 48000 -> 48000.
	if rate == t.Den {
		return uint32(pts) * t.Num
	}

	// Integer scale, e.g. video: 25 -> 90000 (x3600).
	if rate%t.Den == 0 {
		return uint32(pts) * t.Num * (rate / t.Den)
	}

	return (timestampScale{num: uint64(t.Num) * uint64(rate), den: t.Den}).timestampFraction(pts)
}

// timestampScale is calculated once per track. The fraction is reduced so
// common clock ratios can be applied without wide division.
type timestampScale struct {
	num uint64
	den uint32
}

// timestampScale precomputes the exact ratio between the NUT time base and
// the RTP clock, reducing the fraction once instead of dividing on every frame.
func (t TimeBase) timestampScale(rate uint32) timestampScale {
	if t.Den == 0 {
		return timestampScale{}
	}

	num := uint64(t.Num) * uint64(rate)
	den := uint64(t.Den)

	// Euclid's algorithm: e.g. 90000/51200 reduces to 225/128,
	// allowing the per-frame division to become a right shift.
	a, b := num, den
	for b != 0 {
		a, b = b, a%b
	}

	return timestampScale{num: num / a, den: uint32(den / a)}
}

// timestamp applies the precomputed ratio. An integer ratio needs only
// 32-bit multiplication because RTP timestamps wrap modulo 2^32.
func (s timestampScale) timestamp(pts int64) uint32 {
	if s.den == 1 {
		return uint32(pts) * uint32(s.num)
	}
	return s.timestampFraction(pts)
}

// timestampFraction handles non-integer clock ratios without losing precision
// from an overflowing intermediate product, including negative timestamps.
func (s timestampScale) timestampFraction(pts int64) uint32 {
	if s.den == 0 {
		return 0
	}

	// Work with an unsigned magnitude so even math.MinInt64 is representable.
	n := uint64(pts)
	if pts < 0 {
		n = -n
	}

	var q uint64
	if s.den&(s.den-1) == 0 {
		// Only the low 32 bits of the quotient are needed. For a power-of-two
		// denominator (at most 2^31), the low 64 bits of the product suffice.
		q = (n * s.num) >> bits.TrailingZeros32(s.den)
	} else {
		hi, lo := bits.Mul64(n, s.num)
		den := uint64(s.den)
		if hi == 0 {
			q = lo / den
		} else {
			// Removing whole multiples of den from the high word changes
			// the quotient only by multiples of 2^64, irrelevant to RTP.
			// It also ensures the high word is smaller than the divisor.
			q, _ = bits.Div64(hi%den, lo, den)
		}
	}

	if pts < 0 {
		return -uint32(q)
	}
	return uint32(q)
}

// Stream holds the NUT stream header and its running PTS reference.
// Extra is codec-specific configuration data, not a media frame.
type Stream struct {
	Tag           string
	Extra         []byte
	TimeBase      TimeBase
	SampleRate    uint32
	Width, Height uint16
	Class         uint8 // 0 video, 1 audio, 2 subtitle, 3 data
	Channels      uint8

	shift          uint8  // msb_pts_shift: width of the wrapped PTS field
	maxPTSDistance uint64 // larger PTS jumps require a frame header CRC
	lastPTS        int64  // reference for the next delta or wrapped PTS
}

// Frame is a reconstructed NUT media packet. PTS is in the stream time
// base; Data includes any restored header prefix and excludes NUT framing.
// Returned by value to avoid a separate allocation for the descriptor.
type Frame struct {
	Data     []byte
	PTS      int64
	StreamID uint8
	Key      bool
	EOR      bool // end of relevance, not necessarily end of stream
}

// frameCode is one expanded entry of the main header's frame code table.
// Small field types keep the 256-entry lookup table compact.
type frameCode struct {
	flags     uint16
	sizeMul   uint16 // multiplier for the optional size_msb field
	size      uint16 // size_lsb: constant part of the reconstructed size
	ptsDelta  int16
	streamID  uint8
	reserved  uint8
	headerIdx uint8
}

// Demuxer maintains the packet parsing state of a single sequential input.
// ReadFrame must be called serially; no seeking or internal resync is used.
type Demuxer struct {
	rd            *bufio.Reader
	maxDistance   int
	Streams       []Stream
	bases         []TimeBase
	codes         [256]frameCode
	prefixes      [][]byte
	main          []byte
	streamHeaders [][]byte
}

// NewDemuxer opens a forward-only NUT version 3 stream and reads its main
// header and all stream headers. Track discovery does not require waiting
// for a syncpoint or the first media frame.
func NewDemuxer(r io.Reader) (*Demuxer, error) {
	d := &Demuxer{rd: core.NewBufferedReader(r)}

	b := make([]byte, len(fileID))
	if _, err := io.ReadFull(d.rd, b); err != nil {
		return nil, err
	}

	if string(b) != fileID {
		return nil, errInvalid
	}

	code, err := d.readStartCode()
	if err != nil {
		return nil, err
	}

	if code != mainCode {
		return nil, errInvalid
	}

	// The signature and first start code matched. Allocate the shared CRC
	// table only for actual NUT inputs, before reading protected fields.
	initCRC()

	d.main, err = d.readHeader(code)
	if err != nil {
		return nil, err
	}
	if err = d.parseMain(d.main); err != nil {
		return nil, err
	}

	if err = d.readStreamHeaders(); err != nil {
		return nil, err
	}

	return d, nil
}

// readStreamHeaders collects one header for each declared stream, allowing
// interleaved info packets. The original bytes are retained to detect
// changes when the muxer repeats its headers later.
func (d *Demuxer) readStreamHeaders() error {
	// Limit the accumulated header data, including ignored info packets,
	// while waiting for all streams to be declared.
	budget := 8 << 20
	for count := 0; count < len(d.Streams); {
		code, err := d.readStartCode()
		if err != nil {
			return err
		}

		b, err := d.readHeader(code)
		if err != nil {
			return err
		}

		budget -= len(b) + 8
		if budget < 0 {
			return errInvalid
		}

		switch code {
		case streamCode:
			id, err := d.parseStream(b)
			if err != nil {
				return err
			}

			// A duplicate stream ID must not count as another discovered track.
			if d.streamHeaders[id] != nil {
				return errInvalid
			}

			d.streamHeaders[id] = b
			count++
		case infoCode:
		default:
			return errInvalid
		}
	}
	return nil
}

// readStartCode reads the eight-byte big-endian marker of a NUT header.
// It expects the reader to already be at a packet boundary, not a resync scan.
func (d *Demuxer) readStartCode() (uint64, error) {
	var b [8]byte
	_, err := io.ReadFull(d.rd, b[:])
	return binary.BigEndian.Uint64(b[:]), err
}

// readHeader reads the forward pointer and validates the checksums of a
// start-code packet. It returns the header body without its trailing CRC.
func (d *Demuxer) readHeader(code uint64) ([]byte, error) {
	// The optional forward-pointer CRC covers the start code and the
	// encoded pointer itself, not just its decoded numeric value.
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], code)
	f := fieldReader{r: d.rd, crc: crc(0, b[:])}
	n := f.readUint32(maxHeader)
	if f.err != nil {
		return nil, f.err
	}

	// forward_ptr includes the mandatory trailing four-byte header CRC.
	if n < 4 {
		return nil, errInvalid
	}

	// Large headers have an additional CRC before the body, allowing
	// the forward pointer to be checked before allocating the body buffer.
	if n > 4096 {
		if _, err := io.ReadFull(d.rd, b[:4]); err != nil {
			return nil, err
		}

		if crc(f.crc, b[:4]) != 0 {
			return nil, fmt.Errorf("%w: header pointer CRC", errInvalid)
		}
	}

	data := make([]byte, n)
	if _, err := io.ReadFull(d.rd, data); err != nil {
		return nil, err
	}

	// The body checksum is independent of the forward-pointer checksum.
	if crc(0, data) != 0 {
		return nil, fmt.Errorf("%w: header CRC", errInvalid)
	}

	return data[:len(data)-4], nil
}

// parseMain decodes the version, stream count, syncpoint distance, time
// bases and compressed frame code table. It also loads optional header
// elision prefixes used to reconstruct subsequent frame payloads.
func (d *Demuxer) parseMain(b []byte) error {
	f := fieldReader{buf: b}
	// FFmpeg reads NUT versions 2–4 and writes version 3 by default.
	// Version 4 adds experimental PIPE and BROADCAST modes.
	if v := f.readUint64(math.MaxUint64); v != 3 {
		return fmt.Errorf("nut: unsupported version %d", v)
	}

	// Bound the stream table to 256 entries; frame stream IDs then fit in uint8.
	// Zero streams are used for speaker-only pipe discovery.
	count := f.readUint32(256)

	d.Streams = make([]Stream, count)
	d.streamHeaders = make([][]byte, count)

	// Clamp max_distance to 64 KiB instead of rejecting larger encoded
	// values. It is also used to decide whether a frame needs a CRC.
	d.maxDistance = int(min(f.readUint64(math.MaxUint64), 65536))

	n := f.readUint32(256)
	if n == 0 {
		return errInvalid
	}

	d.bases = make([]TimeBase, n)
	for i := range d.bases {
		// Positive 31-bit rational components keep time-base cross-products
		// within uint64, even on 32-bit hosts.
		num := f.readUint32(math.MaxInt32)
		den := f.readUint32(math.MaxInt32)
		if num == 0 || den == 0 {
			return errInvalid
		}
		d.bases[i] = TimeBase{num, den}
	}

	if err := d.parseFrameCodes(&f, count); err != nil {
		return err
	}

	return d.parsePrefixes(&f)
}

// parseFrameCodes expands the main header's run-length-coded frame table
// into a direct lookup indexed by the first byte of a media frame. The
// entries provide default flags, stream IDs, PTS deltas and size parameters.
func (d *Demuxer) parseFrameCodes(f *fieldReader, streamCount uint32) error {
	// Several fields inherit their previous value when omitted from a run.
	// size and reserved are reset separately below.
	code := frameCode{sizeMul: 1}
	for i := 0; i < 256; {
		code.flags = uint16(f.readUint32(math.MaxUint16))
		fieldCount := f.readUint32(256)

		if fieldCount > 0 {
			code.ptsDelta = f.readInt16()
		}

		if fieldCount > 1 {
			code.sizeMul = uint16(f.readUint32(math.MaxUint16))
		}

		if fieldCount > 2 {
			code.streamID = uint8(f.readUint32(max(streamCount, 1) - 1))
		}

		code.size = 0
		if fieldCount > 3 {
			code.size = uint16(f.readUint32(math.MaxUint16))
		}

		code.reserved = 0
		if fieldCount > 4 {
			code.reserved = uint8(f.readUint32(math.MaxUint8))
		}

		// An explicit count overrides the implicit size_mul - size_lsb run.
		var run uint32
		if fieldCount > 5 {
			run = f.readUint32(256)
		} else if code.sizeMul >= code.size {
			run = uint32(code.sizeMul - code.size)
		}

		if fieldCount > 6 {
			f.skipUint() // match_time_delta (ignored)
		}

		if fieldCount > 7 {
			code.headerIdx = uint8(f.readUint32(127))
		}

		// Consume extension fields not interpreted by this reader.
		for j := fieldCount; j > 8; j-- {
			f.skipUint()
		}

		if f.err != nil {
			return f.err
		}

		if streamCount == 0 && code.flags&flagInvalid == 0 {
			return errInvalid
		}

		if run == 0 || run > 256 || uint32(code.size)+run-1 > math.MaxUint16 {
			return errInvalid
		}

		// Each entry in a run increments size_lsb. The byte 'N' is
		// reserved for start codes and does not consume a run entry.
		for j := range run {
			if i == 'N' {
				d.codes[i].flags = flagInvalid
				i++
			}
			if i >= 256 {
				return errInvalid
			}
			d.codes[i] = code
			d.codes[i].size += uint16(j)
			i++
		}
	}
	return nil
}

// parsePrefixes reads the optional header elision table. Frame headers can
// refer to one of these byte sequences instead of transmitting it again.
func (d *Demuxer) parsePrefixes(f *fieldReader) error {
	// Index zero means no elision; stored prefixes start at index one.
	d.prefixes = [][]byte{nil}
	if len(f.buf) > 0 {
		n := f.readUint32(127)
		for range n {
			size := f.readUint32(math.MaxUint8)
			if size == 0 {
				return errInvalid
			}
			d.prefixes = append(d.prefixes, f.readBytes(size))
		}
	}

	if f.err != nil {
		return f.err
	}

	// Validate default prefix references once before accepting frames.
	for _, c := range d.codes {
		if c.flags&flagInvalid == 0 && int(c.headerIdx) >= len(d.prefixes) {
			return errInvalid
		}
	}
	return nil
}

// parseStream decodes a stream header into codec metadata and timestamp
// state. The returned stream ID refers to the slots allocated by parseMain.
// Unsupported stream classes are retained so their frames can still be read.
func (d *Demuxer) parseStream(b []byte) (uint32, error) {
	f := fieldReader{buf: b}
	id := f.readUint32(uint32(len(d.Streams) - 1))
	s := Stream{Class: uint8(f.readUint32(3))}

	// The codec tag is a byte string of length two or four, not necessarily
	// printable ASCII (audio tags can be numeric WAVE format identifiers).
	n := f.readUint32(4)
	if n != 2 && n != 4 {
		return 0, errInvalid
	}

	s.Tag = string(f.readBytes(n))
	tb := f.readUint32(uint32(len(d.bases) - 1))
	s.TimeBase = d.bases[tb]
	s.shift = uint8(f.readUint32(15))
	s.maxPTSDistance = f.readUint64(math.MaxUint64)
	f.skipUint() // decode_delay
	f.skipUint() // stream_flags

	// Extra is exported; keep it independent of the saved stream header.
	s.Extra = bytes.Clone(f.readBytes(f.readUint32(maxHeader)))

	switch s.Class {
	case classVideo:
		s.Width = uint16(f.readUint32(math.MaxUint16))
		s.Height = uint16(f.readUint32(math.MaxUint16))
		f.skipUint() // sample_width
		f.skipUint() // sample_height
		f.skipUint() // colorspace_type
		if s.Width == 0 || s.Height == 0 {
			return 0, errInvalid
		}
	case classAudio:
		// NUT encodes sample rate as a rational. This reader supports
		// integer rates only, matching core.Codec.ClockRate.
		s.SampleRate = f.readUint32(768000)
		den := f.readUint64(math.MaxUint64)
		s.Channels = uint8(f.readUint32(math.MaxUint8))
		if s.SampleRate == 0 || s.Channels == 0 || den != 1 {
			return 0, errInvalid
		}
	}

	if f.err != nil {
		return 0, f.err
	}

	d.Streams[id] = s
	return id, nil
}

// parseSyncpoint resets the PTS reference for every stream using a shared
// syncpoint timestamp. Each stream may use a different rational time base.
func (d *Demuxer) parseSyncpoint(b []byte) error {
	f := fieldReader{buf: b}
	global := f.readUint64(math.MaxUint64)
	f.skipUint() // back_ptr
	if f.err != nil {
		return f.err
	}

	// global_key_pts packs a timestamp and time-base index together:
	// global = pts * time_base_count + time_base_id.
	n := uint64(len(d.bases))
	tb := d.bases[global%n]
	p := global / n

	// Convert the shared syncpoint to each stream's time base, rounding down.
	for i := range d.Streams {
		s := &d.Streams[i]
		num := uint64(tb.Num) * uint64(s.TimeBase.Den)
		den := uint64(tb.Den) * uint64(s.TimeBase.Num)

		// Use a 128-bit product; reject quotients that cannot fit in uint64
		// before calling bits.Div64, which would otherwise panic.
		hi, lo := bits.Mul64(p, num)
		if hi >= den {
			return errInvalid
		}

		pts, _ := bits.Div64(hi, lo, den)
		if pts > maxPTS {
			return errInvalid
		}

		s.lastPTS = int64(pts)
	}
	return nil
}

// ReadFrame consumes start-code packets until the next media frame is
// found. It accepts repeated identical headers, updates syncpoint state,
// and skips unused metadata and index packets. No seek support is needed.
func (d *Demuxer) ReadFrame() (Frame, error) {
	if len(d.Streams) == 0 {
		return Frame{}, errInvalid
	}

	for {
		code, err := d.rd.ReadByte()
		if err != nil {
			return Frame{}, err
		}

		// All NUT start codes begin with 'N'; other bytes index the
		// frame code table directly.
		if code != 'N' {
			return d.readFrame(code)
		}

		var b [8]byte
		b[0] = code
		if _, err = io.ReadFull(d.rd, b[1:]); err != nil {
			return Frame{}, err
		}

		sc := binary.BigEndian.Uint64(b[:])
		data, err := d.readHeader(sc)
		if err != nil {
			return Frame{}, err
		}

		// Repeated headers are allowed but configuration changes are not:
		// existing tracks were created from the initial headers.
		switch sc {
		case syncCode:
			if err = d.parseSyncpoint(data); err != nil {
				return Frame{}, err
			}
		case mainCode:
			if !bytes.Equal(data, d.main) {
				return Frame{}, errors.New("nut: changed main header")
			}
		case streamCode:
			f := fieldReader{buf: data}
			id := f.readUint32(uint32(len(d.Streams) - 1))
			if f.err != nil || !bytes.Equal(data, d.streamHeaders[id]) {
				return Frame{}, errors.New("nut: changed stream header")
			}
		case infoCode, indexCode:
		default:
			return Frame{}, errInvalid
		}
	}
}

// readFrame reconstructs a media packet from its frame code and optional
// header fields, validates size and CRC constraints, and restores any
// elided payload prefix. PTS state is committed only after a complete read.
func (d *Demuxer) readFrame(code byte) (Frame, error) {
	c := d.codes[code]
	f := fieldReader{r: d.rd, crc: crcByte(0, code)}

	// The frame code supplies the default flags. FLAG_CODED adds an XOR
	// mask that can toggle individual optional fields for this frame.
	flags := c.flags
	if flags&flagInvalid != 0 {
		return Frame{}, errInvalid
	}
	if flags&flagCoded != 0 {
		flags ^= uint16(f.readUint32(math.MaxUint16))
	}
	if flags&^frameFlags != 0 {
		return Frame{}, errors.New("nut: unsupported frame flags")
	}

	id := c.streamID
	if flags&flagStream != 0 {
		id = uint8(f.readUint32(uint32(len(d.Streams) - 1)))
	}
	if int(id) >= len(d.Streams) {
		return Frame{}, errInvalid
	}

	s := &d.Streams[id]
	// Without an explicit coded_pts, the table supplies a signed delta
	// relative to the preceding PTS of this stream.
	pts := s.lastPTS + int64(c.ptsDelta)
	if flags&flagPTS != 0 {
		v := f.readUint64(maxPTS)
		mod := int64(1) << s.shift
		// Small values contain only the low PTS bits. Unwrap them around
		// lastPTS using a window of width mod; larger values encode an
		// absolute PTS biased by mod.
		if v < uint64(mod) {
			base := s.lastPTS - (mod-1)/2
			pts = base + ((int64(v) - base) & (mod - 1))
		} else {
			pts = int64(v) - mod
		}
	}

	// data_size = size_lsb + size_mul * size_msb. Check the bound before
	// multiplying, so the calculation is safe even with 32-bit int.
	size := int(c.size)
	if flags&flagSize != 0 {
		n := int(f.readUint32(maxFrame))
		mul := int(c.sizeMul)
		if mul == 0 || n > (maxFrame-size)/mul {
			return Frame{}, errInvalid
		}
		size += mul * n
	}

	if flags&flagMatch != 0 {
		f.skipUint() // match_time_delta (ignored)
	}

	// A frame may override the default elision prefix from its table entry.
	idx := int(c.headerIdx)
	if flags&flagHeader != 0 {
		idx = int(f.readUint32(uint32(len(d.prefixes) - 1)))
	}

	// Reserved fields are varints, not raw padding bytes. They are still
	// included in the running frame header CRC.
	n := uint32(c.reserved)
	if flags&flagReserved != 0 {
		n = f.readUint32(math.MaxUint8)
	}
	for range n {
		f.skipUint()
	}
	if f.err != nil {
		return Frame{}, f.err
	}

	if idx >= len(d.prefixes) || size > maxFrame || pts < -maxPTS || pts > maxPTS {
		return Frame{}, errInvalid
	}

	// Header elision is disabled for frames larger than 4096 bytes.
	if size > 4096 {
		idx = 0
	}
	prefix := d.prefixes[idx]
	if size < len(prefix) {
		return Frame{}, errInvalid
	}

	// The frame CRC covers the encoded header (including the frame code),
	// not the media payload.
	if flags&flagCRC != 0 {
		var b [4]byte
		if _, err := io.ReadFull(d.rd, b[:]); err != nil {
			return Frame{}, err
		}
		if crc(f.crc, b[:]) != 0 {
			return Frame{}, fmt.Errorf("%w: frame header CRC", errInvalid)
		}
	} else {
		// Large stored payloads or large PTS jumps must carry a header CRC.
		delta := pts - s.lastPTS
		if delta < 0 {
			delta = -delta
		}

		if size-len(prefix) > 2*d.maxDistance || uint64(delta) > s.maxPTSDistance {
			return Frame{}, fmt.Errorf("%w: missing frame header CRC", errInvalid)
		}
	}

	// Allocate the final payload once and prepend the elided bytes.
	// Only the remaining portion is present in the input stream.
	data := make([]byte, size)
	copy(data, prefix)
	if _, err := io.ReadFull(d.rd, data[len(prefix):]); err != nil {
		return Frame{}, err
	}

	s.lastPTS = pts

	return Frame{
		StreamID: id,
		PTS:      pts,
		Key:      flags&flagKey != 0,
		EOR:      flags&flagEOR != 0,
		Data:     data,
	}, nil
}
