package core

import (
	"encoding/binary"
	"slices"
)

// GOPCache enables caching of the latest group of pictures (GOP) in H264 and
// H265 receivers. A consumer that opts in with Sender.ReplayGOP starts from
// the most recent keyframe instead of waiting for the next one.
// Set it before producers start; it does not affect receivers that already exist.
var GOPCache bool

// GOPCacheMaxSize limits the payload bytes kept for one receiver. A GOP that
// grows bigger is dropped, and caching resumes at the next keyframe.
var GOPCacheMaxSize = 10 << 20

// gopCache holds the packets of the current GOP, starting with the keyframe
// and the parameter sets that arrived with the same timestamp before it.
// Packets are shared with other consumers and are never modified.
type gopCache struct {
	isKeyframe func(payload []byte) bool
	isParamSet func(payload []byte) bool

	rtp bool // RTP packets: an access unit can span many packets

	packets []*Packet
	size    int
	ts      uint32 // timestamp of the keyframe that starts the GOP
	valid   bool   // packets start with a keyframe

	// prev is the previous GOP while the new keyframe is still arriving.
	// A big keyframe (1 MB for 4K H265) can take a camera hundreds of
	// milliseconds to send; a viewer that joins meanwhile gets prev and the
	// partial keyframe, so it doesn't wait for the rest.
	prev []*Packet
}

func newGOPCache(codec *Codec) *gopCache {
	g := &gopCache{rtp: codec.IsRTP()}

	switch codec.Name {
	case CodecH264:
		if codec.IsRTP() {
			g.isKeyframe, g.isParamSet = isKeyframeH264RTP, isParamSetH264RTP
		} else {
			g.isKeyframe, g.isParamSet = isKeyframeH264AVCC, isParamSetH264AVCC
		}
	case CodecH265:
		if codec.IsRTP() {
			g.isKeyframe, g.isParamSet = isKeyframeH265RTP, isParamSetH265RTP
		} else {
			g.isKeyframe, g.isParamSet = isKeyframeH265AVCC, isParamSetH265AVCC
		}
	default:
		return nil
	}

	return g
}

func (g *gopCache) add(packet *Packet) {
	if g.prev != nil && packet.Timestamp != g.ts {
		g.prev = nil // the keyframe access unit is complete
	}

	if g.isKeyframe(packet.Payload) && !(g.valid && packet.Timestamp == g.ts) {
		// A new keyframe starts a new GOP. Keep the packets of the same
		// access unit that came before it (SPS, PPS, SEI) and parameter sets
		// sent just before it with another timestamp.
		i := len(g.packets)
		for i > 0 && (g.packets[i-1].Timestamp == packet.Timestamp || g.isParamSet(g.packets[i-1].Payload)) {
			i--
		}

		// Keep the old GOP until the keyframe is complete. Its backing array
		// is never appended to again: g.packets gets a new one below.
		g.prev = nil
		if g.valid && g.rtp && !packet.Marker && i > 0 {
			g.prev = g.packets[:i]
		}

		// A new slice, so the old GOP can be freed (snapshots hold their own).
		g.packets = slices.Clone(g.packets[i:])
		g.size = 0
		for _, p := range g.packets {
			g.size += len(p.Payload)
		}
		g.ts = packet.Timestamp
		g.valid = true
	} else if !g.valid && len(g.packets) > 0 {
		// Waiting for a keyframe: keep only the current access unit and the
		// parameter sets right before it.
		if last := g.packets[len(g.packets)-1]; last.Timestamp != packet.Timestamp && !g.isParamSet(last.Payload) {
			g.packets = nil
			g.size = 0
		}
	}

	g.packets = append(g.packets, packet)
	g.size += len(packet.Payload)

	if g.prev != nil && packet.Marker {
		g.prev = nil // the last packet of the keyframe access unit
	}

	if g.size > GOPCacheMaxSize {
		g.reset()
	}
}

func (g *gopCache) reset() {
	g.prev = nil
	g.packets = nil
	g.size = 0
	g.valid = false
}

