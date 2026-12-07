package h264

import (
	"encoding/base64"
	"encoding/hex"
	"testing"
)

func TestDecodeSPS(t *testing.T) {
	s := "Z0IAMukAUAHjQgAAB9IAAOqcCAA=" // Amcrest AD410
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	sps := DecodeSPS(b)
	if got := sps.Width(); got != uint16(2560) {
		t.Fatalf("sps.Width() = %v, want %v", got, uint16(2560))
	}
	if got := sps.Height(); got != uint16(1920) {
		t.Fatalf("sps.Height() = %v, want %v", got, uint16(1920))
	}

	s = "R00AKZmgHgCJ+WEAAAMD6AAATiCE" // Sonoff
	b, err = base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	sps = DecodeSPS(b)
	if got := sps.Width(); got != uint16(1920) {
		t.Fatalf("sps.Width() = %v, want %v", got, uint16(1920))
	}
	if got := sps.Height(); got != uint16(1080) {
		t.Fatalf("sps.Height() = %v, want %v", got, uint16(1080))
	}

	s = "Z01AMqaAKAC1kAA=" // Dahua
	b, err = base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	sps = DecodeSPS(b)
	if got := sps.Width(); got != uint16(2560) {
		t.Fatalf("sps.Width() = %v, want %v", got, uint16(2560))
	}
	if got := sps.Height(); got != uint16(1440) {
		t.Fatalf("sps.Height() = %v, want %v", got, uint16(1440))
	}

	s = "Z2QAM6wVFKAoAPGQ" // Reolink
	b, err = base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	sps = DecodeSPS(b)
	if got := sps.Width(); got != uint16(2560) {
		t.Fatalf("sps.Width() = %v, want %v", got, uint16(2560))
	}
	if got := sps.Height(); got != uint16(1920) {
		t.Fatalf("sps.Height() = %v, want %v", got, uint16(1920))
	}

	s = "Z2QAKKwa0AoAt03AQEBQAAADABAAAAMB6PFCKg==" // TP-Link
	b, err = base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	sps = DecodeSPS(b)
	if got := sps.Width(); got != uint16(1280) {
		t.Fatalf("sps.Width() = %v, want %v", got, uint16(1280))
	}
	if got := sps.Height(); got != uint16(720) {
		t.Fatalf("sps.Height() = %v, want %v", got, uint16(720))
	}

	s = "Z2QAFqwa0BQF/yzcBAQFAAADAAEAAAMAHo8UIqA=" // TP-Link sub
	b, err = base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	sps = DecodeSPS(b)
	if got := sps.Width(); got != uint16(640) {
		t.Fatalf("sps.Width() = %v, want %v", got, uint16(640))
	}
	if got := sps.Height(); got != uint16(360) {
		t.Fatalf("sps.Height() = %v, want %v", got, uint16(360))
	}
}

func TestDecodeSPS2(t *testing.T) {
	s := "6764001fad84010c20086100430802184010c200843b50740932"
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	sps := DecodeSPS(b)
	if got := sps.Width(); got != uint16(928) {
		t.Fatalf("sps.Width() = %v, want %v", got, uint16(928))
	}
	if got := sps.Height(); got != uint16(576) {
		t.Fatalf("sps.Height() = %v, want %v", got, uint16(576))
	}

	s = "Z2QAHq2EAQwgCGEAQwgCGEAQwgCEO1BQF/yzcBAQFAAAD6AAAXcCEA==" // unknown
	b, err = base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	sps = DecodeSPS(b)
	if got := sps.Width(); got != uint16(640) {
		t.Fatalf("sps.Width() = %v, want %v", got, uint16(640))
	}
	if got := sps.Height(); got != uint16(360) {
		t.Fatalf("sps.Height() = %v, want %v", got, uint16(360))
	}
}
