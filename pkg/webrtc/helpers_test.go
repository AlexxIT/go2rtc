package webrtc

import (
	"testing"

	"github.com/pion/ice/v4"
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
