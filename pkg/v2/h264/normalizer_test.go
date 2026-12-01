package h264

import (
	"bytes"
	"encoding/base64"
	"slices"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/v2/h26x"
)

func TestNormalize(t *testing.T) {
	sps, pps := baseline.sps(), baseline.pps()
	idr := baseline.slice(sliceFields{idr: true, sliceType: 2, ref: 3})
	idr2 := baseline.slice(sliceFields{idr: true, sliceType: 2, ref: 3, firstMB: 5})
	p := baseline.slice(sliceFields{frame: 1, ref: 2})
	p2 := baseline.slice(sliceFields{frame: 1, ref: 2, firstMB: 5})
	p3 := baseline.slice(sliceFields{frame: 1, ref: 2, firstMB: 10})
	intra := baseline.slice(sliceFields{frame: 1, sliceType: 2, ref: 2})
	aud, filler, end := []byte{9, 0x10}, []byte{12, 255, 128}, []byte{10, 0x80}
	sei, immediate, delayed := []byte{6, 4, 2, 0xaa, 0xbb, 0x80}, recoverySEI(0), recoverySEI(4)

	for _, tt := range []struct {
		name    string
		in, out [][]byte
		access  RandomAccess
	}{
		{"IDR", [][]byte{idr}, [][]byte{sps, pps, idr}, IDR},
		{"multi-slice IDR", [][]byte{sei, idr, idr2}, [][]byte{sps, pps, sei, idr, idr2}, IDR},
		{"already configured", [][]byte{sps, pps, idr}, [][]byte{sps, pps, idr}, IDR},
		{"AUD and filler", [][]byte{aud, sps, pps, sei, idr, filler, end}, [][]byte{sps, pps, sei, idr, end}, IDR},
		{"missing PPS", [][]byte{sps, sei, idr}, [][]byte{sps, pps, sei, idr}, IDR},
		{"missing SPS", [][]byte{pps, sei, idr}, [][]byte{sps, pps, sei, idr}, IDR},
		{"multi-slice P", [][]byte{p, p2, p3}, [][]byte{p, p2, p3}, NoRandomAccess},
		{"SEI before P", [][]byte{sei, p}, [][]byte{sei, p}, NoRandomAccess},
		{"PPS before P", [][]byte{pps, p}, [][]byte{pps, p}, NoRandomAccess},
		{"sets before P", [][]byte{sps, pps, p}, [][]byte{sps, pps, p}, NoRandomAccess},
		{"non-IDR intra", [][]byte{intra}, [][]byte{intra}, NoRandomAccess},
		{"immediate", [][]byte{immediate, p}, [][]byte{sps, pps, immediate, p}, ImmediateRecoveryPoint},
		{"delayed", [][]byte{delayed, p}, [][]byte{delayed, p}, RecoveryPoint},
		{"IDR with recovery", [][]byte{delayed, idr}, [][]byte{sps, pps, delayed, idr}, IDR},
	} {
		t.Run(tt.name, func(t *testing.T) {
			n := NewNormalizer(nil)
			// Establish the output's configuration before testing ordinary
			// pictures. First-use delivery is covered separately.
			if _, err := n.Normalize(AccessUnit{AVCC: makeAVCC(sps, pps, idr)}); err != nil {
				t.Fatal(err)
			}
			input := makeAVCC(tt.in...)
			original := bytes.Clone(input)
			out, err := n.Normalize(AccessUnit{AVCC: input, Timestamp: 9, HasTimestamp: true})
			if err != nil {
				t.Fatal(err)
			}
			if want := makeAVCC(tt.out...); !bytes.Equal(out.AVCC, want) {
				t.Fatalf("got %x, want %x", out.AVCC, want)
			}
			if out.RandomAccess != tt.access || !out.HasParameterSets || !out.HasTimestamp || out.Timestamp != 9 {
				t.Fatalf("unexpected result %+v", out)
			}
			if !bytes.Equal(input, original) {
				t.Fatal("normalizer mutated input")
			}
			if unchanged := bytes.Equal(out.AVCC, input); unchanged != (&out.AVCC[0] == &input[0]) {
				t.Fatal("unexpected AVCC buffer aliasing")
			}
		})
	}
}

