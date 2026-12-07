//go:build !race

package mjpeg

import "testing"

// Full-size JPEG encoding and decoding are expensive with the race detector.
// Keep these integration-size cases in normal test runs; rtp_test.go covers
// the same size boundaries on much smaller images in all builds.
func TestTranscodeLarge(t *testing.T) {
	testTranscode(t, []transcodeCase{
		{"standard", 1920, 1080, 1920, 1080},
		{"unaligned_width_1", 641, 480, 641, 480},
		{"unaligned_width_2", 642, 480, 642, 480},
		{"unaligned_width_3", 643, 480, 643, 480},
		{"unaligned_height", 640, 481, 640, 481},
		{"unaligned_both", 641, 483, 641, 483},
		{"max_size", 2040, 2040, 2040, 2040},
		{"over_max_width", 2041, 480, 2040, 480},
		{"over_max_height", 640, 2041, 640, 2040},
		{"large", 2560, 1440, 2040, 1440},
		{"large_both", 2560, 2160, 2040, 2040},
	})
}

func TestRTPPayLarge(t *testing.T) {
	testRTPPay(t, []rtpPayCase{
		{"standard", 640, 480, 80, 60},
		{"unaligned_width", 647, 480, 80, 60},
		{"unaligned_height", 640, 487, 80, 60},
		{"unaligned_both", 647, 487, 80, 60},
		{"next_block", 648, 488, 81, 61},
		{"max_size", 2040, 2040, 255, 255},
		{"large", 2560, 1440, 255, 180},
	})
}
