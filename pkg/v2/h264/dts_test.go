package h264

import "testing"

func TestDTSRejectsReorderingBeyondBound(t *testing.T) {
	au := configPicture(t, NewNormalizer(nil), baseline)
	set := *au.info.first.sps
	set.timing.reorder = 0
	au.info.first.sps = &set

	var timing DTS
	var count int
	emit := func(TimedAccessUnit) error { count++; return nil }
	for _, pts := range []int64{0, 9000} {
		if err := timing.Push(au, pts, emit); err != nil {
			t.Fatal(err)
		}
	}
	if err := timing.Push(au, 3000, emit); err == nil || count != 2 {
		t.Fatal("out-of-window presentation time silently changed the decode schedule")
	}
}

func TestDTSBoundsUnknownReordering(t *testing.T) {
	au := configPicture(t, NewNormalizer(nil), baseline)
	var timing DTS
	var count int
	emit := func(p TimedAccessUnit) error {
		if p.DTS != int64(count*3600) || p.PTS != p.DTS {
			t.Fatalf("unexpected picture times: %d %d", p.PTS, p.DTS)
		}
		count++
		return nil
	}
	for i := range maxReorder + 1 {
		if err := timing.Push(au, int64(i*3600), emit); err != nil {
			t.Fatal(err)
		}
	}
	if count != 1 {
		t.Fatalf("bounded lookahead emitted %d pictures", count)
	}
	if err := timing.Flush(emit); err != nil || count != maxReorder+1 {
		t.Fatalf("drain emitted %d pictures: %v", count, err)
	}
}
