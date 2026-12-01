package h264

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/v2/h26x"
)

func TestAnnexBStream(t *testing.T) {
	// Six libx264 High Profile pictures, with two slices per picture, a
	// keyframe interval of three, B-frames, and no AUDs.
	const stream = "AAAAAWdkAAqs2UlsBEAAAAMAQAAABQPEiWWAAAAAAWjr48siwAAAAWWIhAA///7mdfgU2PIeksQGIKnCsVfB" +
		"AAABZWIhAA///uZ1+BTY8h6SxAYgqcKxV8EAAAABQZoibEN//rgAAAFBZoibEN/+uAAAAAEBnkF5Df+KgQAAAQFnkF5Df4qB" +
		"AAAAAWdkAAqs2UlsBEAAAAMAQAAABQPEiWWAAAAAAWjr48siwAAAAWWIggAEf/7n4/wKbXzEcTp2GPr31td8AAABZWIggAEf/u" +
		"fj/AptfMRxOnYY+vfW13wAAAABQZoibEN//rkAAAFBZoibEN/+uQAAAAEBnkF5Df+KgQAAAQFnkF5Df4qB"
	data, err := base64.StdEncoding.DecodeString(stream)
	if err != nil {
		t.Fatal(err)
	}
	p := &Parser{}
	a, n := NewAssembler(p), NewNormalizer(p)
	var count int
	emit := func(au AccessUnit) {
		out, err := n.Normalize(au)
		if err != nil {
			t.Fatal(err)
		}
		r := h26x.NewAVCC(out.AVCC)
		var slices int
		for nal := r.Next(); nal != nil; nal = r.Next() {
			if typ := nal[0] & 31; typ == nalSlice || typ == nalIDR {
				slices++
			}
		}
		if idr := count%3 == 0; slices != 2 || !out.HasParameterSets ||
			(out.RandomAccess == IDR) != idr || !bytes.Equal(out.AVCC, au.AVCC) || r.Err() != nil {
			t.Fatalf("picture %d: got %d slices, random access %v, sets %v", count, slices, out.RandomAccess, out.HasParameterSets)
		}
		count++
	}
	r := h26x.NewAnnexB(data)
	for nal := r.Next(); nal != nil; nal = r.Next() {
		if err := a.Push(nal, Boundary{}, emit); err != nil {
			t.Fatal(err)
		}
	}
	if r.Err() != nil {
		t.Fatal(r.Err())
	}
	a.Flush(emit)
	if count != 6 {
		t.Fatalf("received %d pictures, want 6", count)
	}
}

func TestFirstVCLOfPicture(t *testing.T) {
	base := sliceFields{ref: 2, frame: 1, poc: 1}
	for _, tt := range []struct {
		name   string
		poc    byte
		fields bool
		mutate func(c *streamConfig, first, second *sliceFields)
	}{
		{"frame_num", 0, false, func(_ *streamConfig, _, b *sliceFields) { b.frame++ }},
		{"pic_parameter_set_id", 0, false, func(c *streamConfig, _, _ *sliceFields) { c.ppsID++ }},
		{"field_pic_flag", 0, true, func(_ *streamConfig, _, b *sliceFields) { b.field = true }},
		{"bottom_field_flag", 0, true, func(_ *streamConfig, a, b *sliceFields) { a.field, b.field, b.bottom = true, true, true }},
		{"nal_ref_idc zero", 0, false, func(_ *streamConfig, _, b *sliceFields) { b.ref = 0 }},
		{"pic_order_cnt_lsb", 0, false, func(_ *streamConfig, _, b *sliceFields) { b.poc++ }},
		{"delta_pic_order_cnt_bottom", 0, false, func(_ *streamConfig, _, b *sliceFields) { b.delta1++ }},
		{"delta_pic_order_cnt[0]", 1, false, func(_ *streamConfig, _, b *sliceFields) { b.delta0 = -1 }},
		{"delta_pic_order_cnt[1]", 1, false, func(_ *streamConfig, _, b *sliceFields) { b.delta1 = 1 }},
		{"IdrPicFlag", 0, false, func(_ *streamConfig, a, b *sliceFields) { a.frame, b.frame, b.idr, b.sliceType = 0, 0, true, 2 }},
		{"idr_pic_id", 0, false, func(_ *streamConfig, a, b *sliceFields) {
			a.frame, b.frame, a.idr, b.idr, a.sliceType, b.sliceType, b.idrID = 0, 0, true, true, 2, 2, 1
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := streamConfig{frameBits: 4, pocBits: 4, pocType: tt.poc, fields: tt.fields, bottomPOC: true}
			other, first, second := c, base, base
			tt.mutate(&other, &first, &second)
			second.firstMB = 4 // No dependency on a zero first_mb_in_slice.
			aNAL, bNAL := c.slice(first), other.slice(second)
			parser := &Parser{}
			seed(t, parser, c)
			if other != c {
				seed(t, parser, other)
			}
			a := NewAssembler(parser)
			var got [][]byte
			emit := func(au AccessUnit) { got = append(got, bytes.Clone(au.AVCC)) }
			for _, nal := range [][]byte{aNAL, bNAL} {
				if err := a.Push(nal, Boundary{}, emit); err != nil {
					t.Fatal(err)
				}
			}
			if len(got) != 1 || !bytes.Equal(got[0], makeAVCC(aNAL)) {
				t.Fatalf("expected first picture to close, got %x", got)
			}
			a.Flush(emit)
			if len(got) != 2 || !bytes.Equal(got[1], makeAVCC(bNAL)) {
				t.Fatalf("incorrect last picture: %x", got)
			}
		})
	}
}

