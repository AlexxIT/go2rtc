package h264

import "github.com/pion/rtp"

// RTPStream produces normalized H.264 access units from one RTP source.
// Create one with RTPDepay and use it from a single goroutine.
type RTPStream struct {
	// IgnoreMarker waits for timestamp or bitstream boundaries. Use it for
	// senders that mark individual slices prematurely.
	IgnoreMarker bool

	depay      Depayloader
	assembler  Assembler
	normalizer Normalizer
	emit       func(AccessUnit)
	err        error
}

// RTPDepay connects the depayloader, assembler, and normalizer to emit.
// A supplied parser can be seeded with out-of-band parameter sets. A nil
// parser creates a private cache. Emitted AVCC is owned and read-only. Let
// emit return before calling the stream again.
func RTPDepay(parser *Parser, emit func(AccessUnit)) *RTPStream {
	if parser == nil {
		parser = &Parser{}
	}
	return &RTPStream{
		assembler:  Assembler{parser: parser},
		normalizer: Normalizer{parser: parser},
		emit:       emit,
	}
}

// Push consumes an RTP packet and returns the first packet or bitstream
// error encountered. An error can accompany pictures already delivered to
// emit. Sequence gaps and ambiguous pictures are handled in stream state.
// The caller can reuse packet after Push returns and continue after errors.
func (s *RTPStream) Push(packet *rtp.Packet) error {
	s.err = nil
	s.assembler.IgnoreMarker = s.IgnoreMarker
	if err := s.depay.Push(packet, s.pushNAL); s.err == nil {
		s.err = err
	}
	return s.err
}

// Flush discards an unfinished fragment and emits any pending complete
// picture. It resets RTP and framing state while retaining cached and
// delivered parameter sets for the same output. It returns any error
// encountered while processing the pending picture.
func (s *RTPStream) Flush() error {
	s.err = nil
	s.depay.Flush(s.pushNAL)
	s.assembler.Flush(s.emitPicture)
	return s.err
}

// Reset discards pending data and starts synchronization and parameter-set
// delivery afresh. Cached parameter sets survive so they can be sent to a
// fresh decoder. Create a new stream to switch sources.
func (s *RTPStream) Reset() {
	s.reset()
	s.assembler.reportDrop()
}

func (s *RTPStream) reset() {
	s.err = nil
	s.depay.Reset()
	s.assembler.Reset()
	s.normalizer.Reset()
}

func (s *RTPStream) pushNAL(nal []byte, boundary Boundary) {
	if err := s.assembler.Push(nal, boundary, s.emitPicture); s.err == nil {
		s.err = err
	}
}

func (s *RTPStream) emitPicture(au AccessUnit) {
	out, err := s.normalizer.Normalize(au)
	if err != nil {
		if s.err == nil {
			s.err = err
		}
		s.assembler.reportDrop()
		return
	}
	s.emit(out)
}
