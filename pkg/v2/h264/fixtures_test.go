package h264

import (
	"encoding/binary"
	"math/bits"
	"testing"

	bitstream "github.com/AlexxIT/go2rtc/pkg/bits"
	"github.com/AlexxIT/go2rtc/pkg/v2/h26x"
)

type testBits struct{ *bitstream.Writer }

func newTestBits() testBits { return testBits{bitstream.NewWriter(nil)} }

func (w testBits) ue(value uint32) {
	width := byte(bits.Len32(value + 1))
	w.WriteBits(0, width-1)
	w.WriteBits(value+1, width)
}

func (w testBits) se(value int32) {
	if value <= 0 {
		w.ue(uint32(-2 * value))
	} else {
		w.ue(uint32(2*value - 1))
	}
}

func (w testBits) nal(header byte) []byte {
	w.WriteBit(1)
	nal := []byte{header}
	var zeros int
	for _, b := range w.Bytes() {
		if zeros == 2 && b < 4 {
			nal = append(nal, 3)
			zeros = 0
		}
		nal = append(nal, b)
		if b == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return nal
}

type streamConfig struct {
	spsID, ppsID       uint32
	frameBits, pocType byte
	pocBits            byte
	fields, bottomPOC  bool
}

var baseline = streamConfig{frameBits: 4, pocBits: 4}

func (c streamConfig) sps() []byte {
	w := newTestBits()
	w.WriteBits(66, 8)
	w.WriteBits(0, 8)
	w.WriteBits(30, 8)
	w.ue(c.spsID)
	w.ue(uint32(c.frameBits - 4))
	w.ue(uint32(c.pocType))
	switch c.pocType {
	case 0:
		w.ue(uint32(c.pocBits - 4))
	case 1:
		w.WriteBit(0) // delta_pic_order_always_zero_flag
		w.se(0)
		w.se(0)
		w.ue(0)
	}
	w.ue(1) // max_num_ref_frames
	w.WriteBit(0)
	w.ue(15) // picture width
	w.ue(15) // picture height
	w.WriteBool(!c.fields)
	if c.fields {
		w.WriteBit(0)
	}
	w.WriteBit(1)
	w.WriteBit(0) // cropping
	w.WriteBit(0) // VUI
	return w.nal(0x67)
}

func (c streamConfig) pps() []byte {
	return c.ppsWithGroups(0)
}

func (c streamConfig) ppsWithGroups(groups uint32) []byte {
	w := newTestBits()
	w.ue(c.ppsID)
	w.ue(c.spsID)
	w.WriteBit(0)
	w.WriteBool(c.bottomPOC)
	w.ue(groups)
	if groups != 0 {
		w.ue(1) // Dispersed mapping.
	}
	w.ue(0)
	w.ue(0)
	w.WriteBits(0, 3)
	w.se(0)
	w.se(0)
	w.se(0)
	w.WriteBits(0, 3)
	return w.nal(0x68)
}

type sliceFields struct {
	firstMB, sliceType, frame, poc, idrID uint32
	delta0, delta1                        int32
	ref                                   byte
	idr, field, bottom                    bool
}

func (c streamConfig) slice(f sliceFields) []byte {
	w := newTestBits()
	w.ue(f.firstMB)
	w.ue(f.sliceType)
	w.ue(c.ppsID)
	w.WriteBits(f.frame, c.frameBits)
	if c.fields {
		w.WriteBool(f.field)
		if f.field {
			w.WriteBool(f.bottom)
		}
	}
	header := f.ref<<5 | nalSlice
	if f.idr {
		header = f.ref<<5 | nalIDR
		w.ue(f.idrID)
	}
	switch c.pocType {
	case 0:
		w.WriteBits(f.poc, c.pocBits)
		if c.bottomPOC && !f.field {
			w.se(f.delta1)
		}
	case 1:
		w.se(f.delta0)
		if c.bottomPOC && !f.field {
			w.se(f.delta1)
		}
	}
	return w.nal(header)
}

func recoverySEI(count uint32) []byte {
	return recoverySEIWithFlags(count, true, false)
}

func recoverySEIWithFlags(count uint32, exact, broken bool) []byte {
	w := newTestBits()
	w.ue(count)
	w.WriteBool(exact)
	w.WriteBool(broken)
	w.WriteBits(0, 2) // changing_slice_group_idc
	payload := w.nal(0)[1:]
	nal := append([]byte{6, 6, byte(len(payload))}, payload...)
	return append(nal, 0x80)
}

func makeAVCC(nals ...[]byte) []byte {
	var avcc []byte
	for _, nal := range nals {
		avcc, _ = h26x.AppendAVCC(avcc, nal)
	}
	return avcc
}

func makeSTAP(nals ...[]byte) []byte {
	data := []byte{0x78}
	for _, nal := range nals {
		data = binary.BigEndian.AppendUint16(data, uint16(len(nal)))
		data = append(data, nal...)
	}
	return data
}

func seed(t testing.TB, p *Parser, c streamConfig) {
	t.Helper()
	for _, ps := range [][]byte{c.sps(), c.pps()} {
		if err := p.AddParameterSet(ps); err != nil {
			t.Fatal(err)
		}
	}
}
