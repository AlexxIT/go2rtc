package mp4

import (
	"errors"
	"math"

	"github.com/AlexxIT/go2rtc/pkg/v2/h264"
	"github.com/AlexxIT/go2rtc/pkg/v2/stream"
)

// Mode selects how an MP4 sample entry carries decoder configuration.
type Mode uint8

const (
	// MSE uses avc1 and can replace the initialization segment at an IDR.
	MSE Mode = iota
	// Fixed uses avc1 with one initialization configuration.
	Fixed
	// InBand uses avc3 and allows in-band updates within the advertised format.
	// Incompatible changes start a new initialization segment at an IDR.
	InBand
)

var (
	ErrConfigurationChanged = errors.New("mp4: active AVC parameter sets are outside the fixed configuration")
	ErrDurationRequired     = errors.New("mp4: final sample duration is required")
	errFrame                = errors.New("mp4: expected a normalized H.264 frame")
	errTime                 = errors.New("mp4: sample timing exceeds the fragment timeline")
	errClosed               = errors.New("mp4: muxer has been flushed")
)

// Options configures one H.264 MP4 output.
type Options struct {
	Mode Mode
	// Config optionally seeds avc1 with more than the starting IDR's active
	// parameter sets, for example when all PPS IDs are known out of band.
	Config h264.AVCConfig
}

// Muxer is per consumer. Push accepts frames in decoding order from a shared
// subscription. Call Push and Flush serially. The muxer retains a bounded
// timing window and one pending sample until its duration can be determined.
type Muxer struct {
	mode                        Mode
	config                      h264.AVCConfig
	staged                      h264.AVCConfig
	clock                       stream.Clock
	dts                         h264.DTS
	seq                         uint32
	generation, clockGeneration uint64

	seen, started, initSent, waitIDR bool
	originSet, written, closed       bool
	origin, end                      int64
	pending                          h264.TimedAccessUnit
	err                              error
}

// NewMuxer creates a single-video-track output.
func NewMuxer(options Options) (*Muxer, error) {
	if options.Mode > InBand || (options.Mode == InBand && options.Config.Format().Profile != 0) {
		return nil, errors.New("mp4: invalid video output options")
	}
	return &Muxer{mode: options.Mode, config: options.Config}, nil
}

// Push may emit initialization and media segments. The caller can retain
// emitted segments. A timing, configuration or writer error terminates this
// muxer. On a clock generation change the muxer starts a new zero-based
// decode timeline. The receiver can use ClockGeneration to place that
// timeline (for example via MSE timestampOffset).
func (m *Muxer) Push(frame stream.Frame, emit func(Segment) error) error {
	if m.err != nil {
		return m.err
	}
	if m.closed {
		return errClosed
	}
	au, ok := frame.Metadata.(h264.AccessUnit)
	if !ok || !au.HasParameterSets || !au.HasTimestamp || len(au.AVCC) == 0 {
		m.err = errFrame
		return m.err
	}

	onTimed := func(a h264.TimedAccessUnit) error { return m.onTimed(a, emit) }
	if m.seen && (frame.Generation != m.generation || frame.ClockGeneration != m.clockGeneration) {
		if err := m.dts.Flush(onTimed); err != nil {
			m.err = err
			return err
		}
		// The next IDR cannot determine the preceding sample's duration.
		// Retain the gap instead of stretching that sample over lost media.
		if len(m.pending.AVCC) != 0 {
			if duration := m.pending.FixedFrameDuration(); duration != 0 {
				if err := m.writePending(duration, emit); err != nil {
					m.err = err
					return err
				}
			}
			m.pending = h264.TimedAccessUnit{}
		}
		m.dts, m.started = h264.DTS{}, false
		if frame.ClockGeneration != m.clockGeneration {
			m.clock, m.originSet, m.written = stream.Clock{}, false, false
			if m.mode != Fixed {
				m.initSent = false
			}
		}
	}
	m.seen = true
	m.generation, m.clockGeneration = frame.Generation, frame.ClockGeneration

	pts, err := m.clock.Unwrap(frame.Timestamp)
	if err != nil {
		m.err = err
		return err
	}
	if !m.started && au.RandomAccess != h264.IDR {
		return nil
	}
	m.started = true
	m.err = m.dts.Push(au, pts, onTimed)
	return m.err
}

// Flush finishes the timeline. Supply the last sample's duration in 90 kHz
// ticks, or zero to use an exact progressive fixed period from the SPS.
// ErrDurationRequired leaves the final sample pending so Flush can be retried
// with an explicit duration. Other errors terminate the muxer.
func (m *Muxer) Flush(finalDuration uint32, emit func(Segment) error) error {
	if m.err != nil || m.closed {
		return m.err
	}
	if m.err = m.dts.Flush(func(a h264.TimedAccessUnit) error { return m.onTimed(a, emit) }); m.err != nil {
		return m.err
	}
	if len(m.pending.AVCC) != 0 {
		if finalDuration == 0 {
			finalDuration = m.pending.FixedFrameDuration()
			if finalDuration == 0 {
				return ErrDurationRequired
			}
		}
		m.err = m.writePending(finalDuration, emit)
		m.pending = h264.TimedAccessUnit{}
	}
	m.closed = true
	return m.err
}

