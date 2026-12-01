package stream

import (
	"math"
	"testing"
)

func TestClockUnwrapAndReorder(t *testing.T) {
	var clock Clock
	for _, step := range []struct {
		timestamp uint32
		want      int64
	}{
		{math.MaxUint32 - 3, 0},
		{8, 12},
		{math.MaxUint32, 3},
		{11, 15},
	} {
		if got, err := clock.Unwrap(step.timestamp); err != nil || got != step.want {
			t.Fatalf("timestamp %d produced %d, want %d: %v", step.timestamp, got, step.want, err)
		}
	}
	if _, err := clock.Unwrap(11 + 1<<31); err == nil {
		t.Fatal("half-cycle jump must be resolved by the producer")
	}
	if got, err := clock.Unwrap(15); err != nil || got != 19 {
		t.Fatalf("ambiguous timestamp changed clock state: %d, %v", got, err)
	}
}
