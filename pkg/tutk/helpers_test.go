package tutk

import (
	"bytes"
	"testing"
)

// TestHLRoundTrip checks the Wyze "HL" control-message framing used by every
// K-command (auth, control channel, resolution).
func TestHLRoundTrip(t *testing.T) {
	payload := []byte(`{"cameraInfo":{}}`)
	msg := HL(10000, payload)

	if got := string(msg[:2]); got != "HL" {
		t.Fatalf("msg[:2] = %q, want %q", got, "HL")
	}
	if msg[2] != 5 {
		t.Fatalf("version = %d, want 5", msg[2])
	}

	cmdID, gotPayload, ok := ParseHL(msg)
	if !ok {
		t.Fatal("ParseHL(msg) ok = false, want true")
	}
	if cmdID != 10000 {
		t.Fatalf("cmdID = %d, want 10000", cmdID)
	}
	if !bytes.Equal(gotPayload, payload) {
		t.Fatalf("payload = %q, want %q", gotPayload, payload)
	}
}

func TestParseHL_Invalid(t *testing.T) {
	if _, _, ok := ParseHL([]byte("XX")); ok {
		t.Fatal(`ParseHL("XX") ok = true, want false`)
	}
	if _, _, ok := ParseHL(nil); ok {
		t.Fatal("ParseHL(nil) ok = true, want false")
	}
}

// TestFindHL locates an HL message embedded after an outer header, which is how
// responses arrive inside IOCtrl/channel envelopes.
func TestFindHL(t *testing.T) {
	inner := HL(10001, []byte("body"))
	wrapped := append(make([]byte, 32), inner...)

	found := FindHL(wrapped, 16)
	if found == nil {
		t.Fatal("FindHL(wrapped, 16) = nil, want message")
	}

	cmdID, payload, ok := ParseHL(found)
	if !ok {
		t.Fatal("ParseHL(found) ok = false, want true")
	}
	if cmdID != 10001 {
		t.Fatalf("cmdID = %d, want 10001", cmdID)
	}
	if string(payload) != "body" {
		t.Fatalf("payload = %q, want %q", payload, "body")
	}

	if got := FindHL([]byte("no header here"), 0); got != nil {
		t.Fatalf("FindHL(no header) = %x, want nil", got)
	}
}
