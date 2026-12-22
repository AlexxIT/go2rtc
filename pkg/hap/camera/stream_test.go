package camera

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/hap"
	"github.com/stretchr/testify/require"
)

// Supported video configuration of the second stream service of an Aqara G4
// doorbell (via its repeater): 1280x720 and smaller, no 1920x1080.
const aqaraG4Service2 = "AXoBAQACDgEBAQIBAAAAAgECAwEAAwsBAgAFAgLQAgMBHgAAAwsBAoACAgJoAQMBHgAAAwsBAuABAgIOAQMBHgAAAwsBAkABAgK0AAMBHgAAAwsBAoACAgLgAQMBHgAAAwsBAuABAgJoAQMBHgAAAwsBAkABAgLwAAMBHg=="

func TestFitVideo(t *testing.T) {
	s := &Stream{service: &hap.Service{Characters: []*hap.Character{
		{Type: TypeSupportedVideoStreamConfiguration, Format: hap.FormatTLV8, Value: aqaraG4Service2},
	}}}

	fit := func(w, h uint16) VideoCodecAttributes {
		codec := &VideoCodecConfiguration{VideoAttrs: []VideoCodecAttributes{{Width: w, Height: h, Framerate: 30}}}
		s.fitVideo(codec)
		return codec.VideoAttrs[0]
	}

	// not offered by this service: the largest one that is
	require.Equal(t, VideoCodecAttributes{Width: 1280, Height: 720, Framerate: 30}, fit(1920, 1080))
	// offered: unchanged
	require.Equal(t, VideoCodecAttributes{Width: 640, Height: 360, Framerate: 30}, fit(640, 360))
	// smaller than anything offered: unchanged, the camera decides
	require.Equal(t, VideoCodecAttributes{Width: 160, Height: 90, Framerate: 30}, fit(160, 90))

	// a service without the characteristic: unchanged
	s.service = &hap.Service{}
	require.Equal(t, VideoCodecAttributes{Width: 1920, Height: 1080, Framerate: 30}, fit(1920, 1080))
}