func TestParameterSetSelectionAndOwnership(t *testing.T) {
	parser := &Parser{}
	seed(t, parser, baseline)
	other := streamConfig{spsID: 31, ppsID: 255, frameBits: 16, pocBits: 4}
	sps, pps := other.sps(), other.pps()
	n := NewNormalizer(parser)
	idr := other.slice(sliceFields{idr: true, sliceType: 2, ref: 2})

	result, err := n.Normalize(AccessUnit{AVCC: makeAVCC(idr)})
	if err != nil || result.RandomAccess != IDR || result.HasParameterSets || !bytes.Equal(result.AVCC, makeAVCC(idr)) {
		t.Fatalf("missing PPS: %+v, %v", result, err)
	}
	ppsInput := bytes.Clone(pps)
	if err = parser.AddParameterSet(ppsInput); err != nil {
		t.Fatal(err)
	}
	clear(ppsInput)
	result, err = n.Normalize(AccessUnit{AVCC: makeAVCC(recoverySEI(0), other.slice(sliceFields{ref: 1}))})
	if err != nil || result.RandomAccess != ImmediateRecoveryPoint || result.HasParameterSets {
		t.Fatalf("missing SPS: %+v, %v", result, err)
	}

	spsInput := bytes.Clone(sps)
	picture := other.slice(sliceFields{frame: 1, ref: 2})
	inBand := makeAVCC(spsInput, picture)
	result, err = n.Normalize(AccessUnit{AVCC: inBand})
	if err != nil || !bytes.Equal(result.AVCC, makeAVCC(sps, pps, picture)) {
		t.Fatalf("new SPS on a non-IDR picture: %x, %v", result.AVCC, err)
	}
	clear(inBand)
	result, err = n.Normalize(AccessUnit{AVCC: makeAVCC(baseline.sps(), baseline.pps(), idr)})
	want := makeAVCC(sps, pps, baseline.sps(), baseline.pps(), idr)
	if err != nil || !result.HasParameterSets || !bytes.Equal(result.AVCC, want) {
		t.Fatalf("selected sets %x, want %x (%v)", result.AVCC, want, err)
	}

	old := parser.sps[other.spsID]
	if err = parser.AddParameterSet(sps); err != nil || parser.sps[other.spsID] != old {
		t.Fatal("identical SPS should reuse cached version")
	}
	parser.Reset()
	if parser.sps[other.spsID] != nil || parser.pps[other.ppsID] != nil {
		t.Fatal("parser reset retained sets")
	}
}

func TestCameraParameterSets(t *testing.T) {
	parser := &Parser{}
	for _, encoded := range []string{
		"Z0IAMukAUAHjQgAAB9IAAOqcCAA=",             // Amcrest AD410
		"R00AKZmgHgCJ+WEAAAMD6AAATiCE",             // Sonoff
		"Z01AMqaAKAC1kAA=",                         // Dahua
		"Z2QAM6wVFKAoAPGQ",                         // Reolink
		"Z2QAKKwa0AoAt03AQEBQAAADABAAAAMB6PFCKg==", // TP-Link
		"KO48gA==", // HiSilicon PPS
	} {
		nal, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		if err = parser.AddParameterSet(nal); err != nil {
			t.Errorf("%s: %v", encoded, err)
		}
	}
}

