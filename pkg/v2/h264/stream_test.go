package h264

import (
	"bytes"
	"os"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/v2/h26x"
)

func TestRTPDepayErrorsResetAndFlush(t *testing.T) {
	p := &Parser{}
	seed(t, p, baseline)
	var got []AccessUnit
	stream := RTPDepay(p, func(au AccessUnit) {
		au.AVCC = bytes.Clone(au.AVCC)
		got = append(got, au)
	})
	vcl := baseline.slice(sliceFields{ref: 2})
	push := func(seq uint16, ts uint32, marker bool, nal []byte, wantErr error) {
		t.Helper()
		if err := stream.Push(packet(seq, ts, marker, nal)); err != wantErr {
			t.Fatalf("packet %d returned %v, want %v", seq, err, wantErr)
		}
	}

	stream.IgnoreMarker = true
	push(1, 100, true, vcl, nil)
	if len(got) != 0 {
		t.Fatal("ignored marker closed the picture")
	}
	push(2, 101, true, nil, errRTP) // Also closes the previous timestamp.
	push(3, 102, true, []byte{14, 0x80}, errUnsupported)
	push(4, 103, true, []byte{6, 6, 0, 0x80}, nil)
	push(5, 103, true, vcl, nil)
	if err := stream.Flush(); err != nil || len(got) != 2 {
		t.Fatalf("flush got %d pictures: %v", len(got), err)
	}
	if got[0].Timestamp != 100 || !bytes.Equal(got[0].AVCC, makeAVCC(baseline.sps(), baseline.pps(), vcl)) ||
		got[1].Timestamp != 103 || !bytes.Equal(got[1].AVCC, makeAVCC([]byte{6, 6, 0, 0x80}, vcl)) ||
		got[1].RandomAccess != NoRandomAccess {
		t.Fatalf("incorrect emitted pictures %+v", got)
	}

	_, fragments := fragmentedPicture()
	push(20, 104, false, vcl, nil)
	push(21, 104, false, fragments[0].Payload, nil)
	if err := stream.Flush(); err != nil || len(got) != 2 {
		t.Fatalf("flush delivered a damaged picture: %v", err)
	}

	push(8, 105, false, vcl, nil)
	stream.Reset()
	stream.IgnoreMarker = false
	push(0, 106, true, vcl, nil)
	if len(got) != 3 || got[2].Timestamp != 106 ||
		!bytes.Equal(got[2].AVCC, makeAVCC(baseline.sps(), baseline.pps(), vcl)) {
		t.Fatalf("reset lost parameter sets or emitted a stale picture: %+v", got)
	}
}

func TestRTPDepaySynchronizationAndDeliveryAfterLoss(t *testing.T) {
	p := &Parser{}
	seed(t, p, baseline)
	var got []AccessUnit
	stream := RTPDepay(p, func(au AccessUnit) {
		au.AVCC = bytes.Clone(au.AVCC)
		got = append(got, au)
	})
	push := func(seq uint16, ts uint32, marker bool, nal []byte) {
		t.Helper()
		if err := stream.Push(packet(seq, ts, marker, nal)); err != nil {
			t.Fatal(err)
		}
	}
	check := func(count int, ts uint32, nals ...[]byte) {
		t.Helper()
		if len(got) != count {
			t.Fatalf("received %d pictures, want %d", len(got), count)
		}
		if count != 0 {
			au := got[count-1]
			if au.Timestamp != ts || !bytes.Equal(au.AVCC, makeAVCC(nals...)) {
				t.Fatalf("got picture %x at %d, want %x at %d", au.AVCC, au.Timestamp, makeAVCC(nals...), ts)
			}
		}
	}

	tail := baseline.slice(sliceFields{ref: 2, firstMB: 5})
	inter := baseline.slice(sliceFields{ref: 2, frame: 1})
	interTail := baseline.slice(sliceFields{ref: 2, frame: 1, firstMB: 5})
	push(1, 100, true, tail)
	check(0, 0)
	push(2, 101, false, inter)
	push(3, 101, true, interTail)
	check(1, 101, baseline.sps(), baseline.pps(), inter, interTail)

	updated := baseline
	updated.frameBits, updated.bottomPOC = 6, true
	sps, pps := updated.sps(), updated.pps()
	newInter := updated.slice(sliceFields{ref: 2, frame: 2})
	newTail := updated.slice(sliceFields{ref: 2, frame: 2, firstMB: 5})
	push(4, 102, false, makeSTAP(sps, pps, newInter))
	push(6, 102, true, newTail) // Same-timestamp loss discards the AU with the updates.
	check(1, 101, baseline.sps(), baseline.pps(), inter, interTail)

	push(8, 103, true, newTail) // A gap across timestamps can also lose the first slice.
	check(1, 101, baseline.sps(), baseline.pps(), inter, interTail)
	push(9, 104, true, newInter)
	check(2, 104, sps, pps, newInter)
	push(10, 105, true, newInter)
	check(3, 105, newInter)

	if err := stream.Flush(); err != nil {
		t.Fatal(err)
	}
	push(1, 106, true, newTail)
	push(2, 107, true, newInter)
	check(4, 107, newInter) // The output still has the updated sets.
	stream.Reset()
	push(1, 108, true, newTail)
	push(2, 109, true, newInter)
	check(5, 109, sps, pps, newInter)
}

