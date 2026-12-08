package hksv

import (
	"github.com/rs/zerolog"
	"testing"
	"time"
)

func TestOversizedGOPWaitsForKeyframe(t *testing.T) {
	c := NewHKSVConsumer(zerolog.Nop(), "test")
	c.start = true
	c.fragBuf = make([]byte, maxGOPBytes)
	c.appendPayload([]byte{1})
	if c.start || len(c.fragBuf) != 0 {
		t.Fatal("oversized GOP was retained")
	}
}

func TestPrebufferEvictsOldAndLargeFragments(t *testing.T) {
	c := NewHKSVConsumer(zerolog.Nop(), "test")
	c.prebuffer = 4 * time.Second
	now := time.Now()
	c.bufferFragment([]byte{1}, now)
	c.bufferFragment([]byte{2}, now.Add(5*time.Second))
	if len(c.preroll) != 1 || c.preroll[0].data[0] != 2 {
		t.Fatal("expired GOP not evicted")
	}
	large := make([]byte, maxPrebufferBytes/2+1)
	c.bufferFragment(large, now.Add(6*time.Second))
	c.bufferFragment(large, now.Add(7*time.Second))
	if len(c.preroll) != 1 || c.prerollBytes != len(large) {
		t.Fatal("byte ceiling not enforced")
	}
}

func TestBufferedFragmentSentAfterInitialization(t *testing.T) {
	acc, ctrl := newTestSessionPair(t)
	c := NewHKSVConsumer(zerolog.Nop(), "test")
	t.Cleanup(func() { _ = c.Stop() })
	c.prebuffer = 4 * time.Second
	c.initData = []byte("init")
	close(c.initDone)
	c.bufferFragment([]byte("previous GOP"), time.Now())
	done := make(chan error, 1)
	go func() { done <- c.Activate(acc, 1) }()
	for _, want := range []string{"init", "previous GOP"} {
		m, err := ctrl.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		packet := m.Body["packets"].([]any)[0].(map[string]any)
		if string(packet["data"].([]byte)) != want {
			t.Fatalf("unexpected fragment: %v", packet)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
