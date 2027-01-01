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
	if w, h := sps.Size(); w != 2560 || h != 1920 {
		t.Fatalf("sps.Size() = %dx%d, want 2560x1920", w, h)
	}

	s = "R00AKZmgHgCJ+WEAAAMD6AAATiCE" // Sonoff
	b, err = base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	sps = DecodeSPS(b)
	if w, h := sps.Size(); w != 1920 || h != 1080 {
		t.Fatalf("sps.Size() = %dx%d, want 1920x1080", w, h)
	}

	s = "Z01AMqaAKAC1kAA=" // Dahua
	b, err = base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	sps = DecodeSPS(b)
	if w, h := sps.Size(); w != 2560 || h != 1440 {
		t.Fatalf("sps.Size() = %dx%d, want 2560x1440", w, h)
	}

	s = "Z2QAM6wVFKAoAPGQ" // Reolink
	b, err = base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	sps = DecodeSPS(b)
	if w, h := sps.Size(); w != 2560 || h != 1920 {
		t.Fatalf("sps.Size() = %dx%d, want 2560x1920", w, h)
	}

	s = "Z2QAKKwa0AoAt03AQEBQAAADABAAAAMB6PFCKg==" // TP-Link
	b, err = base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	sps = DecodeSPS(b)
	if w, h := sps.Size(); w != 1280 || h != 720 {
		t.Fatalf("sps.Size() = %dx%d, want 1280x720", w, h)
	}

	s = "Z2QAFqwa0BQF/yzcBAQFAAADAAEAAAMAHo8UIqA=" // TP-Link sub
	b, err = base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	sps = DecodeSPS(b)
	if w, h := sps.Size(); w != 640 || h != 360 {
		t.Fatalf("sps.Size() = %dx%d, want 640x360", w, h)
	}
}

func TestDecodeSPS2(t *testing.T) {
	s := "6764001fad84010c20086100430802184010c200843b50740932"
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	sps := DecodeSPS(b)
	if w, h := sps.Size(); w != 928 || h != 576 {
		t.Fatalf("sps.Size() = %dx%d, want 928x576", w, h)
	}

	s = "Z2QAHq2EAQwgCGEAQwgCGEAQwgCEO1BQF/yzcBAQFAAAD6AAAXcCEA==" // unknown
	b, err = base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	sps = DecodeSPS(b)
	if w, h := sps.Size(); w != 640 || h != 360 {
		t.Fatalf("sps.Size() = %dx%d, want 640x360", w, h)
	}
}
