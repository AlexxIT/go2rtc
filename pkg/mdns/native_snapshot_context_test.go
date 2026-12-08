package mdns

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSnapshotDiscoveryHonorsDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	started := time.Now()
	err := QueryOrDiscoveryContext(ctx, "127.0.0.254", ServiceHAP, func(*ServiceEntry) bool { return false })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("discovery lost deadline: %v", err)
	}
	if time.Since(started) > time.Second {
		t.Fatal("discovery outlived canceled request")
	}
}
