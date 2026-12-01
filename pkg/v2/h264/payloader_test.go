package h264

import (
	"bytes"
	"slices"
	"testing"

	"github.com/pion/rtp"
)

func TestPayloaderPacketization(t *testing.T) {
	nal := []byte{0x65, 1, 2, 3, 4, 5, 6}
	other := []byte{0x21, 7}
	for _, tt := range []struct {
		name   string
		budget uint16
		nals   [][]byte
		want   [][]byte
	}{
		{"exact single", 7, [][]byte{nal}, [][]byte{nal}},
		{"exact STAP-A", 14, [][]byte{other, nal}, [][]byte{{0x78, 0, 2, 0x21, 7, 0, 7, 0x65, 1, 2, 3, 4, 5, 6}}},
		{"no room for STAP header", 13, [][]byte{other, nal}, [][]byte{other, nal}},
		{"exact fragments", 5, [][]byte{nal}, [][]byte{{0x7c, 0x85, 1, 2, 3}, {0x7c, 0x45, 4, 5, 6}}},
		{"fragment before another NAL", 6, [][]byte{nal, other}, [][]byte{{0x7c, 0x85, 1, 2, 3, 4}, {0x7c, 0x45, 5, 6}, other}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p, err := NewPayloader(tt.budget)
			if err != nil {
				t.Fatal(err)
			}
			index := 0
			err = p.Push(AccessUnit{AVCC: makeAVCC(tt.nals...)}, func(payload []byte, marker bool) {
				if index >= len(tt.want) || !bytes.Equal(payload, tt.want[index]) ||
					marker != (index == len(tt.want)-1) || len(payload) > int(tt.budget) {
					t.Fatalf("packet %d: %x, marker %v", index, payload, marker)
				}
				index++
			})
			if err != nil || index != len(tt.want) {
				t.Fatalf("got %d packets: %v", index, err)
			}
		})
	}
}

func TestRTPPaySessionAndValidation(t *testing.T) {
	if _, err := RTPPay(14, 96, 1); err == nil {
		t.Fatal("accepted a packet budget too small for FU-A")
	}
	if _, err := RTPPay(1200, 128, 1); err == nil {
		t.Fatal("accepted an invalid payload type")
	}
	a, _ := RTPPay(20, 96, 1)
	b, _ := RTPPay(20, 97, 2)
	a.nextSeq, b.nextSeq = 65535, 10
	nal := []byte{0x65, 1, 2, 3, 4, 5, 6, 7}

	reject := func(pkt rtp.Packet) { t.Fatalf("invalid AU emitted packet %v", pkt.SequenceNumber) }
	for _, data := range [][]byte{nil, makeAVCC([]byte{0x67, 1}), makeAVCC(nal, []byte{0x80}), append(makeAVCC(nal), 0)} {
		if err := a.Push(AccessUnit{AVCC: data, HasTimestamp: true}, reject); err == nil {
			t.Fatal("accepted invalid AVCC")
		}
	}
	if err := a.Push(AccessUnit{AVCC: makeAVCC(nal)}, reject); err != errTimestamp {
		t.Fatalf("missing timestamp: %v", err)
	}

	for i, ts := range []uint32{0xfffffffc, 5, 1} {
		au := AccessUnit{AVCC: makeAVCC(nal), Timestamp: ts, HasTimestamp: true}
		for j, p := range []*RTPPayloader{a, b} {
			err := p.Push(au, func(pkt rtp.Packet) {
				wantSeq := []uint16{65535, 10}[j] + uint16(i)
				if pkt.SequenceNumber != wantSeq || pkt.Timestamp != ts ||
					pkt.SSRC != uint32(j+1) || pkt.PayloadType != uint8(96+j) ||
					!pkt.Marker || pkt.Version != 2 || pkt.MarshalSize() != 20 ||
					&pkt.Payload[0] != &au.AVCC[4] {
					t.Fatalf("unexpected packet %+v", pkt)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestRTPPayFragmentsOversizedParameterSets(t *testing.T) {
	var got [][]byte
	var depay Depayloader
	pay, _ := RTPPay(25, 96, 1)
	sps := append([]byte{0x67}, bytes.Repeat([]byte{0x55}, 48)...)
	pps := append([]byte{0x68}, bytes.Repeat([]byte{0x55}, 30)...)
	idr := []byte{0x65, 0xaa}
	au := AccessUnit{AVCC: makeAVCC(sps, pps, idr), Timestamp: 5, HasTimestamp: true}
	if err := pay.Push(au, func(pkt rtp.Packet) {
		if pkt.MarshalSize() > 25 {
			t.Fatal("packet exceeded MTU")
		}
		if err := depay.Push(&pkt, func(nal []byte, _ Boundary) {
			if nal != nil {
				got = append(got, slices.Clone(nal))
			}
		}); err != nil {
			t.Fatal(err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(makeAVCC(got...), au.AVCC) {
		t.Fatal("packetization lost a parameter set")
	}
}

func FuzzRTPPayRoundTrip(f *testing.F) {
	f.Add([]byte{1, 2, 3}, uint16(40))
	f.Add(bytes.Repeat([]byte{0x55}, 4096), uint16(1))
	f.Fuzz(func(t *testing.T, data []byte, mtu uint16) {
		data = bytes.Clone(data[:min(len(data), 4096)])
		for i := range data {
			data[i] |= 4 // Keep test payload free of Annex-B delimiters.
		}
		au := AccessUnit{AVCC: makeAVCC([]byte{0x67, 0x42}, []byte{0x68, 0x55}, append([]byte{0x65}, data...)),
			Timestamp: 17, HasTimestamp: true}
		mtu = 15 + mtu%1486
		pay, _ := RTPPay(mtu, 96, 1)
		var depay Depayloader
		var got [][]byte
		markers := 0
		err := pay.Push(au, func(pkt rtp.Packet) {
			if markers != 0 || pkt.MarshalSize() > int(mtu) || pkt.Timestamp != au.Timestamp {
				t.Fatalf("incorrect RTP framing: %+v", pkt.Header)
			}
			if pkt.Marker {
				markers++
			}
			if err := depay.Push(&pkt, func(nal []byte, _ Boundary) {
				if nal != nil {
					got = append(got, bytes.Clone(nal))
				}
			}); err != nil {
				t.Fatal(err)
			}
		})
		if err != nil || markers != 1 || !bytes.Equal(makeAVCC(got...), au.AVCC) {
			t.Fatalf("round trip lost NALs or marker: %v", err)
		}
	})
}
