package core

import (
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/pion/rtp"
)

func withGOPCache(t *testing.T) {
	t.Helper()
	prev, prevSize := GOPCache, GOPCacheMaxSize
	GOPCache = true
	t.Cleanup(func() { GOPCache, GOPCacheMaxSize = prev, prevSize })
}

func h264RTPReceiver() *Receiver {
	return NewReceiver(nil, &Codec{Name: CodecH264, ClockRate: 90000, PayloadType: 96})
}

// Single NAL units and FU-A fragments, as RTP payloads.
var (
	rtpSPS      = []byte{0x67, 0x42, 0x00, 0x1f}
	rtpPPS      = []byte{0x68, 0xce, 0x3c, 0x80}
	rtpIDRStart = []byte{0x7c, 0x85, 0xaa} // FU-A, Start, IDR
	rtpIDREnd   = []byte{0x7c, 0x45, 0xbb} // FU-A, End, IDR
	rtpP        = []byte{0x41, 0x9a, 0xcc} // single non-IDR slice
)

func pkt(seq uint16, ts uint32, payload []byte) *Packet {
	return &rtp.Packet{Header: rtp.Header{SequenceNumber: seq, Timestamp: ts}, Payload: payload}
}

// gop sends one GOP: SPS, PPS, a two-fragment IDR and n P frames.
func gop(r *Receiver, seq *uint16, ts *uint32, n int) {
	send := func(b []byte) {
		r.Input(pkt(*seq, *ts, b))
		*seq++
	}
	send(rtpSPS)
	send(rtpPPS)
	send(rtpIDRStart)
	send(rtpIDREnd)
	for i := 0; i < n; i++ {
		*ts += 3000
		send(rtpP)
	}
	*ts += 3000
}

func seqs(packets []*Packet) []uint16 {
	var s []uint16
	for _, p := range packets {
		s = append(s, p.SequenceNumber)
	}
	return s
}

func TestGOPCacheKeepsLatestGOP(t *testing.T) {
	withGOPCache(t)
	r := h264RTPReceiver()

	var seq uint16
	var ts uint32 = 1000

	// P frames before the first keyframe are not cached.
	r.Input(pkt(seq, ts, rtpP))
	seq++
	ts += 3000
	if got := r.gop.snapshot(); got != nil {
		t.Fatalf("cached without a keyframe: %v", seqs(got))
	}

	gop(r, &seq, &ts, 3) // seq 1..7
	gop(r, &seq, &ts, 2) // seq 8..13

	got := seqs(r.gop.snapshot())
	want := []uint16{8, 9, 10, 11, 12, 13}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestGOPCacheSnapshotIsStable(t *testing.T) {
	withGOPCache(t)
	r := h264RTPReceiver()
	var seq uint16
	var ts uint32
	gop(r, &seq, &ts, 2)

	snap := r.gop.snapshot()
	before := seqs(snap)

	// The next GOP reuses the cache's backing array; the snapshot must not change.
	gop(r, &seq, &ts, 5)
	after := seqs(snap)
	for i := range before {
		if before[i] != after[i] {
			t.Fatalf("snapshot changed: %v -> %v", before, after)
		}
	}
}

func TestGOPCacheMaxSize(t *testing.T) {
	withGOPCache(t)
	GOPCacheMaxSize = 20
	r := h264RTPReceiver()
	var seq uint16
	var ts uint32

	gop(r, &seq, &ts, 10) // 3*14 = 42 bytes > 20
	if got := r.gop.snapshot(); got != nil {
		t.Fatalf("oversized GOP cached: %v", seqs(got))
	}

	gop(r, &seq, &ts, 1) // 3*5 = 15 bytes
	if got := r.gop.snapshot(); len(got) != 5 {
		t.Fatalf("caching did not resume: %v", seqs(got))
	}
}

func TestGOPCacheOff(t *testing.T) {
	r := h264RTPReceiver()
	if r.gop != nil {
		t.Fatal("cache without GOPCache")
	}
	withGOPCache(t)
	if r := NewReceiver(nil, &Codec{Name: CodecOpus, ClockRate: 48000}); r.gop != nil {
		t.Fatal("cache for audio")
	}
}

func TestSenderReplayGOP(t *testing.T) {
	withGOPCache(t)
	r := h264RTPReceiver()
	var seq uint16
	var ts uint32
	gop(r, &seq, &ts, 2) // seq 0..5

	var got []uint16
	var replayed []bool
	done := make(chan struct{})

	s := NewSender(nil, r.Codec)
	s.ReplayGOP = true
	s.Handler = func(p *Packet) {
		got = append(got, p.SequenceNumber)
		replayed = append(replayed, s.Replaying())
		if p.SequenceNumber == 7 {
			close(done)
		}
	}
	s.WithParent(r)

	// Live packets that arrive before Start wait behind the replay.
	r.Input(pkt(seq, ts, rtpP))
	seq++
	s.Start()
	r.Input(pkt(seq, ts+3000, rtpP))

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("timeout, got %v", got)
	}
	s.Close()
	s.Wait()

	for i, want := range []uint16{0, 1, 2, 3, 4, 5, 6, 7} {
		if got[i] != want {
			t.Fatalf("got %v", got)
		}
		if replayed[i] != (want <= 5) {
			t.Fatalf("Replaying() = %v for packet %d", replayed, want)
		}
	}
	if s.Packets != 8 {
		t.Fatalf("Packets = %d", s.Packets)
	}
}

