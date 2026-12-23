package h265

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/h264"
)

// Slices and parameter sets inside Aggregation Packets.
func TestSlicesAggregationPacket(t *testing.T) {
	s := newTestStream()
	s.picture(1000, 1)

	vps := []byte{NALUTypeVPS << 1, 1, 0xA}
	sps := []byte{NALUTypeSPS << 1, 1, 0xB}
	pps := []byte{NALUTypePPS << 1, 1, 0xC}
	a, b := slice(NALUTypeIFrame, true, 3), slice(NALUTypeIFrame, false, 4)
	s.send(4000, true, testAP(vps, sps, pps, a))
	s.send(4040, true, b)
	s.picture(7000, 5)

	s.out = s.out[2:]
	s.check(t, h264.JoinNALU(vps, sps, pps, a, b))
}
