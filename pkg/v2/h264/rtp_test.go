package h264

import (
	"bytes"
	"testing"

	"github.com/pion/rtp"
)

func packet(seq uint16, ts uint32, marker bool, payload []byte) *rtp.Packet {
	return &rtp.Packet{
		Header:  rtp.Header{Version: 2, SequenceNumber: seq, Timestamp: ts, Marker: marker},
		Payload: payload,
	}
}

func TestDepayloaderSingleSTAPAndLegacyAnnexB(t *testing.T) {
	sps, pps := baseline.sps(), baseline.pps()
	idr := baseline.slice(sliceFields{idr: true, sliceType: 2, ref: 3})
	annex := bytes.Clone(sps)
	annex = append(annex, 0, 0, 0, 1)
	annex = append(annex, pps...)
	annex = append(annex, 0, 0, 1)
	annex = append(annex, idr...)
	for _, tt := range []struct {
		name    string
		payload []byte
		nals    [][]byte
	}{
		{"single", idr, [][]byte{idr}},
		{"STAP-A", makeSTAP(sps, pps, idr), [][]byte{sps, pps, idr}},
		{"mixed Annex-B", annex, [][]byte{sps, pps, idr}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var d Depayloader
			i := 0
			err := d.Push(packet(3, 47, true, tt.payload), func(nal []byte, b Boundary) {
				if i >= len(tt.nals) || !bytes.Equal(nal, tt.nals[i]) || !b.HasTimestamp || b.Timestamp != 47 ||
					b.Marker != (i == len(tt.nals)-1) || b.Discontinuity != Continuous {
					t.Fatalf("unexpected event %x, %+v", nal, b)
				}
				i++
			})
			if err != nil || i != len(tt.nals) {
				t.Fatalf("received %d NALs: %v", i, err)
			}
		})
	}
}

func TestDepayloaderFU(t *testing.T) {
	start := []byte{0x7c, 0x85, 1}
	mid := []byte{0x7c, 0x05, 2}
	end := []byte{0x7c, 0x45, 3}
	for _, tt := range []struct {
		name       string
		input      []*rtp.Packet
		want       []byte
		wantDamage bool
		wantErrors int
	}{
		{"wrap and duplicate", []*rtp.Packet{packet(65534, 9, false, start), packet(65535, 9, false, mid), packet(65535, 9, true, mid), packet(0, 9, true, end)}, []byte{0x65, 1, 2, 3}, false, 0},
		{"empty fragment", []*rtp.Packet{packet(1, 9, true, start[:2]), packet(2, 9, true, end)}, []byte{0x65, 3}, false, 0},
		{"orphan", []*rtp.Packet{packet(1, 9, false, mid), packet(2, 9, true, end)}, nil, true, 2},
		{"gap", []*rtp.Packet{packet(1, 9, false, start), packet(3, 9, true, end)}, nil, true, 1},
		{"timestamp change", []*rtp.Packet{packet(1, 9, false, start), packet(2, 8, true, end)}, nil, true, 1},
		{"new start", []*rtp.Packet{packet(1, 9, false, start), packet(2, 10, false, start), packet(3, 10, true, end)}, []byte{0x65, 1, 3}, true, 0},
		{"different header", []*rtp.Packet{packet(1, 9, false, start), packet(2, 9, true, []byte{0x5c, 0x45, 3})}, nil, true, 1},
		{"empty NAL", []*rtp.Packet{packet(1, 9, false, start[:2]), packet(2, 9, true, end[:2])}, nil, true, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var d Depayloader
			var got []byte
			var damage bool
			var errors int
			for _, pkt := range tt.input {
				err := d.Push(pkt, func(nal []byte, b Boundary) {
					damage = damage || b.Discontinuity == DamagedPicture
					if nal == nil {
						if b.Marker {
							t.Fatal("an incomplete fragment forwarded a marker")
						}
						return
					}
					if got != nil || !b.Marker || b.Timestamp != pkt.Timestamp {
						t.Fatalf("unexpected NAL %x, %+v", nal, b)
					}
					got = bytes.Clone(nal)
				})
				if err != nil {
					errors++
				}
			}
			if !bytes.Equal(got, tt.want) || damage != tt.wantDamage || errors != tt.wantErrors {
				t.Fatalf("received NAL %x, damage %v, errors %d", got, damage, errors)
			}
		})
	}
}

func TestDepayloaderRejectsMalformedPackets(t *testing.T) {
	for _, payload := range [][]byte{
		nil, {0}, {0x81, 1}, {25, 1}, {28}, {28, 0xc1, 1}, {28, 0x98, 1},
		{24}, {24, 0, 0}, {24, 0, 1, 6, 0}, {24, 0, 1, 28}, {24, 0, 2, 5}, {24, 0, 1, 0x86},
		{0x67, 0, 0, 1, 0x78}, make([]byte, maxNALSize+1),
	} {
		var d Depayloader
		damaged := false
		err := d.Push(packet(0, 0, true, payload), func(nal []byte, b Boundary) {
			if nal != nil {
				t.Fatalf("emitted NAL from malformed payload of size %d", len(payload))
			}
			damaged = damaged || b.Discontinuity == DamagedPicture
		})
		if err == nil || !damaged {
			t.Fatalf("ignored malformed packet of size %d", len(payload))
		}
	}
}

