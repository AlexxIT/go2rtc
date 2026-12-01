package mp4

import (
	"io"

	"github.com/AlexxIT/go2rtc/pkg/v2/h26x"
)

// Segment is an immutable initialization or media segment. Header contains
// the complete initialization segment or the moof and mdat header. WriteTo
// writes the complete segment while borrowing sample bytes from the source.
// The segment can be retained after the muxer advances.
type Segment struct {
	Header          []byte
	Init            bool
	Generation      uint64
	ClockGeneration uint64

	sample sampleData
}

func (s Segment) WriteTo(w io.Writer) (int64, error) {
	n, err := write(w, s.Header)
	if err != nil || len(s.sample.data) == 0 {
		return n, err
	}
	if !s.sample.filtered {
		size, err := write(w, s.sample.data)
		return n + size, err
	}

	offset, start := 0, 0
	r := h26x.NewAVCC(s.sample.data)
	for nal := r.Next(); nal != nil; nal = r.Next() {
		end := offset + 4 + len(nal)
		if parameterSet(nal) {
			if start != offset {
				size, err := write(w, s.sample.data[start:offset])
				n += size
				if err != nil {
					return n, err
				}
			}
			start = end
		}
		offset = end
	}
	size, err := write(w, s.sample.data[start:])
	return n + size, err
}

func write(w io.Writer, data []byte) (int64, error) {
	if len(data) == 0 {
		return 0, nil
	}
	n, err := w.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	return int64(n), err
}

type sampleData struct {
	data     []byte
	size     uint32
	filtered bool
}

func prepareSample(data []byte, inBand bool) sampleData {
	if inBand {
		return sampleData{data: data, size: uint32(len(data))}
	}

	// Most SPS/PPS runs are a contiguous prefix. Slice it off directly;
	// an intervening SEI instead needs scatter writes to preserve NAL order.
	offset, first, last, size := 0, -1, 0, 0
	r := h26x.NewAVCC(data)
	for nal := r.Next(); nal != nil; nal = r.Next() {
		end := offset + 4 + len(nal)
		switch {
		case parameterSet(nal):
		case nal[0]&31 == 1 || nal[0]&31 == 5:
			// A normalized AU has parameter sets only before the VCL.
			if first < 0 {
				first = offset
			}
			size += len(data) - offset
			last = len(data)
		default:
			if first < 0 {
				first = offset
			}
			size += end - offset
			last = end
		}
		offset = end
		if last == len(data) {
			break
		}
	}
	if first < 0 {
		return sampleData{}
	}
	return sampleData{data: data[first:last:last], size: uint32(size), filtered: size != last-first}
}

func parameterSet(nal []byte) bool {
	typ := nal[0] & 31
	return typ == 7 || typ == 8
}
