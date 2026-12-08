package homekit

import (
	"bytes"
	"sync/atomic"
	"testing"
	"time"
)

func TestHomeKitSnapshotCacheReusesSize(t *testing.T) {
	var calls atomic.Int32
	p := &go2rtcSnapshotProvider{render: func(name string, size snapshotSize, frame []byte) ([]byte, error) {
		calls.Add(1)
		return []byte{byte(size.width), byte(len(frame))}, nil
	}}
	a, err := p.GetSnapshotFromH264("camera", 320, 180, []byte{1, 2, 3})
	if err != nil || len(a) != 2 || a[1] != 3 {
		t.Fatalf("snapshot: %v %v", a, err)
	}
	b, err := p.GetSnapshot("camera", 320, 180)
	if err != nil || !bytes.Equal(a, b) || calls.Load() != 1 {
		t.Fatalf("cache miss: %v %v renders=%d", b, err, calls.Load())
	}
	if _, err := p.GetSnapshot("camera", 640, 360); err != nil || calls.Load() != 2 {
		t.Fatalf("wrong size cache reuse: %v renders=%d", err, calls.Load())
	}
}

func TestHomeKitSnapshotCoalescesSlowCapture(t *testing.T) {
	started := make(chan struct{})
	unblock := make(chan struct{})

	var calls atomic.Int32
	p := &go2rtcSnapshotProvider{render: func(string, snapshotSize, []byte) ([]byte, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-unblock
		return []byte{1}, nil
	}}
	result := make(chan error, 1)
	go func() { _, err := p.GetSnapshot("camera", 320, 180); result <- err }()
	<-started
	if _, err := p.GetSnapshot("camera", 640, 360); err == nil {
		t.Fatal("parallel request for another size started a second capture")
	}
	// A cold camera often needs more than the old 900ms request budget.
	select {
	case err := <-result:
		close(unblock)
		t.Fatalf("snapshot abandoned before capture finished: %v", err)
	case <-time.After(1100 * time.Millisecond):
	}
	close(unblock)
	if err := <-result; err != nil || calls.Load() != 1 {
		t.Fatalf("slow capture: %v renders=%d", err, calls.Load())
	}
}
