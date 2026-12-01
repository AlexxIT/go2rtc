package h264

import (
	"bytes"
	"math"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/v2/h26x"
	"github.com/AlexxIT/go2rtc/pkg/v2/stream"
	"github.com/pion/rtp"
)

func TestOwnedAccessUnits(t *testing.T) {
	want := makeAVCC(baseline.sps(), baseline.pps(), baseline.slice(sliceFields{idr: true, sliceType: 2, ref: 3}))
	var first AccessUnit
	count := 0
	d := RTPDepay(nil, func(au AccessUnit) {
		if count == 0 {
			first = au
		}
		count++
	})
	pkt := packet(1, 100, true, makeSTAP(baseline.sps(), baseline.pps(), baseline.slice(sliceFields{idr: true, sliceType: 2, ref: 3})))
	if err := d.Push(pkt); err != nil {
		t.Fatal(err)
	}
	clear(pkt.Payload)

	for i := uint16(2); i < 12; i++ {
		pkt = packet(i, uint32(i)*3000, true, baseline.slice(sliceFields{ref: 2, frame: uint32(i)}))
		if err := d.Push(pkt); err != nil {
			t.Fatal(err)
		}
		clear(pkt.Payload)
	}
	d.Reset()
	if count != 11 || !bytes.Equal(first.AVCC, want) {
		t.Fatalf("published AVCC was overwritten: %x", first.AVCC)
	}
}

func TestSourceDiscontinuitiesAndCacheStarts(t *testing.T) {
	p := &Parser{}
	seed(t, p, baseline)
	s := newTestSource(t, p)
	idr := baseline.slice(sliceFields{idr: true, sliceType: 2, ref: 3})
	inter := baseline.slice(sliceFields{ref: 2})
	partial := baseline.slice(sliceFields{ref: 2, firstMB: 5})
	push := func(seq uint16, ts uint32, nal []byte) {
		t.Helper()
		if err := s.Push(packet(seq, ts, true, nal)); err != nil {
			t.Fatal(err)
		}
	}
	c := attach(t, s, 16)
	push(0, 100, makeSTAP(recoverySEI(0), inter))
	assertWaiting(t, c)
	push(1, 101, idr)
	if au := takeAU(t, c); au.RandomAccess != IDR || !au.HasParameterSets {
		t.Fatal("a configured IDR should open the stream")
	}

	// A clean flush retains the GOP but restarts input synchronization.
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	cached := attach(t, s, 16)
	first := takeAU(t, cached)
	if first.Timestamp != 101 {
		t.Fatal("flush lost the cached GOP")
	}
	push(0, 102, partial) // Silently discarded without an RTP sequence gap.
	afterDrop := attach(t, s, 16)
	assertWaiting(t, afterDrop)
	push(1, 103, inter)
	assertWaiting(t, c)
	assertWaiting(t, cached)
	push(2, 104, idr)
	restarted := takeAU(t, afterDrop)
	live := takeAU(t, c)
	if live.Timestamp != 104 || &live.AVCC[0] != &restarted.AVCC[0] {
		t.Fatal("subscribers did not share the same resumed picture")
	}

	push(4, 106, inter) // Known packet loss across timestamps.
	assertWaiting(t, cached)
	late := attach(t, s, 16)
	assertWaiting(t, late)
	push(5, 107, idr)
	if au := takeAU(t, late); au.Timestamp != 107 {
		t.Fatal("packet loss left stale cached frames")
	}

	s.Reset()
	assertWaiting(t, c)
	assertWaiting(t, cached)
	push(0, 300, idr)
	if au := takeAU(t, c); au.Timestamp != 300 || !au.HasParameterSets {
		t.Fatal("reset did not restart with the cached parameter sets")
	}
}

