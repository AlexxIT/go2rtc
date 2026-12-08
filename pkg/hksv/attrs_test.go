package hksv

import (
	"reflect"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
)

func TestRecordingAttrs(t *testing.T) {
	// Empty or malformed keeps the defaults (nil -> caller uses defaults).
	for _, bad := range []string{"", "1200", "axb", "1200x", "0x1600", "-1x10"} {
		if recordingAttrs(bad) != nil {
			t.Fatalf("Nil:  recordingAttrs(bad), bad")
		}
	}

	got := recordingAttrs("1200x1600")
	if want, got := 1, len(got); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
	if want, got := uint16(1200), got[0].Width; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := uint16(1600), got[0].Height; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestPortraitAdvertised(t *testing.T) {
	// The advertised TLV must actually carry the override, not the default.
	portrait := camera.NewHKSVAccessory("m", "mo", "n", "-", "1", camera.DefaultOperatingState, recordingAttrs("1200x1600")...)
	def := camera.NewHKSVAccessory("m", "mo", "n", "-", "1", camera.DefaultOperatingState)

	var pVal, dVal string
	for _, svc := range portrait.Services {
		for _, ch := range svc.Characters {
			if ch.Type == camera.TypeSupportedVideoRecordingConfiguration {
				pVal, _ = ch.Value.(string)
			}
		}
	}
	for _, svc := range def.Services {
		for _, ch := range svc.Characters {
			if ch.Type == camera.TypeSupportedVideoRecordingConfiguration {
				dVal, _ = ch.Value.(string)
			}
		}
	}

	if len(pVal) == 0 {
		t.Fatalf("NotEmpty:  pVal")
	}
	if want, got := dVal, pVal; reflect.DeepEqual(got, want) {
		t.Fatalf("NotEqual: got %#v, want %#v (%v)", got, want, "override must change the advertised configuration")
	}
}