func TestSenderWithoutReplayGOP(t *testing.T) {
	withGOPCache(t)
	r := h264RTPReceiver()
	var seq uint16
	var ts uint32
	gop(r, &seq, &ts, 2)

	var got []uint16
	s := NewSender(nil, r.Codec)
	s.Handler = func(p *Packet) { got = append(got, p.SequenceNumber) }
	s.WithParent(r)
	s.Start()
	r.Input(pkt(seq, ts, rtpP))
	s.Close()
	s.Wait()

	if len(got) != 1 || got[0] != seq {
		t.Fatalf("got %v", got)
	}
}

// Attach while packets arrive: the sender must get a gapless run of sequence
// numbers that starts at a keyframe access unit.
func TestSenderReplayGOPConcurrent(t *testing.T) {
	withGOPCache(t)

	for attempt := 0; attempt < 50; attempt++ {
		r := h264RTPReceiver()
		var seq uint16
		var ts uint32
		gop(r, &seq, &ts, 3)

		stop := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			// At most 300 GOPs (2100 packets): fewer than the sender buffer
			// holds (4096), so a slow handler can't cause drops here.
			for n := 0; n < 300; n++ {
				select {
				case <-stop:
					return
				default:
					gop(r, &seq, &ts, 3)
					runtime.Gosched()
				}
			}
		}()

		var got []*Packet
		s := NewSender(nil, r.Codec)
		s.ReplayGOP = true
		s.Handler = func(p *Packet) { got = append(got, p) }
		s.WithParent(r)
		s.Start()

		time.Sleep(time.Millisecond)
		close(stop)
		wg.Wait()
		s.Close()
		s.Wait()

		if len(got) == 0 || got[0].Payload[0] != rtpSPS[0] {
			t.Fatalf("does not start with SPS")
		}
		for i := 1; i < len(got); i++ {
			if got[i].SequenceNumber != got[i-1].SequenceNumber+1 {
				t.Fatalf("gap or duplicate at %d: %d -> %d", i, got[i-1].SequenceNumber, got[i].SequenceNumber)
			}
		}
	}
}