func TestSourceRequiresConfiguredIDR(t *testing.T) {
	s := newTestSource(t, nil)
	c := attach(t, s, 8)
	idr := baseline.slice(sliceFields{idr: true, sliceType: 2, ref: 3})
	if err := s.Push(packet(1, 0, true, idr)); err != nil {
		t.Fatal(err)
	}
	assertWaiting(t, c)
	if err := s.Push(packet(2, 1, true, makeSTAP(baseline.sps(), baseline.pps(), idr))); err != nil {
		t.Fatal(err)
	}
	if au := takeAU(t, c); au.Timestamp != 1 || !au.HasParameterSets {
		t.Fatal("expected only the configured IDR")
	}

	unknown := baseline
	unknown.ppsID = 1
	if err := s.Push(packet(3, 2, true, unknown.slice(sliceFields{ref: 2}))); err != nil {
		t.Fatal(err)
	}
	assertWaiting(t, c)
	late := attach(t, s, 8)
	assertWaiting(t, late)
	if err := s.Push(packet(4, 3, true, idr)); err != nil {
		t.Fatal(err)
	}
	if au := takeAU(t, late); au.Timestamp != 3 {
		t.Fatal("expected a newly configured GOP after the missing set")
	}
}

func TestSourceRequestsKeyframeAfterPacketLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &Parser{}
		seed(t, p, baseline)
		s := newTestSource(t, p)
		requests := make(chan struct{}, 10)
		s.SetKeyframeRequester(func() { requests <- struct{}{} })
		c := attach(t, s, 2)
		expectRequest := func() {
			t.Helper()
			synctest.Wait()
			if len(requests) != 1 {
				t.Fatalf("got %d keyframe requests", len(requests))
			}
			<-requests
		}
		expectRequest()

		idr := baseline.slice(sliceFields{idr: true, sliceType: 2, ref: 3})
		inter := baseline.slice(sliceFields{ref: 2, frame: 1})
		push := func(seq uint16, nal []byte) {
			t.Helper()
			if err := s.Push(packet(seq, uint32(seq), true, nal)); err != nil {
				t.Fatal(err)
			}
		}
		push(1, idr)
		takeAU(t, c)
		time.Sleep(time.Second)
		push(3, inter)
		expectRequest()
		s.RequestKeyframe()
		assertWaiting(t, c)
		push(4, idr)
		takeAU(t, c)
	})
}

