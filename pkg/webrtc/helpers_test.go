package webrtc

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/ice/v4"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
)

func TestCandidateHostPriority(t *testing.T) {
	for _, network := range []string{"udp", "tcp"} {
		t.Run(network, func(t *testing.T) {
			first := CandidateHostPriority(network, 1)
			second := CandidateHostPriority(network, 2)

			if got, want := first, second; got <= want {
				t.Fatalf("first = %v, want > %v", got, want)
			}
			if got := first - second; got != uint32(1<<8) {
				t.Fatalf("first-second = %v, want %v", got, uint32(1<<8))
			}
			if got := first & 0xFF; got != uint32(0xFF) {
				t.Fatalf("first&0xFF = %v, want %v", got, uint32(0xFF))
			}
			if got := second & 0xFF; got != uint32(0xFF) {
				t.Fatalf("second&0xFF = %v, want %v", got, uint32(0xFF))
			}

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
				if err != nil {
					t.Fatal(err)
				}
				if got, want := candidate.Priority(), first; got <= want {
					t.Fatalf("candidate.Priority() = %v, want > %v; %s", got, want, fmt.Sprintf("%s %s", network, address))
				}
				if want, got := candidate.Priority()>>24, first>>24; got != want {
					t.Fatalf("first>>24 = %v, want %v", got, want)
				}
				if network == "tcp" {
					if want, got := candidate.Priority()>>21, first>>21; got != want {
						t.Fatalf("first>>21 = %v, want %v", got, want)
					}
				}
			}
		})
	}

	if got, want := CandidateHostPriority("udp", 1), CandidateHostPriority("tcp", 1); got <= want {
		t.Fatalf("CandidateHostPriority(\"udp\", 1) = %v, want > %v", got, want)
	}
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

func TestUnmarshalICEServers(t *testing.T) {
	tests := []struct {
		name, data string
		want       []webrtc.ICEServer
	}{
		{
			name: "credentials",
			data: `[{"credential":"xxx","urls":"xxx","username":"xxx"},{"credential":null,"urls":"xxx","username":null}]`,
			want: []webrtc.ICEServer{
				{URLs: []string{"xxx"}, Username: "xxx", Credential: "xxx"},
				{URLs: []string{"xxx"}, Credential: ""},
			},
		},
		{
			name: "url_array",
			data: `[{"urls":"xxx"},{"urls":["yyy","zzz"]}]`,
			want: []webrtc.ICEServer{
				{URLs: []string{"xxx"}, Credential: ""},
				{URLs: []string{"yyy", "zzz"}, Credential: ""},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := UnmarshalICEServers([]byte(tt.data))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("servers = %+v, want %+v", got, tt.want)
			}
		})
	}
}