func TestDepayloaderGapSignalsAggregationOnce(t *testing.T) {
	var d Depayloader
	if err := d.Push(packet(10, 1, true, baseline.pps()), func([]byte, Boundary) {}); err != nil {
		t.Fatal(err)
	}
	var intervals []Boundary
	var sizes []int
	if err := d.Push(packet(12, 2, true, makeSTAP(baseline.sps(), baseline.pps())), func(nal []byte, b Boundary) {
		intervals = append(intervals, b)
		sizes = append(sizes, len(nal))
	}); err != nil {
		t.Fatal(err)
	}
	if len(intervals) != 3 || intervals[0] != (Boundary{Timestamp: 1, HasTimestamp: true, Discontinuity: DamagedPicture}) ||
		intervals[1] != (Boundary{Timestamp: 2, HasTimestamp: true, Discontinuity: PossibleMissingStart}) ||
		intervals[2] != (Boundary{Timestamp: 2, HasTimestamp: true, Marker: true}) ||
		sizes[0] != 0 || sizes[1] == 0 || sizes[2] == 0 {
		t.Fatalf("loss events %+v, NAL sizes %v", intervals, sizes)
	}
}

func TestRTPToNormalizedAVCC(t *testing.T) {
	p := &Parser{}
	a, n := NewAssembler(p), NewNormalizer(p)
	var d Depayloader
	var got []AccessUnit
	emit := func(au AccessUnit) {
		out, err := n.Normalize(au)
		if err != nil {
			t.Fatal(err)
		}
		out.AVCC = bytes.Clone(out.AVCC)
		got = append(got, out)
	}
	onNAL := func(nal []byte, b Boundary) {
		if err := a.Push(nal, b, emit); err != nil {
			t.Fatal(err)
		}
	}
	sps, pps, sei := baseline.sps(), baseline.pps(), recoverySEI(0)
	idr := baseline.slice(sliceFields{idr: true, sliceType: 2, ref: 3})
	idr2 := baseline.slice(sliceFields{idr: true, sliceType: 2, ref: 3, firstMB: 5})
	p1 := baseline.slice(sliceFields{ref: 2, frame: 1})
	p2 := baseline.slice(sliceFields{ref: 2, frame: 2})
	for i, pkt := range []*rtp.Packet{
		packet(65532, 97, true, sps),
		packet(65533, 98, true, pps),
		packet(65534, 99, true, sei),
		packet(65535, 100, false, idr),
		packet(0, 100, false, append([]byte{0x7c, 0x85}, idr2[1:2]...)),
		packet(1, 100, true, append([]byte{0x7c, 0x45}, idr2[2:]...)),
		packet(2, 101, false, p1), // Timestamp of the next packet closes it.
		packet(3, 102, true, makeSTAP([]byte{9, 0x10}, sei, p2)),
	} {
		if err := d.Push(pkt, onNAL); err != nil {
			t.Fatal(err)
		}
		if i < 5 && len(got) != 0 {
			t.Fatal("emitted on a prefix marker or unfinished picture")
		}
		if i == 5 && len(got) != 1 {
			t.Fatal("failed to emit immediately after the final fragment")
		}
	}
	d.Flush(onNAL)
	a.Flush(emit)
	want := [][]byte{makeAVCC(sps, pps, sei, idr, idr2), makeAVCC(p1), makeAVCC(sps, pps, sei, p2)}
	if len(got) != len(want) {
		t.Fatalf("received %d AUs", len(got))
	}
	for i, out := range got {
		if !out.HasTimestamp || out.Timestamp != uint32(100+i) || !bytes.Equal(out.AVCC, want[i]) {
			t.Fatalf("picture %d: got %x at %d, want %x at %d", i, out.AVCC, out.Timestamp, want[i], 100+i)
		}
	}
	if got[0].RandomAccess != IDR || got[1].RandomAccess != NoRandomAccess || got[2].RandomAccess != ImmediateRecoveryPoint ||
		!got[0].HasParameterSets || !got[1].HasParameterSets || !got[2].HasParameterSets {
		t.Fatal("incorrect access point classification")
	}
}