func TestAssemblerWithoutParameterSets(t *testing.T) {
	first := baseline.slice(sliceFields{ref: 2, frame: 1})
	second := baseline.slice(sliceFields{ref: 2, frame: 2})
	more := baseline.slice(sliceFields{ref: 2, frame: 2, firstMB: 5})
	aud := []byte{9, 0x10}
	time1, time2 := Boundary{HasTimestamp: true, Timestamp: 1}, Boundary{HasTimestamp: true, Timestamp: 2}
	type input struct {
		nal []byte
		b   Boundary
	}
	for _, tt := range []struct {
		name         string
		in           []input
		want         [][]byte
		ignoreMarker bool
	}{
		{"untimed consecutive pictures", []input{{first, Boundary{}}, {second, Boundary{}}}, nil, false},
		{"untimed before timing appears", []input{{first, Boundary{}}, {second, time2}}, nil, false},
		{"ignored early marker", []input{{first, Boundary{Marker: true}}, {second, Boundary{}}}, nil, true},
		{"timestamp boundaries", []input{{first, time1}, {second, time2}, {more, time2}},
			[][]byte{makeAVCC(first), makeAVCC(second, more)}, true},
		{"trusted marker", []input{{second, Boundary{}}, {more, Boundary{Marker: true}}},
			[][]byte{makeAVCC(second, more)}, false},
		{"AUD boundaries", []input{{aud, Boundary{}}, {first, Boundary{}}, {aud, Boundary{}}, {second, Boundary{}}, {more, Boundary{}}},
			[][]byte{makeAVCC(aud, first), makeAVCC(aud, second, more)}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := &Parser{}
			if err := p.AddParameterSet(baseline.pps()); err != nil {
				t.Fatal(err)
			}
			a := NewAssembler(p)
			a.IgnoreMarker = tt.ignoreMarker
			var got [][]byte
			emit := func(au AccessUnit) { got = append(got, bytes.Clone(au.AVCC)) }
			for _, in := range tt.in {
				if err := a.Push(in.nal, in.b, emit); err != nil {
					t.Fatal(err)
				}
			}
			a.Flush(emit)
			if len(got) != len(tt.want) {
				t.Fatalf("got %x, want %x", got, tt.want)
			}
			for i, want := range tt.want {
				if !bytes.Equal(got[i], want) {
					t.Fatalf("picture %d got %x, want %x", i, got[i], want)
				}
			}
		})
	}
}

