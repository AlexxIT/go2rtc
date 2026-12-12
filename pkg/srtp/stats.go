package srtp

import (
	"encoding/binary"
	"time"
)

// Stats are counters for one SRTP session, for diagnostics only.
// Lost, fraction and jitter come from the remote's RTCP receiver reports about our stream.
type Stats struct {
	SentPackets int
	SentBytes   int
	FirstSend   time.Time     // when the first packet went out
	Pauses      int           // gaps between sent packets longer than PauseThreshold
	MaxGap      time.Duration // longest gap between sent packets

	RTCPPackets     int    // decrypted RTCP compounds received
	OtherBlocks     int    // report blocks about other SSRCs
	Reports         int    // report blocks about our SSRC
	ReportsWithLoss int    // of those, blocks with fraction lost > 0
	FractionMax     uint8  // worst fraction lost, in 1/256
	LostFirst       int32  // cumulative lost in the first block
	LostLast        int32  // cumulative lost in the latest block
	JitterMax       uint32 // in RTP timestamp units

	PLI, FIR, NACK, TMMBR, OtherFB int
}

const PauseThreshold = 300 * time.Millisecond

// Lost is the number of packets the remote reported lost during the session.
func (s Stats) Lost() int32 {
	return s.LostLast - s.LostFirst
}

func (s *Session) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

func (s *Session) countSent(n int) {
	now := time.Now()
	s.mu.Lock()
	if !s.lastSend.IsZero() {
		if gap := now.Sub(s.lastSend); gap > PauseThreshold {
			s.stats.Pauses++
			if gap > s.stats.MaxGap {
				s.stats.MaxGap = gap
			}
		}
	}
	if s.stats.FirstSend.IsZero() {
		s.stats.FirstSend = now
	}
	s.lastSend = now
	s.stats.SentPackets++
	s.stats.SentBytes += n
	s.mu.Unlock()
}

// countRTCP walks a decrypted compound RTCP packet and updates the counters.
// Malformed data stops the walk; it never panics.
func (s *Session) countRTCP(b []byte, localSSRC uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.stats.RTCPPackets++

	for len(b) >= 4 {
		if b[0]>>6 != 2 {
			return
		}
		count := int(b[0] & 0x1F)
		typ := b[1]
		size := (int(binary.BigEndian.Uint16(b[2:])) + 1) * 4
		if size > len(b) {
			return
		}
		pkt := b[:size]
		b = b[size:]

		switch typ {
		case 200, 201: // sender report, receiver report
			offset := 8
			if typ == 200 {
				offset = 28
			}
			for i := 0; i < count; i++ {
				block := pkt[offset+24*i:]
				if len(block) < 24 {
					break
				}
				if binary.BigEndian.Uint32(block) != localSSRC {
					s.stats.OtherBlocks++
					continue
				}
				fraction := block[4]
				lost := int32(binary.BigEndian.Uint32(block[4:])<<8) >> 8 // 24-bit signed
				jitter := binary.BigEndian.Uint32(block[12:])

				if s.stats.Reports == 0 {
					s.stats.LostFirst = lost
				}
				s.stats.Reports++
				s.stats.LostLast = lost
				if fraction > 0 {
					s.stats.ReportsWithLoss++
				}
				if fraction > s.stats.FractionMax {
					s.stats.FractionMax = fraction
				}
				if jitter > s.stats.JitterMax {
					s.stats.JitterMax = jitter
				}
			}
		case 205: // transport layer feedback
			switch count {
			case 1:
				s.stats.NACK++
			case 3:
				s.stats.TMMBR++
			default:
				s.stats.OtherFB++
			}
		case 206: // payload specific feedback
			switch count {
			case 1:
				s.stats.PLI++
			case 4:
				s.stats.FIR++
			default:
				s.stats.OtherFB++
			}
		}
	}
}
