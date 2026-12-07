package wav

import (
	"testing"
)

func TestBackchannelInvalidAudioNumbers(t *testing.T) {
	for _, audio := range []string{
		"s16le/-1", "alaw/-1", "alaw/4294967296", "alaw/abc",
		"s16le/48000/-1", "s16le/48000/256", "s16le/48000/abc",
		"s16le/0", "s16le/4294967295",
	} {
		_, err := NewBackchannel(nil, audio)
		if (err) == nil {
			t.Fatalf("expected an error from err; %v", audio)
		}
	}
}
