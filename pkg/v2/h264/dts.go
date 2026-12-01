package h264

import (
	"errors"
	"math"
	"math/bits"

	"github.com/AlexxIT/go2rtc/pkg/v2/h26x"
)

// ClockRate is the H.264 RTP sampling frequency in RFC 6184 §5.1.
const ClockRate = 90000

const maxReorder = 16 // H.264 Annex A.3.1, maximum DPB capacity in frames.

var errTiming = errors.New("h264: missing or unsupported picture timing")

// TimedAccessUnit retains the input picture and its presentation coordinate
// alongside its decoding coordinate. Both times are in 90 kHz ticks.
type TimedAccessUnit struct {
	AccessUnit
	PTS, DTS int64
}

// DTS assigns decoding times to configured progressive pictures in decoding
// order. Start at an IDR. Use a fresh value after decoding discontinuity.
//
// When the first picture carries usable HRD picture timing, subtract the
// signaled DPB output delay from each PTS. Otherwise derive a decoding
// schedule from the observed presentation instants (including VFR gaps).
// Each successive picture in decoding order takes the earliest unused
// presentation instant, after bounded lookahead. This estimates a schedule,
// since POC describes output order (H.264 §8.2.1) and carries no clock times.
// The bound comes from VUI or falls back to 16 frames. A sequence advertising
// zero reordering needs no lookahead. Flush drains the remaining pictures.
type DTS struct {
	queue   [maxReorder + 1]TimedAccessUnit
	times   [maxReorder + 1]int64
	head    int
	count   int
	reorder int
	last    int64
	started bool
	emitted bool
	hrd     bool
}

// Push accepts a normalized picture and its unwrapped PTS. The callback
// receives timed pictures in decoding order. After an error discard this DTS.
func (d *DTS) Push(au AccessUnit, pts int64, emit func(TimedAccessUnit) error) error {
	s := au.info.first.sps
	if s == nil || !s.frameOnly || (!d.started && au.RandomAccess != IDR) {
		return errTiming
	}
	if !d.started {
		d.started = true
		_, d.hrd = hrdDelay(au)
	}

	picture := TimedAccessUnit{AccessUnit: au, PTS: pts}
	if d.hrd {
		delay, ok := hrdDelay(au)
		if !ok || pts < math.MinInt64+delay {
			return errTiming
		}
		return d.emit(picture, pts-delay, emit)
	}

	// A later SPS can require more lookahead. Keep the larger bound until
	// reset so already buffered pictures retain their protection.
	depth := int(s.timing.reorder)
	if depth < 0 {
		depth = maxReorder
	}
	d.reorder = max(d.reorder, depth)
	d.queue[(d.head+d.count)%len(d.queue)] = picture
	i := d.count
	for i != 0 && d.times[i-1] > pts {
		d.times[i] = d.times[i-1]
		i--
	}
	d.times[i] = pts
	d.count++
	if d.count > d.reorder {
		return d.pop(emit)
	}
	return nil
}

// Flush drains the reorder window at end of input. It creates no timestamp
// or duration beyond the final observed picture.
func (d *DTS) Flush(emit func(TimedAccessUnit) error) error {
	for d.count != 0 {
		if err := d.pop(emit); err != nil {
			return err
		}
	}
	return nil
}

func (d *DTS) pop(emit func(TimedAccessUnit) error) error {
	picture, decode := d.queue[d.head], d.times[0]
	d.queue[d.head] = TimedAccessUnit{}
	d.head = (d.head + 1) % len(d.queue)
	copy(d.times[:], d.times[1:d.count])
	d.count--
	return d.emit(picture, decode, emit)
}

func (d *DTS) emit(au TimedAccessUnit, decode int64, emit func(TimedAccessUnit) error) error {
	if d.emitted && decode <= d.last {
		return errors.New("h264: decoding time is not increasing within the reorder window")
	}
	d.emitted, d.last = true, decode
	au.DTS = decode
	return emit(au)
}

// FixedFrameDuration returns the SPS's exact progressive fixed frame period
// in 90 kHz ticks, or zero when it is unavailable or fractional.
func (au AccessUnit) FixedFrameDuration() uint32 {
	s := au.info.first.sps
	if s == nil || !s.frameOnly || !s.timing.fixed || s.timing.picStruct {
		return 0
	}
	n := uint64(2*ClockRate) * uint64(s.timing.units)
	q := n / uint64(s.timing.scale)
	if q > math.MaxUint32 || n%uint64(s.timing.scale) != 0 {
		return 0
	}
	return uint32(q)
}

// H.264 D.1.3 and D.2.3 signal cpb_removal_delay followed by
// dpb_output_delay. The latter measures output time relative to
// decoding (Annex C.2), so PTS already supplies the clock anchor.
func hrdDelay(au AccessUnit) (int64, bool) {
	t := au.info.first.sps.timing
	if t.dpb == 0 || t.scale == 0 || !au.info.hasStateNAL {
		return 0, false
	}
	r := h26x.NewAVCC(au.AVCC)
	for nal := r.Next(); nal != nil; nal = r.Next() {
		switch nal[0] & 31 {
		case nalSlice, nalIDR:
			return 0, false
		case nalSEI:
			sei := h26x.NewSEI(nal[1:])
			for typ, payload, ok := sei.Next(); ok; typ, payload, ok = sei.Next() {
				if typ != 1 {
					continue
				}
				payload.Bits(t.cpb)
				delay := payload.Bits(t.dpb)
				if payload.Err() != nil {
					return 0, false
				}

				num := uint64(delay) * uint64(t.units)
				hi, lo := bits.Mul64(num, ClockRate)
				hiScale := uint64(t.scale)
				if hi >= hiScale {
					return 0, false
				}
				ticks, rem := bits.Div64(hi, lo, hiScale)
				if rem*2 >= hiScale && ticks < math.MaxUint64 {
					ticks++
				}
				return int64(ticks), ticks <= math.MaxInt64
			}
		}
	}
	return 0, false
}
