package transcode

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestMatchMedia(t *testing.T) {
	mono := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000, PayloadType: 8}
	stereo := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000, Channels: 2}
	pcm := &core.Codec{Name: core.CodecPCML, ClockRate: 16000}
	opus := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}

	for _, tt := range []struct {
		name   string
		inputs []*core.Codec
		allow  bool
		want   *core.Codec
	}{
		{"copy", []*core.Codec{mono}, false, mono},
		{"conversion disabled", []*core.Codec{pcm}, false, nil},
		{"conversion", []*core.Codec{pcm}, true, pcm},
		{"prefer copy", []*core.Codec{pcm, mono}, true, mono},
		{"implicit mono is not stereo", []*core.Codec{stereo, mono}, true, mono},
		{"downmix", []*core.Codec{stereo}, true, stereo},
		{"unsupported", []*core.Codec{opus}, true, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: tt.inputs}
			dst := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: []*core.Codec{mono}, AllowTranscode: tt.allow}
			var wantDst *core.Codec
			if tt.want != nil {
				wantDst = mono
			}
			a, b := MatchMedia(src, dst)
			if a != tt.want || b != wantDst {
				t.Fatalf("forward = %v, %v; want %v, %v", a, b, tt.want, wantDst)
			}
			// Backchannel matching reverses the arguments, not the direction
			// of conversion. Both results must refer to the advertised codecs.
			b, a = MatchMedia(dst, src)
			if a != tt.want || b != wantDst {
				t.Fatalf("backchannel = %v, %v; want %v, %v", b, a, wantDst, tt.want)
			}
		})
	}
}

func TestMatchMediaProbe(t *testing.T) {
	// A microphone probe asks for a capability, not a concrete input
	// format. Preserve the existing ANY/ALL and unspecified-rate matches.
	codec := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}
	dst := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: []*core.Codec{codec}, AllowTranscode: true}
	for _, name := range []string{core.CodecAny, core.CodecAll, core.CodecPCMA} {
		query := &core.Codec{Name: name}
		src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{query}}
		if a, b := MatchMedia(dst, src); a != codec || b != query {
			t.Fatalf("probe %s: got %v, %v", name, a, b)
		}
	}
}

func TestMatchCodec(t *testing.T) {
	pcmu := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000, PayloadType: 0}
	pcm := &core.Codec{Name: core.CodecPCM, ClockRate: 16000}
	media := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: []*core.Codec{pcmu}}
	if got := MatchCodec(media, pcm); got != nil {
		t.Fatalf("copy-only match = %v", got)
	}
	// Reconnect may select a different output format only when allowed.
	media.AllowTranscode = true
	if got := MatchCodec(media, pcm); got != pcmu {
		t.Fatalf("match = %v, want %v", got, pcmu)
	}
	// Opting in on a receive-only media must not enable conversion.
	media.Direction = core.DirectionRecvonly
	if got := MatchCodec(media, pcm); got != nil {
		t.Fatalf("recvonly match = %v", got)
	}
}
