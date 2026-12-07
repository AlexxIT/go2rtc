package webrtc

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/ice/v4"
	"github.com/pion/sdp/v3"
	"github.com/stretchr/testify/require"
)

func TestCandidateHostPriority(t *testing.T) {
	for _, network := range []string{"udp", "tcp"} {
		t.Run(network, func(t *testing.T) {
			first := CandidateHostPriority(network, 1)
			second := CandidateHostPriority(network, 2)

			require.Greater(t, first, second)
			require.Equal(t, uint32(1<<8), first-second)
			require.Equal(t, uint32(0xFF), first&0xFF)
			require.Equal(t, uint32(0xFF), second&0xFF)

			// Compare with Pion's actual host candidate priorities, not
			// hardcoded values that may change in a future ICE release.
			for _, address := range []string{"192.0.2.1", "2001:db8::1", "fd00::1"} {
				config := &ice.CandidateHostConfig{
					Network:   network,
					Address:   address,
					Port:      8555,
					Component: ice.ComponentRTP,
				}
				if network == "tcp" {
					config.TCPType = ice.TCPTypePassive
				}

				candidate, err := ice.NewCandidateHost(config)
				require.NoError(t, err)
				require.Greater(t, candidate.Priority(), first, "%s %s", network, address)
				require.Equal(t, candidate.Priority()>>24, first>>24)
				if network == "tcp" {
					require.Equal(t, candidate.Priority()>>21, first>>21)
				}
			}
		})
	}

	require.Greater(t, CandidateHostPriority("udp", 1), CandidateHostPriority("tcp", 1))
}

func TestSendRecvFiltersNonMediaCodecs(t *testing.T) {
	md := &sdp.MediaDescription{
		MediaName: sdp.MediaName{Media: "audio", Formats: []string{"111", "126"}},
		Attributes: []sdp.Attribute{
			{Key: "sendrecv"},
			{Key: "mid", Value: "0"},
			{Key: "rtpmap", Value: "111 opus/48000/2"},
			{Key: "rtpmap", Value: "126 telephone-event/8000"},
		},
	}
	medias := UnmarshalMedias([]*sdp.MediaDescription{md})
	if len(medias) != 2 {
		t.Fatalf("got %d medias, want 2", len(medias))
	}
	for _, media := range medias {
		if len(media.Codecs) != 1 || media.Codecs[0].Name != core.CodecOpus {
			t.Fatalf("unexpected codecs: %v", media.Codecs)
		}
	}
}