// snapshot returns a copy, so later changes to the cache don't affect it.
func (g *gopCache) snapshot() []*Packet {
	if !g.valid {
		return nil
	}
	if g.prev != nil {
		// The new keyframe is incomplete: start from the previous one.
		return append(slices.Clip(slices.Clone(g.prev)), g.packets...)
	}
	return slices.Clone(g.packets)
}

const (
	h264IDR   = 5
	h264STAPA = 24
	h264FUA   = 28
	h265AP    = 48
	h265FU    = 49
)

// isKeyframeH264AVCC matches h264.IsKeyframe.
func isKeyframeH264AVCC(b []byte) bool {
	for len(b) > 4 {
		size := 4 + int(binary.BigEndian.Uint32(b))
		if size > len(b) {
			break
		}
		switch b[4] & 0x1F {
		case 1:
			return false
		case h264IDR:
			return true
		}
		b = b[size:]
	}
	return false
}

// isKeyframeH264RTP reports whether an RTP payload carries the start of an IDR
// slice: a single IDR NAL unit, a STAP-A with one or the first FU-A fragment.
func isKeyframeH264RTP(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	switch b[0] & 0x1F {
	case h264IDR:
		return true
	case h264STAPA:
		for b = b[1:]; len(b) > 2; {
			size := 2 + int(binary.BigEndian.Uint16(b))
			if size > len(b) {
				break
			}
			if b[2]&0x1F == h264IDR {
				return true
			}
			b = b[size:]
		}
	case h264FUA:
		return len(b) >= 2 && b[1]&0x80 != 0 && b[1]&0x1F == h264IDR
	}
	return false
}

func isParamSetH264(typ byte) bool {
	return typ == 7 || typ == 8 // SPS, PPS
}

// isParamSetH264RTP: an SPS or PPS, alone or first in a STAP-A.
func isParamSetH264RTP(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	if b[0]&0x1F == h264STAPA {
		return len(b) > 3 && isParamSetH264(b[3]&0x1F)
	}
	return isParamSetH264(b[0] & 0x1F)
}

func isParamSetH264AVCC(b []byte) bool {
	return len(b) > 4 && isParamSetH264(b[4]&0x1F)
}

func isParamSetH265(typ byte) bool {
	return typ >= 32 && typ <= 34 // VPS, SPS, PPS
}

func isParamSetH265RTP(b []byte) bool {
	if len(b) < 2 {
		return false
	}
	if typ := (b[0] >> 1) & 0x3F; typ != h265AP {
		return isParamSetH265(typ)
	}
	return len(b) > 4 && isParamSetH265((b[4]>>1)&0x3F)
}

func isParamSetH265AVCC(b []byte) bool {
	return len(b) > 4 && isParamSetH265((b[4]>>1)&0x3F)
}

// isH265IRAP matches the keyframe types of h265.IsKeyframe (IDR_W_RADL, IDR_N_LP, CRA).
func isH265IRAP(typ byte) bool {
	return typ >= 19 && typ <= 21
}

// isKeyframeH265AVCC matches h265.IsKeyframe.
func isKeyframeH265AVCC(b []byte) bool {
	for len(b) > 4 {
		size := 4 + int(binary.BigEndian.Uint32(b))
		if size > len(b) {
			break
		}
		typ := (b[4] >> 1) & 0x3F
		if typ == 1 {
			return false
		}
		if isH265IRAP(typ) {
			return true
		}
		b = b[size:]
	}
	return false
}

// isKeyframeH265RTP is the RFC 7798 version of isKeyframeH264RTP (without DONL).
func isKeyframeH265RTP(b []byte) bool {
	if len(b) < 2 {
		return false
	}
	switch typ := (b[0] >> 1) & 0x3F; typ {
	case h265AP:
		for b = b[2:]; len(b) > 2; {
			size := 2 + int(binary.BigEndian.Uint16(b))
			if size > len(b) {
				break
			}
			if isH265IRAP((b[2] >> 1) & 0x3F) {
				return true
			}
			b = b[size:]
		}
	case h265FU:
		return len(b) >= 3 && b[2]&0x80 != 0 && isH265IRAP(b[2]&0x3F)
	default:
		return isH265IRAP(typ)
	}
	return false
}