func TestRTPDamageAndRecovery(t *testing.T) {
	p := &Parser{}
	seed(t, p, baseline)
	a := NewAssembler(p)
	var d Depayloader
	var timestamps []uint32
	emit := func(au AccessUnit) { timestamps = append(timestamps, au.Timestamp) }
	onNAL := func(nal []byte, b Boundary) {
		if err := a.Push(nal, b, emit); err != nil {
			t.Fatal(err)
		}
	}
	one := baseline.slice(sliceFields{ref: 2, frame: 1})
	two := baseline.slice(sliceFields{ref: 2, frame: 1, firstMB: 5})
	start := append([]byte{0x5c, 0x81}, one[1:2]...)
	end := append([]byte{0x5c, 0x41}, one[2:]...)
	for _, pkt := range []*rtp.Packet{
		packet(10, 100, false, one),
		packet(11, 100, false, start),
		packet(13, 100, true, end),  // Missing a fragment.
		packet(12, 100, false, end), // Late, so cannot restore the first picture.
		packet(14, 101, true, one),
		packet(16, 102, true, two), // Gap across timestamps and a missing leading slice.
		packet(17, 103, true, one),
		packet(18, 104, false, one),
		packet(19, 104, false, start), // Missing the final fragment at EOF.
	} {
		err := d.Push(pkt, onNAL)
		if (err != nil) != (pkt.SequenceNumber == 13) {
			t.Fatalf("sequence %d: unexpected error %v", pkt.SequenceNumber, err)
		}
	}
	d.Flush(onNAL)
	a.Flush(emit)
	if len(timestamps) != 2 || timestamps[0] != 101 || timestamps[1] != 103 {
		t.Fatalf("emitted timestamps %v", timestamps)
	}

	d.Reset()
	if err := d.Push(packet(2, 200, true, one), onNAL); err != nil || len(timestamps) != 3 || timestamps[2] != 200 {
		t.Fatalf("reset did not restart stream state: %v, %v", timestamps, err)
	}
}

func TestBufferLimits(t *testing.T) {
	var d Depayloader
	fragment := make([]byte, maxNALSize)
	fragment[0], fragment[1] = 0x7c, 0x85
	emitNAL := func(nal []byte, _ Boundary) {
		if nal != nil {
			t.Fatal("oversized fragmented NAL was delivered")
		}
	}
	if err := d.Push(packet(1, 0, false, fragment), emitNAL); err != nil {
		t.Fatal(err)
	}
	if err := d.Push(packet(2, 0, true, []byte{0x7c, 0x45, 1, 2}), emitNAL); err == nil || len(d.fragment) != 0 {
		t.Fatal("oversized FU was not rejected")
	}

	a := NewAssembler(nil)
	seed(t, a.parser, baseline)
	large := make([]byte, maxNALSize)
	copy(large, baseline.slice(sliceFields{ref: 2}))
	emitAU := func(AccessUnit) { t.Fatal("oversized AU was delivered") }
	if err := a.Push(large, Boundary{}, emitAU); err != nil {
		t.Fatal(err)
	}
	if err := a.Push(large, Boundary{}, emitAU); err != errAUSize || len(a.buf) != 0 {
		t.Fatalf("oversized AU was not rejected: %v", err)
	}
	a.Flush(emitAU)
}

func BenchmarkRTPToNormalizedAVCC(b *testing.B) {
	for _, tt := range []struct {
		name string
		idr  bool
	}{
		{"Inter", false}, {"IDRInsertSets", true},
	} {
		b.Run(tt.name, func(b *testing.B) {
			p := &Parser{}
			seed(b, p, baseline)
			a, n := NewAssembler(p), NewNormalizer(p)
			var d Depayloader
			var out AccessUnit
			emit := func(au AccessUnit) {
				var err error
				out, err = n.Normalize(au)
				if err != nil {
					b.Fatal(err)
				}
			}
			onNAL := func(nal []byte, boundary Boundary) {
				if err := a.Push(nal, boundary, emit); err != nil {
					b.Fatal(err)
				}
			}
			payload := make([]byte, 1200)
			copy(payload, baseline.slice(sliceFields{ref: 3, idr: tt.idr, sliceType: 2}))
			pkt := packet(0, 0, true, payload)
			b.SetBytes(int64(len(payload)))
			b.ReportAllocs()
			for b.Loop() {
				if err := d.Push(pkt, onNAL); err != nil || len(out.AVCC) == 0 {
					b.Fatalf("no normalized AU: %v", err)
				}
				pkt.SequenceNumber++
				pkt.Timestamp += 3000
			}
		})
	}
}

func BenchmarkDepayloaderFUA(b *testing.B) {
	start, middle, end := make([]byte, 1200), make([]byte, 1200), make([]byte, 1200)
	start[0], start[1] = 0x7c, 0x85
	middle[0], middle[1] = 0x7c, 0x05
	end[0], end[1] = 0x7c, 0x45
	pkts := [3]*rtp.Packet{packet(0, 0, false, start), packet(0, 0, false, middle), packet(0, 0, true, end)}
	var d Depayloader
	var size int
	emit := func(nal []byte, _ Boundary) { size = len(nal) }
	b.SetBytes(3595)
	b.ReportAllocs()
	var seq uint16
	for b.Loop() {
		for _, pkt := range pkts {
			pkt.SequenceNumber = seq
			seq++
			if err := d.Push(pkt, emit); err != nil {
				b.Fatal(err)
			}
		}
		if size != 3595 {
			b.Fatalf("got %d bytes", size)
		}
	}
}
