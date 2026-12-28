package h265

import (
	"bytes"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/pion/rtp"
)

type testStream struct {
	depay core.HandlerFunc
	seq   uint16
	out   []rtp.Packet
}

func newTestStream() *testStream {
	s := &testStream{seq: 65530} // covers the sequence number wrap
	codec := &core.Codec{FmtpLine: "sprop-vps=QAE=;sprop-sps=QgE=;sprop-pps=RAE="}
	s.depay = RTPDepay(codec, func(packet *rtp.Packet) {
		clone := *packet
		clone.Payload = bytes.Clone(packet.Payload)
		s.out = append(s.out, clone)
	})
	return s
}

func (s *testStream) send(ts uint32, marker bool, payload []byte) {
	s.seq++
	s.depay(&rtp.Packet{
		Header:  rtp.Header{Version: 2, SequenceNumber: s.seq, Timestamp: ts, Marker: marker},
		Payload: payload,
	})
}

// sendFU sends a NAL unit in three fragments.
func (s *testStream) sendFU(ts uint32, marker bool, nalu []byte) {
	typ := (nalu[0] >> 1) & 0x3F
	hdr := []byte{NALUTypeFU << 1, nalu[1]}
	s.send(ts, false, append(append(hdr, 0x80|typ), nalu[2:4]...))
	s.send(ts, false, append(append(hdr, typ), nalu[4:6]...))
	s.send(ts, marker, append(append(hdr, 0x40|typ), nalu[6:]...))
}

// slice builds a synthetic slice NAL unit.
func slice(typ byte, first bool, id byte) []byte {
	var flag byte
	if first {
		flag = 0x80
	}
	return []byte{typ << 1, 1, flag, id, id, id, id, id}
}

func (s *testStream) check(t *testing.T, want ...[]byte) {
	t.Helper()
	if len(s.out) != len(want) {
		t.Fatalf("got %d access units, want %d", len(s.out), len(want))
	}
	for i := range want {
		if !bytes.Equal(s.out[i].Payload, want[i]) {
			t.Errorf("access unit %d = %x, want %x", i, s.out[i].Payload, want[i])
		}
	}
}

// picture sends two slices, each with its own marker and timestamp.
func (s *testStream) picture(ts uint32, id byte) []byte {
	a, b := slice(NALUTypePFrame, true, id), slice(NALUTypePFrame, false, id+1)
	s.sendFU(ts, true, a)
	s.sendFU(ts+40, true, b)
	return h264.JoinNALU(a, b)
}

func TestSlicesWithOwnMarker(t *testing.T) {
	s := newTestStream()
	p1 := s.picture(1000, 1)
	p2 := s.picture(4000, 3)
	p3 := s.picture(7000, 5)
	s.picture(10000, 7)

	s.check(t, p1, p2, p3)

	for i, ts := range []uint32{1000, 4000, 7000} {
		got := s.out[i]
		if got.Timestamp != ts || !got.Marker || got.Version != h264.RTPPacketVersionAVC {
			t.Errorf("header = %+v, want timestamp %d", got.Header, ts)
		}
	}
}

func TestSlicesKeyframe(t *testing.T) {
	s := newTestStream()
	s.picture(1000, 1)

	vps := []byte{NALUTypeVPS << 1, 1, 0xA}
	sps := []byte{NALUTypeSPS << 1, 1, 0xB}
	pps := []byte{NALUTypePPS << 1, 1, 0xC}
	a, b := slice(NALUTypeIFrame, true, 3), slice(NALUTypeIFrame, false, 4)
	s.send(3900, false, vps)
	s.send(3910, false, sps)
	s.send(3920, false, pps)
	s.sendFU(4000, true, a)
	s.sendFU(4500, true, b) // the depacketizer prepends the SDP parameter sets here
	s.picture(7000, 5)
	s.picture(10000, 7)

	if len(s.out) != 3 {
		t.Fatalf("got %d access units, want 3", len(s.out))
	}
	s.out = s.out[1:2]
	s.check(t, h264.JoinNALU(vps, sps, pps, a, b))
	if s.out[0].Timestamp != 4000 || !IsKeyframe(s.out[0].Payload) {
		t.Errorf("timestamp = %d, want keyframe at 4000", s.out[0].Timestamp)
	}
}

