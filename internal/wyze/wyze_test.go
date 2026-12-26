package wyze

import (
	"testing"

	"github.com/AlexxIT/go2rtc/internal/streams"
)

func TestDialErrorReturnsUntypedNilProducer(t *testing.T) {
	Init()

	prod, err := streams.GetProducer("wyze://127.0.0.1")
	if err == nil {
		_ = prod.Stop()
		t.Fatal("expected dial error for incomplete wyze URL")
	}
	if prod != nil {
		t.Fatalf("expected untyped nil producer on error, got %T", prod)
	}
}