func (m *Muxer) onTimed(a h264.TimedAccessUnit, emit func(Segment) error) error {
	if len(m.pending.AVCC) != 0 {
		duration := uint64(a.DTS) - uint64(m.pending.DTS)
		if a.DTS <= m.pending.DTS || duration > math.MaxUint32 {
			return errTime
		}
		if err := m.writePending(uint32(duration), emit); err != nil {
			return err
		}
		m.pending = h264.TimedAccessUnit{}
	}
	if !m.originSet {
		m.origin, m.originSet = a.DTS, true
	}
	ready, err := m.configure(a.AccessUnit, emit)
	if err != nil || !ready {
		return err
	}
	m.pending = a
	return nil
}

// ISO/IEC 14496-15:2024 §§5.4.4–5.4.5. avc1 needs the active versions
// out of band before a sample uses them. avc3 can receive new versions
// in the sample stream while the declared decoder format still applies.
func (m *Muxer) configure(au h264.AccessUnit, emit func(Segment) error) (bool, error) {
	idr := au.RandomAccess == h264.IDR
	f, _ := au.Format()
	available := m.config.Contains(au)
	if m.mode == InBand {
		available = formatCovers(m.config.Format(), f)
	}
	if m.mode == Fixed && m.config.Format().Profile != 0 && !available {
		return false, ErrConfigurationChanged
	}
	if m.initSent && available && !m.waitIDR {
		return true, nil
	}

	if !idr {
		m.waitIDR = true
		if m.mode == MSE {
			m.staged, _ = addConfiguration(m.staged, m.config, au)
		}
		return false, nil
	}

	staged, waitIDR := m.staged, m.waitIDR
	m.staged, m.waitIDR = h264.AVCConfig{}, false
	if !available || (waitIDR && m.mode == MSE) {
		config, err := addConfiguration(staged, m.config, au)
		if err != nil {
			return false, err
		}
		if m.initSent && config.Equal(m.config) {
			return true, nil
		}
		m.config = config
	} else if m.initSent {
		return true, nil
	}

	config, entry := m.config, "avc1"
	if m.mode == InBand {
		config, entry = config.InBand(), "avc3"
	}
	record, err := config.MarshalBinary()
	if err != nil {
		return false, err
	}
	m.initSent = true
	return true, emit(Segment{
		Header: initialization(entry, "avcC", record, config.Format(), h264.ClockRate), Init: true,
		Generation: m.generation, ClockGeneration: m.clockGeneration,
	})
}

func addConfiguration(staged, current h264.AVCConfig, au h264.AccessUnit) (h264.AVCConfig, error) {
	f, _ := au.Format()
	if sameLayout(staged.Format(), f) {
		if c, err := staged.With(au); err == nil {
			return c, nil
		}
	}
	if sameLayout(current.Format(), f) {
		if c, err := current.With(au); err == nil {
			return c, nil
		}
	}
	return h264.NewAVCConfig(au)
}

func formatCovers(record, picture h264.AVCFormat) bool {
	return record.Level >= picture.Level && record.Compatibility&^picture.Compatibility == 0 &&
		sameLayout(record, picture)
}

func sameLayout(a, b h264.AVCFormat) bool {
	a.Level, a.Compatibility, b.Level, b.Compatibility = 0, 0, 0, 0
	return a == b
}

func (m *Muxer) writePending(duration uint32, emit func(Segment) error) error {
	a := m.pending
	if a.DTS < m.origin || (m.written && a.DTS < m.end) || a.DTS > math.MaxInt64-int64(duration) {
		return errTime
	}
	offset := uint64(a.PTS) - uint64(a.DTS)
	if (a.PTS >= a.DTS && offset > math.MaxInt32) ||
		(a.PTS < a.DTS && uint64(a.DTS)-uint64(a.PTS) > 1<<31) {
		return errTime
	}
	sample := prepareSample(a.AVCC, m.mode == InBand)
	if sample.size == 0 {
		return errFrame
	}

	// ISO/IEC 14496-12 sample flags describe dependencies in both
	// directions. A non-reference picture can still carry needed in-band
	// decoder state, so mark it disposable only when the whole AU is safe.
	flags := uint32(1<<24 | 1<<16) // depends_on=1, non_sync=1
	if a.RandomAccess == h264.IDR {
		flags = 2 << 24
	}
	switch {
	case !a.NonReference():
		flags |= 1 << 22
	case a.Discardable:
		flags |= 2 << 22
	}

	m.seq++
	m.end, m.written = a.DTS+int64(duration), true
	return emit(Segment{
		Header:     fragment(m.seq, duration, sample.size, flags, uint64(a.DTS)-uint64(m.origin), int32(offset)),
		Generation: m.generation, ClockGeneration: m.clockGeneration, sample: sample,
	})
}
