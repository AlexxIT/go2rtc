package dtls

import (
	"encoding/binary"
	"errors"
	"sync"
	"testing"
	"time"
)

func wrappedMedia(seq uint16, channel, flags byte, payload string) []byte {
	offset := 16
	if flags&8 != 0 {
		offset += 8
	}
	b := make([]byte, offset+20+len(payload))
	b[0], b[1] = 12, flags
	binary.LittleEndian.PutUint16(b[2:], protoVersion)
	binary.LittleEndian.PutUint16(b[4:], seq)
	b[offset], b[offset+1] = channel, flags&1
	binary.LittleEndian.PutUint16(b[offset+2:], seq)
	binary.LittleEndian.PutUint16(b[offset+4:], 1)
	binary.LittleEndian.PutUint16(b[offset+8:], uint16(len(payload)))
	copy(b[offset+20:], payload)
	return b
}

func noErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func u16(b []byte, off int) uint16 { return binary.LittleEndian.Uint16(b[off:]) }

func TestReliableMediaRetransmission(t *testing.T) {
	var r reliableMedia
	r.enable()
	now := time.Unix(100, 0)

	packets, _, handled, err := r.handle(wrappedMedia(0, 5, 0, "first"), now)
	noErr(t, err)
	if !handled || len(packets) != 1 {
		t.Fatalf("first: handled=%v packets=%d, want true 1", handled, len(packets))
	}

	packets, _, _, err = r.handle(wrappedMedia(2, 7, 1, "last"), now)
	noErr(t, err)
	if len(packets) != 0 {
		t.Fatalf("after gap: packets=%d, want 0", len(packets))
	}

	ack, err := r.ack(now)
	noErr(t, err)
	if u16(ack, 8) != 0xffff || u16(ack, 10) != 2 || u16(ack, 14) != 1 || u16(ack, 22) != 2 {
		t.Fatalf("ack1: base=%#x highest=%d missing=%d [0]=%d, want 0xffff 2 1 2",
			u16(ack, 8), u16(ack, 10), u16(ack, 14), u16(ack, 22))
	}

	ack, err = r.ack(now.Add(20 * time.Millisecond))
	noErr(t, err)
	if u16(ack, 8) != 0 || u16(ack, 22) != 1 {
		t.Fatalf("ack2: base=%d [0]=%d, want 0 1", u16(ack, 8), u16(ack, 22))
	}

	packets, _, _, err = r.handle(wrappedMedia(1, 6, 4, "resent"), now.Add(30*time.Millisecond))
	noErr(t, err)
	if len(packets) != 2 {
		t.Fatalf("after resend: packets=%d, want 2", len(packets))
	}
	// Resend channel 6 maps back to 5.
	if packets[0][0] != 5 || packets[0][8] != 5 {
		t.Fatalf("resent channel = %d/%d, want 5/5", packets[0][0], packets[0][8])
	}
	if string(packets[0][28:]) != "resent" || string(packets[1][28:]) != "last" {
		t.Fatalf("order = %q, %q, want resent, last", packets[0][28:], packets[1][28:])
	}

	packets, _, _, err = r.handle(wrappedMedia(1, 6, 4, "duplicate"), now.Add(40*time.Millisecond))
	noErr(t, err)
	if len(packets) != 0 {
		t.Fatalf("duplicate: packets=%d, want 0", len(packets))
	}

	ack, err = r.ack(now.Add(50 * time.Millisecond))
	noErr(t, err)
	if u16(ack, 14) != 0 {
		t.Fatalf("final ack missing=%d, want 0", u16(ack, 14))
	}
}

func TestReliableMediaWrapAndMultipleLosses(t *testing.T) {
	var r reliableMedia
	r.enable()
	r.next = 65534
	r.highest = 65533
	r.ackBase = 65533
	r.started = true
	now := time.Now()

	packets, _, _, err := r.handle(wrappedMedia(1, 3, 0, "one"), now)
	noErr(t, err)
	if len(packets) != 0 {
		t.Fatalf("packets=%d, want 0", len(packets))
	}

	ack, err := r.ack(now)
	noErr(t, err)
	if u16(ack, 14) != 3 {
		t.Fatalf("missing=%d, want 3", u16(ack, 14))
	}
	for i, want := range []uint16{1, 2, 3} {
		if got := u16(ack, 22+i*2); got != want {
			t.Fatalf("missing[%d]=%d, want %d", i, got, want)
		}
	}

	for _, seq := range []uint16{65535, 0} {
		packets, _, _, err = r.handle(wrappedMedia(seq, 4, 4, "audio"), now)
		noErr(t, err)
		if len(packets) != 0 {
			t.Fatalf("seq %d: packets=%d, want 0", seq, len(packets))
		}
	}

	packets, _, _, err = r.handle(wrappedMedia(65534, 4, 4, "first"), now)
	noErr(t, err)
	if len(packets) != 4 {
		t.Fatalf("packets=%d, want 4", len(packets))
	}
	for _, p := range packets {
		if p[0] != 3 {
			t.Fatalf("channel=%d, want 3", p[0])
		}
	}
}

