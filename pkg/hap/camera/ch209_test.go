package camera

import (
	"encoding/hex"
	"reflect"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/hap/tlv8"
)

// Captured from a real HomeKit Home Hub's SelectedCameraRecordingConfiguration
// write (ch209) during a live pairing session. VideoConfig/AudioConfig arrive
// as the chosen config's fields directly - no CodecConfigs array wrapper -
// which is what this test guards against regressing.
func TestSelectedCameraRecordingConfiguration_RealHubPayload(t *testing.T) {
	raw, err := hex.DecodeString(
		"011d0104a00f000002080100000000000000030b01010002060104a00f0000" +
			"022401010002120101010201020304d00700000404a00f0000030b01028007" +
			"0202380403011e0314010100020f010101020100030102040420000000",
	)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	var sel SelectedCameraRecordingConfiguration
	if err := tlv8.Unmarshal(raw, &sel); err != nil {
		t.Fatalf("NoError: %v", err)
	}

	if want, got := int64(4000), int64(sel.GeneralConfig.PrebufferLength); got != want {
		t.Fatalf("EqualValues: got %#v, want %#v", got, want)
	}
	if want, got := int64(1), int64(sel.GeneralConfig.EventTriggerOptions); got != want {
		t.Fatalf("EqualValues: got %#v, want %#v", got, want)
	}
	if want, got := int64(4000), int64(sel.GeneralConfig.MediaContainerConfigurations.MediaContainerParameters.FragmentLength); got != want {
		t.Fatalf("EqualValues: got %#v, want %#v", got, want)
	}

	if want, got := int64(VideoCodecTypeH264), int64(sel.VideoConfig.CodecType); got != want {
		t.Fatalf("EqualValues: got %#v, want %#v", got, want)
	}
	if want, got := []byte{1}, sel.VideoConfig.CodecParams.ProfileID; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := []byte{2}, sel.VideoConfig.CodecParams.Level; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := []uint32{2000}, sel.VideoConfig.CodecParams.Bitrate; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := []uint32{4000}, sel.VideoConfig.CodecParams.IFrameInterval; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := 1, len(sel.VideoConfig.CodecAttrs); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
	if want, got := int64(1920), int64(sel.VideoConfig.CodecAttrs[0].Width); got != want {
		t.Fatalf("EqualValues: got %#v, want %#v", got, want)
	}
	if want, got := int64(1080), int64(sel.VideoConfig.CodecAttrs[0].Height); got != want {
		t.Fatalf("EqualValues: got %#v, want %#v", got, want)
	}
	if want, got := int64(30), int64(sel.VideoConfig.CodecAttrs[0].Framerate); got != want {
		t.Fatalf("EqualValues: got %#v, want %#v", got, want)
	}

	if want, got := int64(AudioRecordingCodecTypeAACLC), int64(sel.AudioConfig.CodecType); got != want {
		t.Fatalf("EqualValues: got %#v, want %#v", got, want)
	}
	if want, got := 1, len(sel.AudioConfig.CodecParams); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
	if want, got := int64(1), int64(sel.AudioConfig.CodecParams[0].Channels); got != want {
		t.Fatalf("EqualValues: got %#v, want %#v", got, want)
	}
}
