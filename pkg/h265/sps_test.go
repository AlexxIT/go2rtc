package h265

import (
	"encoding/base64"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/bits"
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
	if w, h := sps.Size(); w != 5120 || h != 1440 {
		t.Fatalf("sps.Size() = %dx%d, want 5120x1440", w, h)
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
	if w, h := sps.Size(); w != 640 || h != 360 {
		t.Fatalf("sps.Size() = %dx%d, want 640x360", w, h)
	}
}

func TestDecodeSPSProfiles(t *testing.T) {
	// SPS NAL units from libx265 at 320x240, verified with ffprobe.
	for _, tt := range []struct {
		name    string
		sps     string
		profile uint8
	}{
		{"Main", "QgEBAWAAAAMAkAAAAwAAAwA8oAoIDxZZWaSTK8BaAgAAAwACAAADAAIQ", 1},
		{"Main 10", "QgEBAiAAAAMAkAAAAwAAAwA8oAoIDxNllZpJMrwFoCAAAAMAIAAAAwAh", 2},
		{"Range Extensions", "QgEBBAgAAAMAnAgAAAMAADyQAUEB4myys0kmV4C0BAAAAwAEAAADAAQg", 4},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b, err := base64.StdEncoding.DecodeString(tt.sps)
			if err != nil {
				t.Fatal(err)
			}

			s := DecodeSPS(b)
			if s == nil {
				t.Fatal("missing SPS")
			}
			w, h := s.Size()
			if s.general_profile_idc != tt.profile || w != 320 || h != 240 {
				t.Fatalf("profile=%d, size=%dx%d", s.general_profile_idc, w, h)
			}
		})
	}
}

func TestProfileTierLevel(t *testing.T) {
	// One sub-layer with a Main 10 profile and an explicit level.
	// The byte after profile_tier_level must remain unread.
	r := bits.NewReader([]byte{
		1, 0x60, 0, 0, 0, 0x90, 0, 0, 0, 0, 0, 60, // general profile and level
		0xc0, 0, // sub-layer flags and reserved bits
		2, 0x20, 0, 0, 0, 0x90, 0, 0, 0, 0, 0, 30, // sub-layer profile and level
		0xab,
	})
	s := &SPS{sps_max_sub_layers_minus1: 1}
	s.profile_tier_level(r)
	if got := r.ReadUint8(); r.EOF || got != 0xab {
		t.Fatalf("next byte = %02x, want ab", got)
	}
}