func TestLateSubscriberGetsParameterSetsOnFirstUseInGOP(t *testing.T) {
	p := &Parser{}
	other := baseline
	other.ppsID = maxPPS - 1
	previous := baseline
	previous.spsID, previous.ppsID = maxSPS-1, 2
	seed(t, p, baseline)
	seed(t, p, other)
	seed(t, p, previous)
	s := newTestSource(t, p)
	push := func(ts uint16, nal []byte) {
		t.Helper()
		if err := s.Push(packet(ts, uint32(ts), true, nal)); err != nil {
			t.Fatal(err)
		}
	}

	idr := sliceFields{idr: true, sliceType: 2, ref: 3}
	push(0, previous.slice(idr))
	push(1, other.slice(idr))
	before := attach(t, s, 2)
	push(2, baseline.slice(idr))
	if takeAU(t, before).Timestamp != 1 || takeAU(t, before).Timestamp != 2 {
		t.Fatal("GOP replacement disrupted an existing subscriber")
	}
	before.Close()

	b := other.slice(sliceFields{sliceType: 1, frame: 1})
	push(3, b)
	push(4, b)
	after := attach(t, s, 2)

	update := other
	update.bottomPOC = true
	push(5, update.pps())
	newB := update.slice(sliceFields{sliceType: 1, frame: 2})
	push(6, newB)
	push(7, newB)

	// Replay to a fresh receiver with no out-of-band configuration or
	// access to the first GOP. Use the same path as an RTP subscriber.
	pay, _ := RTPPay(1200, 96, 1)
	var delivered []AccessUnit
	fresh := RTPDepay(nil, func(au AccessUnit) { delivered = append(delivered, au) })
	check := func(ts uint32, config streamConfig, discardable bool, nals ...[]byte) AccessUnit {
		t.Helper()
		au := takeAU(t, after)
		want := makeAVCC(nals...)
		if au.Timestamp != ts || au.Discardable != discardable || !bytes.Equal(au.AVCC, want) {
			t.Fatalf("unexpected AU at %d: ts %d, discardable %v, AVCC %x", ts, au.Timestamp, au.Discardable, au.AVCC)
		}
		count := len(delivered)
		if err := pay.Push(au, func(pkt rtp.Packet) {
			if err := fresh.Push(&pkt); err != nil {
				t.Fatal(err)
			}
		}); err != nil {
			t.Fatal(err)
		}
		if len(delivered) != count+1 {
			t.Fatalf("fresh receiver did not emit picture %d", ts)
		}
		got := delivered[count]
		sps, pps := got.ParameterSets()
		if !got.HasParameterSets || !bytes.Equal(got.AVCC, want) ||
			!bytes.Equal(sps, config.sps()) || !bytes.Equal(pps, config.pps()) {
			t.Fatalf("fresh receiver resolved the wrong configuration at %d: %x %x", ts, sps, pps)
		}
		return au
	}

	check(2, baseline, false, baseline.sps(), baseline.pps(), baseline.slice(idr))
	old := check(3, other, false, other.pps(), b)
	check(4, other, true, b)
	check(6, update, false, update.pps(), newB)
	check(7, update, true, newB)
	sps, pps := old.ParameterSets()
	if !bytes.Equal(sps, other.sps()) || !bytes.Equal(pps, other.pps()) {
		t.Fatal("replacing active sets mutated a previously published snapshot")
	}
	assertWaiting(t, after)

	// A replacement SPS under the active ID takes effect at an IDR.
	update.frameBits = 5
	push(8, update.sps())
	push(9, update.slice(idr))
	after = attach(t, s, 1)
	check(9, update, false, update.sps(), update.pps(), update.slice(idr))
}

func TestCachedRTPPipelineRoundTrip(t *testing.T) {
	t.Run("synthetic", func(t *testing.T) {
		sps, pps := baseline.sps(), baseline.pps()
		idr := baseline.slice(sliceFields{idr: true, sliceType: 2, ref: 3})
		second := baseline.slice(sliceFields{idr: true, sliceType: 2, ref: 3, firstMB: 5})
		second = append(second, bytes.Repeat([]byte{0x55}, 100)...)
		inter := baseline.slice(sliceFields{ref: 2, frame: 1})
		delayed := recoverySEI(4)
		roundTrip(t, [][]byte{
			makeAVCC(sps, pps, idr, second),
			makeAVCC(inter),
			makeAVCC(delayed, inter),
			makeAVCC(sps, pps, idr, second),
		}, []uint32{math.MaxUint32 - 8, 25, 10, 50})
	})

	t.Run("FFmpeg libx264", func(t *testing.T) {
		data, err := os.ReadFile("testdata/intra-refresh.h264")
		if err != nil {
			t.Fatal(err)
		}
		var pictures [][]byte
		r := h26x.NewAnnexB(data)
		for nal := r.Next(); nal != nil; nal = r.Next() {
			if nal[0]&31 == nalAUD {
				pictures = append(pictures, nil)
			}
			if len(pictures) == 0 {
				t.Fatal("FFmpeg fixture must start with an AUD")
			}
			i := len(pictures) - 1
			pictures[i], _ = h26x.AppendAVCC(pictures[i], nal)
		}
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		order := []uint32{0, 3, 1, 2, 6, 4, 5, 9, 7, 8}
		for i := range order {
			order[i] = order[i]*9000 + (math.MaxUint32 - 10000)
		}
		roundTrip(t, pictures, order)
	})
}

