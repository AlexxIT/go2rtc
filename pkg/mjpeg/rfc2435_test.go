package mjpeg

import (
	"testing"
)

func TestRFC2435(t *testing.T) {
	lqt, cqt := MakeTables(71)
	if got := lqt[0]; got != byte(9) {
		t.Fatalf("lqt[0] = %v, want %v", got, byte(9))
	}
	if got := cqt[0]; got != byte(10) {
		t.Fatalf("cqt[0] = %v, want %v", got, byte(10))
	}
}