// A viewer that starts with a keyframe gets both halves of it.
func TestSlicesStartWithKeyframe(t *testing.T) {
	s := newTestStream()
	a, b := slice(NALUTypeIFrame, true, 1), slice(NALUTypeIFrame, false, 2)
	s.sendFU(1000, true, a)
	s.sendFU(1040, true, b)
	p2 := s.picture(4000, 3)
	s.picture(7000, 5)

	ps := h264.JoinNALU([]byte{0x40, 1}, []byte{0x42, 1}, []byte{0x44, 1})
	s.check(t, append(ps, h264.JoinNALU(a, b)...), p2)
}

// A viewer that is connected between two slices does not get the second one.
func TestSlicesStartBetweenSlices(t *testing.T) {
	s := newTestStream()
	s.sendFU(1040, true, slice(NALUTypeIFrame, false, 2))
	p2 := s.picture(4000, 3)
	p3 := s.picture(7000, 5)
	s.picture(10000, 7)
	s.check(t, p2, p3)
}

// Slices as single NAL units, with SEI before and between them.
func TestSlicesSingleNALUAndSEI(t *testing.T) {
	s := newTestStream()
	s.picture(1000, 1)

	prefix := []byte{NALUTypePrefixSEI << 1, 1, 0xA}
	suffix := []byte{NALUTypeSuffixSEI << 1, 1, 0xB}
	a, b, c := slice(NALUTypePFrame, true, 3), slice(NALUTypePFrame, false, 4), slice(NALUTypePFrame, false, 5)
	s.send(4000, false, prefix)
	s.send(4000, true, a)
	s.send(4010, true, b)
	s.send(4020, false, c)
	s.send(4020, false, suffix)
	s.send(4020, true, slice(NALUTypePFrame, false, 6))
	s.picture(7000, 7)

	s.out = s.out[1:]
	s.check(t, h264.JoinNALU(prefix, a, b, c, suffix, slice(NALUTypePFrame, false, 6)))
}

func TestSlicesNormalCameraUnchanged(t *testing.T) {
	s := newTestStream()
	var want [][]byte
	for i := byte(0); i < 4; i++ {
		a := slice(NALUTypePFrame, true, i)
		s.sendFU(uint32(i)*3000, true, a)
		want = append(want, h264.JoinNALU(a))
		if i == 0 {
			s.check(t) // held back until the next picture begins
			continue
		}
		s.check(t, want...) // no delay
		if s.out[i].SequenceNumber != s.seq || s.out[i].Timestamp != uint32(i)*3000 {
			t.Errorf("header = %+v", s.out[i].Header)
		}
	}
}

// Several slices with a single marker, the first slice gets lost completely.
func TestSlicesLossIsNotDetection(t *testing.T) {
	s := newTestStream()
	a, b := slice(NALUTypePFrame, true, 1), slice(NALUTypePFrame, false, 2)
	for i := uint32(0); i < 2; i++ {
		s.send(i*1000, false, a)
		s.send(i*1000, true, b)
	}

	s.seq++ // lost
	s.send(4000, true, b)

	s.send(7000, false, a)
	s.send(7000, true, b)

	ab := h264.JoinNALU(a, b)
	s.check(t, ab, ab, h264.JoinNALU(b), ab)
}

func TestSlicesPacketLoss(t *testing.T) {
	s := newTestStream()
	s.picture(1000, 1)
	p2 := s.picture(4000, 3)

	// Lose the second slice: the incomplete picture is dropped.
	s.sendFU(7000, true, slice(NALUTypePFrame, true, 5))
	s.seq += 3
	s.picture(10000, 7) // complete, but followed by a gap: dropped, to be safe

	// Lose the start of the first slice: the second one is dropped too.
	s.seq++
	s.send(13000, true, []byte{NALUTypeFU << 1, 1, 0x40 | NALUTypePFrame, 9})
	s.sendFU(13040, true, slice(NALUTypePFrame, false, 10))

	p6 := s.picture(16000, 11)
	s.picture(19000, 13)

	s.out = s.out[1:]
	s.check(t, p2, p6)
}

// A camera which never sets the flag is left alone.
func TestSlicesWithoutFirstFlag(t *testing.T) {
	s := newTestStream()
	a := slice(NALUTypePFrame, false, 1)
	for i := uint32(0); i < 3; i++ {
		s.send(i*3000, true, a)
	}
	au := h264.JoinNALU(a)
	s.check(t, au, au, au)
}
