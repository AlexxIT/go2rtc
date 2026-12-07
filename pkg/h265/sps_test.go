package h265

import (
	"encoding/base64"
	"testing"
)

func TestDecodeSPS(t *testing.T) {
	s := "QgEBAWAAAAMAAAMAAAMAAAMAmaAAoAgBaH+KrTuiS7/8AAQABbAgApMuADN/mAE="
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	sps := DecodeSPS(b)
	if got := sps; got == nil {
		t.Fatalf("sps = %v, want non-nil", got)
	}
	if got := sps.Width(); got != uint16(5120) {
		t.Fatalf("sps.Width() = %v, want %v", got, uint16(5120))
	}
	if got := sps.Height(); got != uint16(1440) {
		t.Fatalf("sps.Height() = %v, want %v", got, uint16(1440))
	}
}

func TestDecodeSPS2(t *testing.T) {
	s := "QgEBIUAAAAMAkAAAAwAAAwCWoAUCAWlnpbkShc1AQIC4QAAAAwBAAAAFFEn/eEAOpgAV+V8IBBA="
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	sps := DecodeSPS(b)
	if got := sps; got == nil {
		t.Fatalf("sps = %v, want non-nil", got)
	}
	if got := sps.Width(); got != uint16(640) {
		t.Fatalf("sps.Width() = %v, want %v", got, uint16(640))
	}
	if got := sps.Height(); got != uint16(360) {
		t.Fatalf("sps.Height() = %v, want %v", got, uint16(360))
	}
}