func TestMalformedH264(t *testing.T) {
	p := &Parser{}
	seed(t, p, baseline)
	badPS := baseline
	badPS.spsID, badPS.ppsID = 32, 256
	for _, nal := range [][]byte{
		{0x67}, {0x68, 0x80}, badPS.sps(), badPS.pps(), {0x87, 0x80}, make([]byte, maxPSSize+1),
	} {
		if err := p.AddParameterSet(nal); err == nil {
			t.Errorf("accepted invalid parameter set (size %d)", len(nal))
		}
	}
	if p.sps[0] == nil || p.pps[0] == nil {
		t.Fatal("invalid sets overwrote a valid cache")
	}
	n := NewNormalizer(p)
	one := baseline.slice(sliceFields{frame: 1})
	for _, data := range [][]byte{
		{0, 0, 0, 1}, makeAVCC([]byte{0x65}), makeAVCC([]byte{0x61, 0x80}), makeAVCC([]byte{0x62, 0x80}),
		makeAVCC(one, baseline.slice(sliceFields{frame: 2})),
		makeAVCC(badPS.slice(sliceFields{ref: 1})), makeAVCC(make([]byte, maxNALSize+1)),
	} {
		if _, err := n.Normalize(AccessUnit{AVCC: data}); err == nil {
			t.Errorf("accepted invalid AVCC (size %d)", len(data))
		}
	}
}

func TestNormalizeNoAllocationsWhenUnchanged(t *testing.T) {
	p := &Parser{}
	seed(t, p, baseline)
	n := NewNormalizer(p)
	for _, input := range []AccessUnit{
		{AVCC: makeAVCC(baseline.slice(sliceFields{ref: 1}))},
		{AVCC: makeAVCC(baseline.sps(), baseline.pps(), baseline.slice(sliceFields{idr: true, sliceType: 2, ref: 3}))},
	} {
		if allocs := testing.AllocsPerRun(100, func() {
			if _, err := n.Normalize(input); err != nil {
				t.Fatal(err)
			}
		}); allocs != 0 {
			t.Fatalf("unchanged AU: %v allocations", allocs)
		}
	}
}

func TestNormalizeCachesStandaloneSetsWithoutOutput(t *testing.T) {
	p := &Parser{}
	n := NewNormalizer(p)
	for _, data := range [][]byte{
		nil, makeAVCC(baseline.sps()), makeAVCC(baseline.pps()), makeAVCC(recoverySEI(0)),
		makeAVCC([]byte{9, 0x10}, []byte{12, 0xff, 0x80}, []byte{11}),
	} {
		if out, err := n.Normalize(AccessUnit{AVCC: data}); err != nil || out.AVCC != nil {
			t.Fatalf("non-picture returned %+v, %v", out, err)
		}
	}
	inter := baseline.slice(sliceFields{ref: 2})
	out, err := n.Normalize(AccessUnit{AVCC: makeAVCC(inter)})
	if err != nil || !out.HasParameterSets || out.RandomAccess != NoRandomAccess ||
		!bytes.Equal(out.AVCC, makeAVCC(baseline.sps(), baseline.pps(), inter)) {
		t.Fatalf("standalone sets weren't used: %+v, %v", out, err)
	}
}

func TestNormalizeParameterSetVersions(t *testing.T) {
	n := NewNormalizer(nil)
	sps, pps := baseline.sps(), baseline.pps()
	inter := baseline.slice(sliceFields{ref: 2})

	check := func(in []byte, want ...[]byte) {
		t.Helper()
		out, err := n.Normalize(AccessUnit{AVCC: in})
		if expected := makeAVCC(want...); err != nil || !bytes.Equal(out.AVCC, expected) {
			t.Fatalf("got %x, want %x (%v)", out.AVCC, expected, err)
		}
		if len(in) != 0 && bytes.Equal(in, out.AVCC) && &in[0] != &out.AVCC[0] {
			t.Fatal("unchanged AVCC was copied")
		}
	}

	check(makeAVCC(sps, pps, inter), sps, pps, inter)
	check(makeAVCC(inter), inter)

	newSPS := baseline
	newSPS.frameBits = 6
	sps2 := newSPS.sps()
	inter2 := newSPS.slice(sliceFields{ref: 2})
	check(makeAVCC(sps2))
	check(makeAVCC(inter2), sps2, inter2)
	check(makeAVCC(inter2), inter2)

	newPPS := newSPS
	newPPS.bottomPOC = true
	pps2 := newPPS.pps()
	inter3 := newPPS.slice(sliceFields{ref: 2})
	check(makeAVCC(pps2))
	check(makeAVCC(inter3), pps2, inter3)
	check(makeAVCC(pps2))
	check(makeAVCC(inter3), inter3)

	// A version previously sent under the same ID must be sent again if the
	// output now has a different version for that ID.
	check(makeAVCC(sps, pps))
	check(makeAVCC(inter), sps, pps, inter)
	check(makeAVCC(inter), inter)
}

