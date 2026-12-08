package camera

import (
	"slices"
	"testing"
)

func TestRecordingLinksMotionAndTransport(t *testing.T) {
	for _, a := range []struct{ doorbell bool }{{false}, {true}} {
		acc := NewHKSVAccessory("Test", "Camera", "Test", "1", "1", DefaultOperatingState)
		if a.doorbell {
			acc = NewHKSVDoorbellAccessory("Test", "Camera", "Test", "1", "1", DefaultOperatingState)
		}
		recording := acc.GetService("204")
		for _, service := range []string{"85", "129"} {
			link := acc.GetService(service)
			if link == nil || !slices.Contains(recording.Linked, int(link.IID)) {
				t.Fatalf("service %s not linked", service)
			}
		}
		var audio SupportedAudioRecordingConfiguration
		if err := recording.GetCharacter(TypeSupportedAudioRecordingConfiguration).ReadTLV8(&audio); err != nil {
			t.Fatal(err)
		}
	}
}