func TestReliableMediaBoundedLoss(t *testing.T) {
	now := time.Now()
	var r reliableMedia
	r.enable()

	_, _, _, err := r.handle(wrappedMedia(mediaWindow, 5, 0, "too far"), now)
	if !errors.Is(err, errMediaGap) {
		t.Fatalf("err=%v, want %v", err, errMediaGap)
	}
	if len(r.pending) != 0 {
		t.Fatalf("pending=%d, want 0", len(r.pending))
	}

	_, _, _, err = r.handle(wrappedMedia(mediaWindow-1, 5, 0, "inside window"), now)
	noErr(t, err)

	ack, err := r.ack(now)
	noErr(t, err)
	if len(ack) > 1200 {
		t.Fatalf("len(ack)=%d, want <= 1200", len(ack))
	}

	if _, err = r.ack(now.Add(mediaTimeout)); !errors.Is(err, errMediaGap) {
		t.Fatalf("err=%v, want %v", err, errMediaGap)
	}
}

func TestReliableMediaStatisticsAndCommands(t *testing.T) {
	var r reliableMedia
	r.enable()
	now := time.Now()

	p := wrappedMedia(0, 5, 8, "video")
	p[8], p[9] = 0x34, 0x12
	packets, stats, handled, err := r.handle(p, now)
	noErr(t, err)
	if !handled || len(packets) != 1 || string(packets[0][28:]) != "video" {
		t.Fatalf("handled=%v packets=%d, want true and one video packet", handled, len(packets))
	}
	if stats[0] != 11 || stats[8] != 0x34 || stats[9] != 0x12 {
		t.Fatalf("stats = %x, want type 11 echoing 3412", stats)
	}

	p = wrappedMedia(3, 0, 0, "command")
	p[17] = 0x70
	_, _, handled, err = r.handle(p, now)
	noErr(t, err)
	if handled {
		t.Fatal("command handled=true, want false")
	}

	ack, err := r.ack(now)
	noErr(t, err)
	if u16(ack, 12) != 3 {
		t.Fatalf("ioSeq=%d, want 3", u16(ack, 12))
	}

	_, _, handled, err = r.handle(wrappedMedia(0, 12, 0, "parity"), now)
	noErr(t, err)
	if !handled {
		t.Fatal("parity handled=false, want true")
	}
}

func TestReliableMediaConcurrentACK(t *testing.T) {
	var r reliableMedia
	r.enable()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			if _, err := r.ack(time.Now()); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	for i := 0; i < 1000; i++ {
		_, _, _, err := r.handle(wrappedMedia(uint16(i), 5, 0, "video"), time.Now())
		noErr(t, err)
	}
	wg.Wait()
}

func TestResendLoginFlag(t *testing.T) {
	c := DTLSConn{}
	for _, resend := range []bool{false, true} {
		b := c.msgAVLogin(magicAVLogin1, 570, 1, []byte{1, 2, 3, 4}, resend)
		if got := b[538] == 1; got != resend {
			t.Fatalf("resend=%v: b[538]=%d", resend, b[538])
		}
		if b[536] != 0 {
			t.Fatalf("resend=%v: b[536]=%d, want 0", resend, b[536])
		}
	}
}

func TestReliableMediaRejectsTruncatedFragments(t *testing.T) {
	var r reliableMedia
	r.enable()
	now := time.Now()
	p := wrappedMedia(0, 5, 8, "complete payload")
	for _, length := range []int{0, 1, 7, 15, 23, 43, len(p) - 1} {
		packets, _, _, err := r.handle(p[:length], now)
		noErr(t, err)
		if len(packets) != 0 {
			t.Fatalf("len %d: packets=%d, want 0", length, len(packets))
		}
	}
	if r.next != 0 {
		t.Fatalf("next=%d, want 0", r.next)
	}
	packets, _, _, err := r.handle(p, now)
	noErr(t, err)
	if len(packets) != 1 {
		t.Fatalf("packets=%d, want 1", len(packets))
	}
}

func TestReliableMediaDisabled(t *testing.T) {
	var r reliableMedia
	packets, stats, handled, err := r.handle(wrappedMedia(0, 5, 8, "video"), time.Now())
	noErr(t, err)
	if handled || len(packets) != 0 || stats != nil {
		t.Fatalf("handled=%v packets=%d stats=%x, want false 0 nil", handled, len(packets), stats)
	}
	ack, err := r.ack(time.Now())
	noErr(t, err)
	if ack != nil {
		t.Fatalf("ack=%x, want nil", ack)
	}
}