func TestNormalizeDoesNotMarkFailedAUAsDelivered(t *testing.T) {
	p := &Parser{}
	sps, pps := baseline.sps(), baseline.pps()
	if err := p.AddParameterSet(pps); err != nil {
		t.Fatal(err)
	}
	n := NewNormalizer(p)
	inter := baseline.slice(sliceFields{ref: 2})
	full := make([]byte, 0, maxAUSize)
	full, _ = h26x.AppendAVCC(full, sps)
	sliceData := make([]byte, maxNALSize-4)
	copy(sliceData, inter)
	full, _ = h26x.AppendAVCC(full, sliceData)
	full, _ = h26x.AppendAVCC(full, sliceData[:maxAUSize-len(full)-4])
	if out, err := n.Normalize(AccessUnit{AVCC: full}); err != errAUSize || out.AVCC != nil {
		t.Fatalf("normalization over the output limit returned %d bytes, %v", len(out.AVCC), err)
	}

	out, err := n.Normalize(AccessUnit{AVCC: makeAVCC(inter)})
	if err != nil || !bytes.Equal(out.AVCC, makeAVCC(sps, pps, inter)) {
		t.Fatalf("failed AU was treated as delivered: %x, %v", out.AVCC, err)
	}
}

func TestNormalizeOnlyStartsDeliveryEpochForConfiguredIDR(t *testing.T) {
	p := &Parser{}
	seed(t, p, baseline)
	n := NewNormalizer(p)
	inter := baseline.slice(sliceFields{ref: 2})
	if _, err := n.Normalize(AccessUnit{AVCC: makeAVCC(inter)}); err != nil {
		t.Fatal(err)
	}

	// The larger output would need inserted sets. Rejecting that output
	// must leave the preceding GOP's delivery state intact.
	idr := baseline.slice(sliceFields{idr: true, sliceType: 2, ref: 3})
	bigSlice := make([]byte, maxNALSize-4)
	copy(bigSlice, idr)
	full := make([]byte, 0, maxAUSize)
	full, _ = h26x.AppendAVCC(full, bigSlice)
	full, _ = h26x.AppendAVCC(full, bigSlice[:maxAUSize-len(full)-4])
	if _, err := n.Normalize(AccessUnit{AVCC: full}); err != errAUSize {
		t.Fatalf("expected size error, got %v", err)
	}
	check := func(input, want []byte) AccessUnit {
		t.Helper()
		au, err := n.Normalize(AccessUnit{AVCC: input})
		if err != nil || !bytes.Equal(au.AVCC, want) {
			t.Fatalf("got %x, want %x (%v)", au.AVCC, want, err)
		}
		return au
	}
	check(makeAVCC(inter), makeAVCC(inter))

	unknown := baseline
	unknown.ppsID = 1
	other := baseline
	other.ppsID = 2
	unconfigured := makeAVCC(other.pps(), unknown.slice(sliceFields{idr: true, sliceType: 2, ref: 3}))
	if check(unconfigured, unconfigured).HasParameterSets {
		t.Fatal("unexpected configuration for the discarded IDR")
	}
	check(makeAVCC(inter), makeAVCC(inter))
	otherInter := other.slice(sliceFields{ref: 2})
	check(makeAVCC(otherInter), makeAVCC(other.pps(), otherInter))
}