func roundTrip(t *testing.T, pictures [][]byte, timestamps []uint32) {
	t.Helper()
	if len(pictures) != len(timestamps) {
		t.Fatal("missing source timestamps")
	}
	s := newTestSource(t, nil)
	in, _ := RTPPay(131, 96, 10)
	var c *stream.Consumer
	for i, avcc := range pictures {
		au := AccessUnit{AVCC: avcc, Timestamp: timestamps[i], HasTimestamp: true}
		if err := in.Push(au, func(pkt rtp.Packet) {
			if err := s.Push(&pkt); err != nil {
				t.Fatal(err)
			}
		}); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			c = attach(t, s, 32) // Replay the first two and receive the rest live.
		}
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	out, _ := RTPPay(64, 97, 20)
	out.nextSeq = math.MaxUint16 - 1
	var delivered []AccessUnit
	d := RTPDepay(nil, func(au AccessUnit) { delivered = append(delivered, au) })
	for i, picture := range pictures {
		au := takeAU(t, c)
		want := withoutAUD(picture)
		if au.Timestamp != timestamps[i] || !bytes.Equal(au.AVCC, want) {
			t.Fatalf("cached picture %d differs from its normalized source", i)
		}
		if err := out.Push(au, func(pkt rtp.Packet) {
			if err := d.Push(&pkt); err != nil {
				t.Fatal(err)
			}
		}); err != nil {
			t.Fatal(err)
		}
		if len(delivered) != i+1 {
			t.Fatalf("expected one reassembled picture, got %d total", len(delivered))
		}
		rp, hasRP := au.RecoveryPoint()
		actual := delivered[i]
		actualRP, actualHasRP := actual.RecoveryPoint()
		if actual.Timestamp != au.Timestamp || actual.RandomAccess != au.RandomAccess ||
			actual.HasParameterSets != au.HasParameterSets || actual.Discardable != au.Discardable ||
			actualRP != rp || actualHasRP != hasRP || !bytes.Equal(actual.AVCC, au.AVCC) {
			t.Fatalf("round-trip picture %d differs", i)
		}
	}
	if err := d.Flush(); err != nil || len(delivered) != len(pictures) {
		t.Fatalf("unexpected final pictures: %v", err)
	}
	assertWaiting(t, c)
}

func withoutAUD(data []byte) []byte {
	var result []byte
	r := h26x.NewAVCC(data)
	for nal := r.Next(); nal != nil; nal = r.Next() {
		if nal[0]&31 != nalAUD && nal[0]&31 != nalFiller {
			result, _ = h26x.AppendAVCC(result, nal)
		}
	}
	return result
}

func newTestSource(t testing.TB, p *Parser) *Source {
	t.Helper()
	s, err := NewSource(p, stream.Limits{MaxBytes: 256 << 10, MaxFrames: 64, MaxDuration: 900000})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func attach(t testing.TB, s *Source, capacity int) *stream.Consumer {
	t.Helper()
	c, err := s.Subscribe(capacity)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func takeAU(t *testing.T, c *stream.Consumer) AccessUnit {
	t.Helper()
	select {
	case frame, ok := <-c.Frames():
		if !ok {
			t.Fatal("consumer detached unexpectedly")
		}
		au, ok := frame.Metadata.(AccessUnit)
		if !ok || frame.Timestamp != au.Timestamp || frame.Discardable != au.Discardable || len(au.AVCC) == 0 ||
			len(frame.Payload) != len(au.AVCC) || &frame.Payload[0] != &au.AVCC[0] {
			t.Fatal("lost H.264 metadata or payload sharing")
		}
		return au
	default:
		t.Fatal("expected a picture")
		return AccessUnit{}
	}
}

func assertWaiting(t *testing.T, c *stream.Consumer) {
	t.Helper()
	select {
	case _, ok := <-c.Frames():
		t.Fatalf("unexpected result for waiting consumer, channel open %v", ok)
	default:
	}
}