func TestIsKeyframe(t *testing.T) {
	for _, tt := range []struct {
		name string
		fn   func([]byte) bool
		b    []byte
		want bool
	}{
		{"h264 rtp IDR", isKeyframeH264RTP, []byte{0x65, 0x88}, true},
		{"h264 rtp P", isKeyframeH264RTP, []byte{0x41, 0x9a}, false},
		{"h264 rtp SPS", isKeyframeH264RTP, rtpSPS, false},
		{"h264 rtp FU-A start", isKeyframeH264RTP, rtpIDRStart, true},
		{"h264 rtp FU-A end", isKeyframeH264RTP, rtpIDREnd, false},
		{"h264 rtp FU-A P start", isKeyframeH264RTP, []byte{0x7c, 0x81, 0x00}, false},
		{"h264 rtp STAP-A SPS+PPS+IDR", isKeyframeH264RTP, []byte{0x78, 0, 1, 0x67, 0, 1, 0x68, 0, 2, 0x65, 0x88}, true},
		{"h264 rtp STAP-A SPS+PPS", isKeyframeH264RTP, []byte{0x78, 0, 1, 0x67, 0, 1, 0x68}, false},
		{"h264 rtp STAP-A truncated", isKeyframeH264RTP, []byte{0x78, 0, 9, 0x65}, false},
		{"h264 rtp empty", isKeyframeH264RTP, nil, false},
		{"h264 avcc SPS+IDR", isKeyframeH264AVCC, []byte{0, 0, 0, 1, 0x67, 0, 0, 0, 2, 0x65, 0x88}, true},
		{"h264 avcc P", isKeyframeH264AVCC, []byte{0, 0, 0, 2, 0x41, 0x9a}, false},
		{"h264 avcc truncated", isKeyframeH264AVCC, []byte{0, 0, 0, 9, 0x65}, false},
		{"h265 rtp IDR_W_RADL", isKeyframeH265RTP, []byte{19 << 1, 1, 0xaa}, true},
		{"h265 rtp CRA", isKeyframeH265RTP, []byte{21 << 1, 1}, true},
		{"h265 rtp TRAIL_R", isKeyframeH265RTP, []byte{1 << 1, 1}, false},
		{"h265 rtp FU start IDR", isKeyframeH265RTP, []byte{49 << 1, 1, 0x80 | 19}, true},
		{"h265 rtp FU middle IDR", isKeyframeH265RTP, []byte{49 << 1, 1, 19}, false},
		{"h265 rtp AP VPS+IDR", isKeyframeH265RTP, []byte{48 << 1, 1, 0, 2, 32 << 1, 1, 0, 2, 20 << 1, 1}, true},
		{"h265 avcc IDR", isKeyframeH265AVCC, []byte{0, 0, 0, 2, 19 << 1, 1}, true},
		{"h265 avcc P", isKeyframeH265AVCC, []byte{0, 0, 0, 2, 1 << 1, 1}, false},
	} {
		if got := tt.fn(tt.b); got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}

// Parameter sets sent just before the keyframe with an older timestamp stay
// with it; anything older does not.
func TestGOPCacheParamSetsOtherTimestamp(t *testing.T) {
	withGOPCache(t)
	r := h264RTPReceiver()
	r.Input(pkt(0, 100, rtpP))
	r.Input(pkt(1, 200, rtpSPS))
	r.Input(pkt(2, 200, rtpPPS))
	r.Input(pkt(3, 300, rtpIDRStart))
	r.Input(pkt(4, 300, rtpIDREnd))
	r.Input(pkt(5, 400, rtpP))
	r.Input(pkt(6, 500, rtpSPS))
	r.Input(pkt(7, 600, rtpIDRStart))
	r.Input(pkt(8, 700, rtpP)) // completes the keyframe access unit

	got := seqs(r.gop.snapshot())
	if !equal(got, []uint16{6, 7, 8}) {
		t.Fatalf("got %v, want [6 7 8]", got)
	}
}

func TestIsParamSet(t *testing.T) {
	for _, tt := range []struct {
		name string
		fn   func([]byte) bool
		b    []byte
		want bool
	}{
		{"h264 rtp SPS", isParamSetH264RTP, rtpSPS, true},
		{"h264 rtp PPS", isParamSetH264RTP, rtpPPS, true},
		{"h264 rtp STAP-A SPS+PPS", isParamSetH264RTP, []byte{0x78, 0, 1, 0x67, 0, 1, 0x68}, true},
		{"h264 rtp P", isParamSetH264RTP, rtpP, false},
		{"h264 avcc SPS", isParamSetH264AVCC, []byte{0, 0, 0, 1, 0x67}, true},
		{"h265 rtp VPS", isParamSetH265RTP, []byte{32 << 1, 1}, true},
		{"h265 rtp AP VPS", isParamSetH265RTP, []byte{48 << 1, 1, 0, 2, 32 << 1, 1}, true},
		{"h265 rtp IDR", isParamSetH265RTP, []byte{19 << 1, 1}, false},
		{"h265 avcc PPS", isParamSetH265AVCC, []byte{0, 0, 0, 2, 34 << 1, 1}, true},
	} {
		if got := tt.fn(tt.b); got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}

// A big keyframe arrives over hundreds of milliseconds. Until its last packet
// (RTP marker) or the next access unit arrives, a snapshot starts from the
// previous keyframe, so a new viewer doesn't wait for the rest.
func TestGOPCacheIncompleteKeyframe(t *testing.T) {
	withGOPCache(t)
	r := h264RTPReceiver()
	var seq uint16
	var ts uint32
	gop(r, &seq, &ts, 2) // seq 0..5, complete

	marker := func(p *Packet) *Packet { p.Marker = true; return p }
	r.Input(pkt(6, ts, rtpSPS))
	r.Input(pkt(7, ts, rtpPPS))
	r.Input(pkt(8, ts, rtpIDRStart))
	r.Input(pkt(9, ts, []byte{0x7c, 0x05, 0xcc})) // FU-A middle

	want := []uint16{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	if got := seqs(r.gop.snapshot()); !equal(got, want) {
		t.Fatalf("mid-keyframe: got %v, want %v", got, want)
	}

	r.Input(marker(pkt(10, ts, rtpIDREnd)))
	if got := seqs(r.gop.snapshot()); !equal(got, []uint16{6, 7, 8, 9, 10}) {
		t.Fatalf("after marker: got %v", got)
	}

	// Without a marker, the next timestamp completes the keyframe.
	ts += 3000
	r.Input(pkt(11, ts, rtpP))
	ts += 3000
	r.Input(pkt(12, ts, rtpSPS))
	r.Input(pkt(13, ts, rtpIDRStart))
	if got := seqs(r.gop.snapshot()); len(got) != 8 || got[0] != 6 {
		t.Fatalf("mid-keyframe 2: got %v", got)
	}
	ts += 3000
	r.Input(pkt(14, ts, rtpP))
	if got := seqs(r.gop.snapshot()); !equal(got, []uint16{12, 13, 14}) {
		t.Fatalf("after next timestamp: got %v", got)
	}
}

func equal(a, b []uint16) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