func TestDiscardability(t *testing.T) {
	nonref := baseline.slice(sliceFields{sliceType: 1})
	second := baseline.slice(sliceFields{sliceType: 1, firstMB: 5})
	ref := baseline.slice(sliceFields{sliceType: 1, ref: 1})
	idr := baseline.slice(sliceFields{sliceType: 2, ref: 3, idr: true})
	unknown := baseline
	unknown.ppsID = 1
	fields := baseline
	fields.fields = true
	for _, tt := range []struct {
		name        string
		nals        [][]byte
		nonref      bool
		discardable bool
	}{
		{"non-reference slices", [][]byte{nonref, second}, true, true},
		{"reference B picture", [][]byte{ref}, false, false},
		{"IDR", [][]byte{idr}, false, false},
		{"immediate recovery", [][]byte{recoverySEI(0), nonref}, true, false},
		{"delayed recovery", [][]byte{recoverySEI(1), nonref}, true, false},
		{"malformed SEI", [][]byte{{nalSEI, 6}, nonref}, true, false},
		{"other SEI", [][]byte{{nalSEI, 5, 1, 0x55, 0x80}, nonref}, true, false},
		{"in-band PPS", [][]byte{baseline.pps(), nonref}, true, false},
		{"end of sequence", [][]byte{nonref, {nalEndSeq}}, true, false},
		{"missing configuration", [][]byte{unknown.slice(sliceFields{})}, true, false},
		{"field picture", [][]byte{fields.slice(sliceFields{field: true})}, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := &Parser{}
			config := baseline
			if tt.name == "field picture" {
				config = fields
			}
			seed(t, p, config)
			n := NewNormalizer(p)
			configIDR := config.slice(sliceFields{sliceType: 2, ref: 3, idr: true})
			if _, err := n.Normalize(AccessUnit{AVCC: makeAVCC(configIDR)}); err != nil {
				t.Fatal(err)
			}
			check := func(au AccessUnit) {
				t.Helper()
				out, err := n.Normalize(au)
				if err != nil || len(out.AVCC) == 0 || out.NonReference() != tt.nonref || out.Discardable != tt.discardable {
					t.Fatalf("non-reference %v, discardable %v, AVCC %x, error %v",
						out.NonReference(), out.Discardable, out.AVCC, err)
				}
			}
			check(AccessUnit{AVCC: makeAVCC(tt.nals...)})

			// Exercise the metadata built during RTP assembly as well as
			// the direct normalization path above.
			a := NewAssembler(p)
			count := 0
			for i, nal := range tt.nals {
				if err := a.Push(nal, Boundary{Marker: i == len(tt.nals)-1}, func(au AccessUnit) {
					check(au)
					count++
				}); err != nil {
					t.Fatal(err)
				}
			}
			if count != 1 {
				t.Fatalf("assembled %d AUs", count)
			}
		})
	}
}

func TestNormalizeQueuedParameterSetVersions(t *testing.T) {
	p := &Parser{}
	seed(t, p, baseline)
	a, n := NewAssembler(p), NewNormalizer(p)

	old := baseline
	old.spsID, old.ppsID = 1, 1
	newer := old
	newer.frameBits, newer.bottomPOC = 6, true
	oldSPS, oldPPS := old.sps(), old.pps()
	inter := baseline.slice(sliceFields{ref: 2})

	var queued AccessUnit
	emit := func(au AccessUnit) {
		au.AVCC = bytes.Clone(au.AVCC)
		queued = au
	}
	for _, nal := range [][]byte{oldSPS, oldPPS, inter} {
		if err := a.Push(nal, Boundary{Marker: true}, emit); err != nil {
			t.Fatal(err)
		}
	}
	seed(t, p, newer)

	out, err := n.Normalize(queued)
	want := makeAVCC(baseline.sps(), baseline.pps(), oldSPS, oldPPS, inter)
	if err != nil || !bytes.Equal(out.AVCC, want) {
		t.Fatalf("queued inactive sets got %x, want %x (%v)", out.AVCC, want, err)
	}

	// Verify the ledger matches the emitted bytes, even though the parser
	// held newer versions of these inactive sets at the time of emission.
	seed(t, p, old)
	oldInter := makeAVCC(old.slice(sliceFields{ref: 2}))
	out, err = n.Normalize(AccessUnit{AVCC: oldInter})
	if err != nil || !bytes.Equal(out.AVCC, oldInter) {
		t.Fatalf("already delivered inactive versions were repeated: %x, %v", out.AVCC, err)
	}

	seed(t, p, newer)
	newInter := newer.slice(sliceFields{ref: 2})
	out, err = n.Normalize(AccessUnit{AVCC: makeAVCC(newInter)})
	if err != nil || !bytes.Equal(out.AVCC, makeAVCC(newer.sps(), newer.pps(), newInter)) {
		t.Fatalf("undelivered versions were omitted: %x, %v", out.AVCC, err)
	}
}