func TestAssemblerMarkerModesAndSuffix(t *testing.T) {
	a := NewAssembler(nil)
	seed(t, a.parser, baseline)
	a.IgnoreMarker = true
	first := baseline.slice(sliceFields{ref: 3})
	second := baseline.slice(sliceFields{ref: 1, firstMB: 5})
	filler, endSeq, end := []byte{12, 255, 0x80}, []byte{10, 0x80}, []byte{11, 0x80}
	// Both nonzero nal_ref_idc values belong to the same picture.
	var got [][]byte
	emit := func(au AccessUnit) { got = append(got, bytes.Clone(au.AVCC)) }
	marker := Boundary{Marker: true, HasTimestamp: true, Timestamp: 101}
	for _, nal := range [][]byte{first, second, filler, endSeq} {
		if err := a.Push(nal, marker, emit); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 0 {
		t.Fatal("premature marker flushed the AU")
	}
	if err := a.Push(end, Boundary{}, emit); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !bytes.Equal(got[0], makeAVCC(first, second, filler, endSeq, end)) {
		t.Fatalf("sequence terminator should close multi-slice AU: %x", got)
	}
	a.Flush(emit)
	a.IgnoreMarker = false
	if err := a.Push(first, marker, emit); err != nil || len(got) != 2 {
		t.Fatalf("valid VCL marker did not emit immediately: %v", err)
	}
}

func TestAssemblerAcquiresSyncAfterDiscardingUnframedPicture(t *testing.T) {
	p := &Parser{}
	a, n := NewAssembler(p), NewNormalizer(p)
	start := baseline.slice(sliceFields{ref: 2, frame: 1})
	tail := baseline.slice(sliceFields{ref: 2, frame: 2, firstMB: 5})
	next := baseline.slice(sliceFields{ref: 2, frame: 3})
	var got [][]byte
	emit := func(au AccessUnit) {
		out, err := n.Normalize(au)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, bytes.Clone(out.AVCC))
	}

	for _, nal := range [][]byte{start, baseline.sps(), baseline.pps(), tail, next} {
		if err := a.Push(nal, Boundary{}, emit); err != nil {
			t.Fatal(err)
		}
	}
	a.Flush(emit)
	if want := makeAVCC(baseline.sps(), baseline.pps(), next); len(got) != 1 || !bytes.Equal(got[0], want) {
		t.Fatalf("got %x, want only %x", got, want)
	}
}

func TestAssemblerKeepsParameterSetSnapshot(t *testing.T) {
	p := &Parser{}
	seed(t, p, baseline)
	a, n := NewAssembler(p), NewNormalizer(p)
	idr := baseline.slice(sliceFields{ref: 3, idr: true, sliceType: 2})
	picture := bytes.Clone(idr)
	var first *AccessUnit
	emit := func(au AccessUnit) {
		first = &au
	}
	if err := a.Push(picture, Boundary{}, emit); err != nil {
		t.Fatal(err)
	}
	clear(picture) // The assembler has copied the NAL.
	newer := baseline
	newer.frameBits, newer.bottomPOC = 6, true
	for _, nal := range [][]byte{newer.sps(), newer.pps()} {
		if err := a.Push(nal, Boundary{}, emit); err != nil {
			t.Fatal(err)
		}
	}
	if first == nil {
		t.Fatal("next AU's prefix did not close previous picture")
	}
	sps, pps := first.ParameterSets()
	if !bytes.Equal(sps, baseline.sps()) || !bytes.Equal(pps, baseline.pps()) {
		t.Fatal("published parameter-set snapshots changed")
	}
	out, err := n.Normalize(*first)
	if err != nil || !bytes.Equal(out.AVCC, makeAVCC(baseline.sps(), baseline.pps(), idr)) {
		t.Fatalf("normalization used a later parameter set: %x, %v", out.AVCC, err)
	}
	newIDR := newer.slice(sliceFields{ref: 3, idr: true, sliceType: 2})
	latest, err := n.Normalize(AccessUnit{AVCC: makeAVCC(newIDR)})
	if err != nil || !bytes.Equal(latest.AVCC, makeAVCC(newer.sps(), newer.pps(), newIDR)) {
		t.Fatalf("normalization rolled back the cache: %x, %v", latest.AVCC, err)
	}
}

func TestAssemblerResetAndFlush(t *testing.T) {
	a := NewAssembler(nil)
	seed(t, a.parser, baseline)
	p := baseline.slice(sliceFields{frame: 1, ref: 2})
	var got []AccessUnit
	emit := func(au AccessUnit) { got = append(got, au) }
	push := func(nal []byte, b Boundary) {
		t.Helper()
		if err := a.Push(nal, b, emit); err != nil {
			t.Fatal(err)
		}
	}
	push(p, Boundary{HasTimestamp: true, Timestamp: 3})
	a.Reset()
	a.Flush(emit)
	push(recoverySEI(0), Boundary{HasTimestamp: true, Timestamp: 4, Marker: true})
	a.Flush(emit)
	if len(got) != 0 {
		t.Fatal("emitted reset picture or unattached SEI")
	}
	push(p, Boundary{})
	push(nil, Boundary{Discontinuity: DamagedPicture})
	a.Flush(emit)
	if len(got) != 0 {
		t.Fatal("flushed damaged picture")
	}
	push(p, Boundary{})
	a.Flush(emit)
	if len(got) != 1 || got[0].HasTimestamp || got[0].info.first.sps == nil || got[0].info.recovery.present {
		t.Fatalf("incorrect flushed state: %+v", got)
	}
}