func TestRTPDepayDeliversFlushedStandaloneParameterSets(t *testing.T) {
	var got []byte
	stream := RTPDepay(nil, func(au AccessUnit) { got = bytes.Clone(au.AVCC) })
	sps, pps := baseline.sps(), baseline.pps()
	for i, nal := range [][]byte{sps, pps} {
		if err := stream.Push(packet(uint16(i), 100, true, nal)); err != nil {
			t.Fatal(err)
		}
	}
	if err := stream.Flush(); err != nil || got != nil {
		t.Fatalf("standalone sets produced an AU: %x, %v", got, err)
	}

	inter := baseline.slice(sliceFields{ref: 2})
	if err := stream.Push(packet(0, 101, true, inter)); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, makeAVCC(sps, pps, inter)) {
		t.Fatalf("non-IDR picture did not receive standalone sets: %x", got)
	}
}

func TestFFmpegIntraRefreshRTP(t *testing.T) {
	// ffmpeg -f lavfi -i color=blue:size=64x64:rate=10 -frames:v 10 -c:v libx264
	// -x264-params keyint=4:scenecut=0:intra-refresh=1:bframes=2:b-adapt=0:ref=1:slices=3:aud=1
	// -f h264 testdata/intra-refresh.h264
	data, err := os.ReadFile("testdata/intra-refresh.h264")
	if err != nil {
		t.Fatal(err)
	}
	// Pictures arrive in coding order. B-frames have earlier sampling
	// timestamps than their forward reference.
	displayOrder := []uint32{0, 3, 1, 2, 6, 4, 5, 9, 7, 8}
	for _, tt := range []struct {
		name string
		sets bool
	}{{"in-band sets", true}, {"missing sets", false}} {
		t.Run(tt.name, func(t *testing.T) {
			var pictures, bPictures, recoveryPoints int
			stream := RTPDepay(nil, func(au AccessUnit) {
				if pictures >= len(displayOrder) || !au.HasTimestamp ||
					au.Timestamp != 9000*displayOrder[pictures] || au.HasParameterSets != tt.sets {
					t.Fatalf("incorrect metadata for picture %d: %+v", pictures, au)
				}
				if (au.RandomAccess == IDR) != (pictures == 0) {
					t.Fatalf("unexpected IDR classification for picture %d", pictures)
				}
				if recovery, ok := au.RecoveryPoint(); ok {
					recoveryPoints++
					if au.RandomAccess != RecoveryPoint ||
						recovery != (RecoveryPointInfo{RecoveryFrameCount: 4, ExactMatch: true}) {
						t.Fatalf("unexpected recovery point %+v", recovery)
					}
				}
				var slices, bSlices int
				r := h26x.NewAVCC(au.AVCC)
				for nal := r.Next(); nal != nil; nal = r.Next() {
					switch nal[0] & 31 {
					case nalAUD:
						t.Fatal("AUD remained after normalization")
					case nalSlice, nalIDR:
						slices++
						h := h26x.NewRBSP(nal[1:])
						h.UE() // first_mb_in_slice
						if h.UE()%5 == 1 {
							bSlices++
						}
					}
				}
				if slices != 3 || (bSlices != 0 && bSlices != slices) || r.Err() != nil {
					t.Fatalf("picture %d has %d slices, of which %d are B-slices", pictures, slices, bSlices)
				}
				if bSlices != 0 {
					bPictures++
				}
				pictures++
			})
			i := -1
			var seq uint16
			r := h26x.NewAnnexB(data)
			for nal := r.Next(); nal != nil; nal = r.Next() {
				switch nal[0] & 31 {
				case nalAUD:
					i++
				case nalSPS, nalPPS:
					if !tt.sets {
						continue
					}
				}
				if i < 0 || i >= len(displayOrder) {
					t.Fatal("unexpected picture count in fixture")
				}
				if err := stream.Push(packet(seq, 9000*displayOrder[i], false, nal)); err != nil {
					t.Fatal(err)
				}
				seq++
			}
			if err := r.Err(); err != nil {
				t.Fatal(err)
			}
			if err := stream.Flush(); err != nil {
				t.Fatal(err)
			}
			if pictures != 10 || bPictures != 6 || recoveryPoints != 1 {
				t.Fatalf("got %d pictures, %d B-pictures, %d recovery points", pictures, bPictures, recoveryPoints)
			}
		})
	}
}

func TestRTPDepayUnchangedTransfersOneBuffer(t *testing.T) {
	p := &Parser{}
	seed(t, p, baseline)
	var size int
	stream := RTPDepay(p, func(au AccessUnit) { size = len(au.AVCC) })
	pkt := packet(0, 0, true, baseline.slice(sliceFields{ref: 2}))
	allocs := testing.AllocsPerRun(100, func() {
		if err := stream.Push(pkt); err != nil {
			t.Fatal(err)
		}
		pkt.SequenceNumber++
		pkt.Timestamp++
	})
	if size != 4+len(pkt.Payload) || allocs != 1 {
		t.Fatalf("output size %d, allocations per picture %v", size, allocs)
	}
}