func TestNormalizeSupersedesConflictingPrefixVersion(t *testing.T) {
	p := &Parser{}
	seed(t, p, baseline)
	a, n := NewAssembler(p), NewNormalizer(p)
	if _, err := n.Normalize(AccessUnit{AVCC: makeAVCC(baseline.slice(sliceFields{ref: 2}))}); err != nil {
		t.Fatal(err)
	}

	newer := baseline
	newer.bottomPOC = true
	oldPPS, newPPS := baseline.pps(), newer.pps()
	var out AccessUnit
	emit := func(au AccessUnit) {
		var err error
		out, err = n.Normalize(au)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, nal := range [][]byte{newPPS, oldPPS} {
		if err := a.Push(nal, Boundary{}, emit); err != nil {
			t.Fatal(err)
		}
	}
	// An out-of-band update takes effect before the slice even though the
	// last in-band PPS under that ID still has the old contents.
	if err := p.AddParameterSet(newPPS); err != nil {
		t.Fatal(err)
	}
	inter := newer.slice(sliceFields{ref: 2})
	if err := a.Push(inter, Boundary{Marker: true}, emit); err != nil {
		t.Fatal(err)
	}
	if want := makeAVCC(newPPS, oldPPS, newPPS, inter); !bytes.Equal(out.AVCC, want) {
		t.Fatalf("got %x, want %x", out.AVCC, want)
	}
}

func TestUnsupportedNALTypesAndFMO(t *testing.T) {
	p := &Parser{}
	seed(t, p, baseline)
	a, n := NewAssembler(p), NewNormalizer(p)
	drop := func(AccessUnit) { t.Fatal("unsupported picture was emitted") }
	for _, typ := range []byte{0, 2, 3, 4, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23} {
		nal := []byte{typ, 0x80}
		if err := a.Push(nal, Boundary{}, drop); err != errUnsupported {
			t.Errorf("assembler accepted NAL type %d: %v", typ, err)
		}
		if _, err := n.Normalize(AccessUnit{AVCC: makeAVCC(nal)}); err != errUnsupported {
			t.Errorf("normalizer accepted NAL type %d: %v", typ, err)
		}
	}
	if err := p.AddParameterSet(baseline.ppsWithGroups(1)); err != errFMO {
		t.Fatalf("FMO PPS: %v", err)
	}
	inter := makeAVCC(baseline.slice(sliceFields{ref: 2}))
	if _, err := n.Normalize(AccessUnit{AVCC: inter}); err != errFMO {
		t.Fatalf("picture referring to FMO PPS: %v", err)
	}
	if err := p.AddParameterSet(baseline.pps()); err != nil {
		t.Fatal(err)
	}
	if out, err := n.Normalize(AccessUnit{AVCC: inter}); err != nil || !out.HasParameterSets {
		t.Fatalf("standard PPS did not replace FMO: %v", err)
	}
}

func TestRecoveryMetadataAndMalformedSEIPreservation(t *testing.T) {
	slice := baseline.slice(sliceFields{ref: 2})
	idr := baseline.slice(sliceFields{idr: true, sliceType: 2, ref: 3})
	immediate := recoverySEIWithFlags(0, false, true)
	delay := recoverySEIWithFlags(4, true, true)
	badPayload := []byte{6, 6, 0, 0x80}
	badPadding := []byte{6, 6, 1, 0x80, 0x80}
	badFraming := []byte{6, 6, 4, 0xc4, 0x80}
	mixedPayloads := append([]byte{6, 6, 0}, immediate[1:]...)
	badTail := append(bytes.Clone(immediate[:len(immediate)-1]), 5, 10, 0x80)

	for _, tt := range []struct {
		name   string
		seis   [][]byte
		vcl    []byte
		access RandomAccess
		info   RecoveryPointInfo
	}{
		{"immediate inexact with broken link", [][]byte{immediate}, slice, ImmediateRecoveryPoint, RecoveryPointInfo{BrokenLink: true}},
		{"delayed", [][]byte{delay}, slice, RecoveryPoint, RecoveryPointInfo{RecoveryFrameCount: 4, ExactMatch: true, BrokenLink: true}},
		{"IDR with recovery metadata", [][]byte{delay}, idr, IDR, RecoveryPointInfo{RecoveryFrameCount: 4, ExactMatch: true, BrokenLink: true}},
		{"select one complete message", [][]byte{delay, immediate, recoverySEI(0)}, slice, ImmediateRecoveryPoint, RecoveryPointInfo{BrokenLink: true}},
		{"malformed payload", [][]byte{badPayload}, slice, NoRandomAccess, RecoveryPointInfo{}},
		{"malformed payload padding", [][]byte{badPadding}, slice, NoRandomAccess, RecoveryPointInfo{}},
		{"malformed NAL framing", [][]byte{badFraming}, slice, NoRandomAccess, RecoveryPointInfo{}},
		{"malformed tail after a valid message", [][]byte{badTail}, slice, NoRandomAccess, RecoveryPointInfo{}},
		{"invalid count for active SPS", [][]byte{recoverySEI(16)}, slice, NoRandomAccess, RecoveryPointInfo{}},
		{"good message after malformed payload", [][]byte{mixedPayloads}, slice, ImmediateRecoveryPoint, RecoveryPointInfo{BrokenLink: true}},
		{"good NAL survives malformed NAL", [][]byte{immediate, badFraming}, slice, ImmediateRecoveryPoint, RecoveryPointInfo{BrokenLink: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := &Parser{}
			seed(t, p, baseline)
			a, n := NewAssembler(p), NewNormalizer(p)
			if _, err := n.Normalize(AccessUnit{AVCC: makeAVCC(slice)}); err != nil {
				t.Fatal(err)
			}
			input := append(slices.Clone(tt.seis), tt.vcl)
			want := makeAVCC(input...)
			if tt.access == IDR || tt.access == ImmediateRecoveryPoint {
				want = append(makeAVCC(baseline.sps(), baseline.pps()), want...)
			}
			count := 0
			check := func(au AccessUnit) {
				t.Helper()
				count++
				out, err := n.Normalize(au)
				if err != nil {
					t.Fatal(err)
				}
				info, ok := out.RecoveryPoint()
				if !bytes.Equal(out.AVCC, want) || out.RandomAccess != tt.access ||
					!out.HasParameterSets || ok != (tt.access != NoRandomAccess) || info != tt.info {
					t.Fatalf("got %x, classification %v, metadata %+v (%v)", out.AVCC, out.RandomAccess, info, ok)
				}
			}
			check(AccessUnit{AVCC: makeAVCC(input...)})
			for _, nal := range input {
				if err := a.Push(nal, Boundary{}, check); err != nil {
					t.Fatal(err)
				}
			}
			a.Flush(check)
			if count != 2 {
				t.Fatalf("assembled picture was lost, checked %d outputs only", count)
			}
		})
	}
}
