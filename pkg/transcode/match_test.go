package transcode

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/aac"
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

func TestMatchMediaConversionPriority(t *testing.T) {
	pcml := &core.Codec{Name: core.CodecPCML, ClockRate: 16000, Channels: 1}
	pcm := &core.Codec{Name: core.CodecPCM, ClockRate: 16000, PayloadType: 103}
	pcm48 := &core.Codec{Name: core.CodecPCM, ClockRate: 48000, PayloadType: 104}
	pcmu48 := &core.Codec{Name: core.CodecPCMU, ClockRate: 48000, PayloadType: 108}
	pcmu16 := &core.Codec{Name: core.CodecPCMU, ClockRate: 16000, PayloadType: 107}
	pcma16 := &core.Codec{Name: core.CodecPCMA, ClockRate: 16000, PayloadType: 105}
	pcmlStereo := &core.Codec{Name: core.CodecPCML, ClockRate: 16000, Channels: 2}
	pcmStereo := &core.Codec{Name: core.CodecPCM, ClockRate: 16000, Channels: 2}
	pcmStereo96 := &core.Codec{Name: core.CodecPCM, ClockRate: 96000, Channels: 2}

	for _, tt := range []struct {
		name    string
		src     *core.Codec
		outputs []*core.Codec
		want    *core.Codec
	}{
		{"copy first", pcml, []*core.Codec{pcmu48, pcm, pcml}, pcml},
		// Camera SDP may list G.711 before linear PCM, even at a higher rate.
		{"lossless byte order", pcml, []*core.Codec{pcmu48, pcmu16, pcma16, pcm}, pcm},
		{"reverse byte order", pcm, []*core.Codec{pcmu48, pcmu16, pcml}, pcml},
		{"lossless and same rate", pcml, []*core.Codec{pcmu16, pcm48, pcm}, pcm},
		{"lossless before resampling cost", pcml, []*core.Codec{pcmu16, pcm48}, pcm48},
		{"preserve rate", pcml, []*core.Codec{pcmu48, pcmu16}, pcmu16},
		// Decoding G.711 to PCM avoids additional lossy encoding.
		{"G711 to PCM", pcmu16, []*core.Codec{pcm, pcmu48, pcma16}, pcm},
		{"G711 to PCM instead of upsampling", pcmu16, []*core.Codec{pcm, pcmu48}, pcm},
		{"prefer advertised order on ties", pcml, []*core.Codec{pcmu48, pcma16, pcmu16}, pcma16},
		{"resampling fallback", pcml, []*core.Codec{pcmu48}, pcmu48},
		{"preserve stereo", pcmlStereo, []*core.Codec{pcmStereo}, pcmStereo},
		{"stereo resampling", pcmlStereo, []*core.Codec{pcmStereo96}, pcmStereo96},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{tt.src}}
			dst := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: tt.outputs, AllowTranscode: true}
			var wantSrc *core.Codec
			if tt.want != nil {
				wantSrc = tt.src
			}
			// Both stream directions and reconnect must use the same priorities.
			if a, b := MatchMedia(src, dst); a != wantSrc || b != tt.want {
				t.Fatalf("forward = %v, %v; want %v, %v", a, b, wantSrc, tt.want)
			}
			if a, b := MatchMedia(dst, src); a != tt.want || b != wantSrc {
				t.Fatalf("backchannel = %v, %v; want %v, %v", a, b, tt.want, wantSrc)
			}
			if got := MatchCodec(dst, tt.src); got != tt.want {
				t.Fatalf("reconnect = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMatchMediaFLAC(t *testing.T) {
	flac := &core.Codec{Name: core.CodecFLAC}
	aac := &core.Codec{Name: core.CodecAAC}
	opus := &core.Codec{Name: core.CodecOpus}
	pcm := &core.Codec{Name: core.CodecPCML, ClockRate: 16000}
	g711 := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}
	g722 := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	aacInput := &core.Codec{Name: core.CodecAAC, ClockRate: 16000}
	opusInput := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}
	nativeFLAC := &core.Codec{Name: core.CodecFLAC, ClockRate: 16000, Channels: 1}
	badRate := &core.Codec{Name: core.CodecPCML, ClockRate: 12345}

	for _, tt := range []struct {
		name             string
		inputs           []*core.Codec
		outputs          []*core.Codec
		allow            bool
		wantSrc, wantDst *core.Codec
	}{
		{"PCM to FLAC", []*core.Codec{pcm}, []*core.Codec{flac}, true, pcm, flac},
		{"G711 to FLAC", []*core.Codec{g711}, []*core.Codec{flac}, true, g711, flac},
		{"G722 to FLAC", []*core.Codec{g722}, []*core.Codec{flac}, true, g722, flac},
		{"prefer G722 over G711", []*core.Codec{g711, g722}, []*core.Codec{flac}, true, g722, flac},
		{"G722 and PCM tie", []*core.Codec{pcm, g722}, []*core.Codec{flac}, true, pcm, flac},
		{"prefer higher sample rate", []*core.Codec{g711, pcm}, []*core.Codec{flac}, true, pcm, flac},
		{"AAC copy wins", []*core.Codec{pcm, aacInput}, []*core.Codec{flac, aac}, true, aacInput, aac},
		{"Opus copy wins", []*core.Codec{pcm, opusInput}, []*core.Codec{flac, opus}, true, opusInput, opus},
		{"AAC requested", []*core.Codec{pcm}, []*core.Codec{aac}, true, pcm, aac},
		{"conversion disabled", []*core.Codec{pcm}, []*core.Codec{flac}, false, nil, nil},
		{"unsupported rate", []*core.Codec{badRate}, []*core.Codec{flac}, true, nil, nil},
		{"native FLAC not supported", []*core.Codec{nativeFLAC}, []*core.Codec{flac}, true, nil, nil},
		// RTSP and PCM backchannel do not offer an unspecified FLAC rate.
		{"concrete FLAC is copy only", []*core.Codec{pcm}, []*core.Codec{nativeFLAC}, true, nil, nil},
		{"concrete FLAC direct match", []*core.Codec{nativeFLAC}, []*core.Codec{nativeFLAC}, true, nativeFLAC, nativeFLAC},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: tt.inputs}
			dst := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: tt.outputs, AllowTranscode: tt.allow}
			if a, b := MatchMedia(src, dst); a != tt.wantSrc || b != tt.wantDst {
				t.Fatalf("got %v, %v; want %v, %v", a, b, tt.wantSrc, tt.wantDst)
			}
		})
	}
}

func TestMatchG722(t *testing.T) {
	wide := &core.Codec{Name: core.CodecG722, ClockRate: 8000, PayloadType: 9}
	narrow := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000, PayloadType: 8}
	linear := &core.Codec{Name: core.CodecPCML, ClockRate: 16000}
	alaw16 := &core.Codec{Name: core.CodecPCMA, ClockRate: 16000}
	for _, tt := range []struct {
		src     *core.Codec
		outputs []*core.Codec
		allow   bool
		want    *core.Codec
	}{
		{wide, []*core.Codec{narrow, wide}, true, wide},
		{narrow, []*core.Codec{wide, narrow}, true, narrow},
		{linear, []*core.Codec{narrow, wide}, true, wide},
		{wide, []*core.Codec{alaw16, linear}, true, linear},
		{wide, []*core.Codec{narrow}, true, narrow},
		{narrow, []*core.Codec{wide}, true, wide},
		{wide, []*core.Codec{narrow}, false, nil},
	} {
		src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{tt.src}}
		dst := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: tt.outputs, AllowTranscode: tt.allow}
		wantSrc := tt.src
		if tt.want == nil {
			wantSrc = nil
		}
		if a, b := MatchMedia(src, dst); a != wantSrc || b != tt.want {
			t.Fatalf("forward: %v, %v; want %v, %v", a, b, wantSrc, tt.want)
		}
		if a, b := MatchMedia(dst, src); a != tt.want || b != wantSrc {
			t.Fatalf("backchannel: %v, %v; want %v, %v", a, b, tt.want, wantSrc)
		}
		if got := MatchCodec(dst, tt.src); got != tt.want {
			t.Fatalf("reconnect: %v, want %v", got, tt.want)
		}
	}
}

func TestMatchBackchannelQuality(t *testing.T) {
	wide := &core.Codec{Name: core.CodecG722, ClockRate: 8000, PayloadType: 9}
	pcmu := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000}
	pcma := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000, PayloadType: 8}
	opus := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}
	pcm16 := &core.Codec{Name: core.CodecPCM, ClockRate: 16000, PayloadType: 103}
	pcm48 := &core.Codec{Name: core.CodecPCM, ClockRate: 48000, PayloadType: 104}

	// Some RTSP cameras advertise AAC without FMTP on the speaker track.
	aac8 := &core.Codec{Name: core.CodecAAC, ClockRate: 8000, PayloadType: 101}
	aac48 := &core.Codec{Name: core.CodecAAC, ClockRate: 48000, PayloadType: 100}
	aac16 := &core.Codec{Name: core.CodecAAC, ClockRate: 16000, PayloadType: 97}

	src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{opus, wide, pcmu, pcma}}
	for _, tt := range []struct {
		name    string
		outputs []*core.Codec
		want    *core.Codec
	}{
		{"prefer wideband over G711 copy", []*core.Codec{pcmu, pcma, pcm48, pcm16, aac8, aac48, aac16}, pcm16},
		{"prefer wideband AAC", []*core.Codec{aac8, aac48, aac16}, aac16},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dst := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: tt.outputs, AllowTranscode: true}
			if a, b := MatchMedia(dst, src); a != tt.want || b != wide {
				t.Fatalf("backchannel = %v -> %v; want %v -> %v", b, a, wide, tt.want)
			}
			if a, b := MatchMedia(src, dst); a != wide || b != tt.want {
				t.Fatalf("forward = %v -> %v; want %v -> %v", a, b, wide, tt.want)
			}
			if got := MatchCodec(dst, wide); got != tt.want {
				t.Fatalf("reconnect = %v; want %v", got, tt.want)
			}
		})
	}
}

func TestMatchScore(t *testing.T) {
	linear := &core.Codec{Name: core.CodecPCM, ClockRate: 16000}
	wide := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	narrow := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}
	flac := &core.Codec{Name: core.CodecFLAC}
	aac16 := autoAAC(linear)

	// Keep the documented scores for both lossless and lossy conversions.
	for _, tt := range []struct {
		src  *core.Codec
		want [4]int
	}{
		{linear, [4]int{256015, 256007, 128005, 256011}},
		{wide, [4]int{256011, 256015, 128005, 256011}},
		{narrow, [4]int{128009, 128005, 128015, 128011}},
		{aac16, [4]int{256011, 256007, 128005, 256011}},
	} {
		for i, dst := range []*core.Codec{linear, wide, narrow, flac} {
			if got := matchScore(dst, tt.src, tt.src.Match(dst)); got != tt.want[i] {
				t.Fatalf("%s -> %s: score %d, want %d", tt.src, dst, got, tt.want[i])
			}
		}
	}
}

func TestMatchAAC(t *testing.T) {
	src := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 16000, 1, false))
	pcma := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}
	wide := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	linear := &core.Codec{Name: core.CodecPCM, ClockRate: 48000, Channels: 2}
	flac := &core.Codec{Name: core.CodecFLAC}
	aacCopy := &core.Codec{Name: core.CodecAAC, ClockRate: 16000, Channels: 1}
	eld := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACELD, 24000, 1, false))
	eldCopy := *eld
	for _, tt := range []struct {
		inputs, outputs  []*core.Codec
		wantSrc, wantDst *core.Codec
	}{
		{[]*core.Codec{src}, []*core.Codec{pcma, wide}, src, wide},
		// Both inputs must downsample to 8 kHz, but AAC is already mono.
		{[]*core.Codec{src, linear}, []*core.Codec{pcma}, src, pcma},
		{[]*core.Codec{src, linear}, []*core.Codec{pcma, aacCopy}, src, aacCopy},
		{[]*core.Codec{src}, []*core.Codec{flac}, src, flac},
		{[]*core.Codec{eld}, []*core.Codec{pcma, wide, flac}, nil, nil},
		{[]*core.Codec{eld}, []*core.Codec{&eldCopy}, eld, &eldCopy},
	} {
		a := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: tt.inputs}
		b := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: tt.outputs, AllowTranscode: true}
		if x, y := MatchMedia(a, b); x != tt.wantSrc || y != tt.wantDst {
			t.Fatalf("forward: %v -> %v, want %v -> %v", x, y, tt.wantSrc, tt.wantDst)
		}
		if y, x := MatchMedia(b, a); x != tt.wantSrc || y != tt.wantDst {
			t.Fatalf("reverse: %v -> %v, want %v -> %v", x, y, tt.wantSrc, tt.wantDst)
		}
	}
}

func TestMatchAACEncode(t *testing.T) {
	pcm := &core.Codec{Name: core.CodecPCM, ClockRate: 16000}
	aacInput := autoAAC(pcm)
	aacOutput := &core.Codec{Name: core.CodecAAC}
	flac := &core.Codec{Name: core.CodecFLAC}
	for _, tt := range []struct {
		inputs, outputs  []*core.Codec
		wantSrc, wantDst *core.Codec
	}{
		{[]*core.Codec{pcm}, []*core.Codec{aacOutput}, pcm, aacOutput},
		{[]*core.Codec{pcm}, []*core.Codec{aacOutput, flac}, pcm, flac},
		{[]*core.Codec{pcm, aacInput}, []*core.Codec{flac, aacOutput}, aacInput, aacOutput},
	} {
		src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: tt.inputs}
		dst := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: tt.outputs, AllowTranscode: true}
		if a, b := MatchMedia(src, dst); a != tt.wantSrc || b != tt.wantDst {
			t.Fatalf("unexpected forward match %v -> %v", a, b)
		}
		if b, a := MatchMedia(dst, src); a != tt.wantSrc || b != tt.wantDst {
			t.Fatalf("unexpected reverse match %v -> %v", a, b)
		}
	}
}

func TestMatchAACConcrete(t *testing.T) {
	mono := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 24000, 1, false))
	stereo := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 24000, 2, false))
	eld := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACELD, 24000, 1, false))
	dst := mono.Clone()
	dst.Channels = 0 // SDP may omit the mono channel count.
	dst.PayloadType = 97
	dst.FmtpLine = "config=1308"
	lbr := dst.Clone()
	lbr.FmtpLine += ";mode=AAC-lbr"
	eldRTP := eld.Clone()
	eldRTP.PayloadType = 97

	for _, tt := range []struct {
		name                string
		src, dst            *core.Codec
		wantCopy, wantMatch bool
	}{
		{"mono copy", mono, dst, true, true},
		{"stereo downmix", stereo, dst, false, true},
		{"stereo upmix", mono, stereo, false, true},
		{"ELD to LC", eld, dst, false, false},
		{"LC to ELD", mono, eldRTP, false, false},
		{"ELD copy", eld, eldRTP, true, true},
		{"unsupported AU headers", mono, lbr, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{tt.src}}
			dst := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: []*core.Codec{tt.dst}, AllowTranscode: true}

			if CanCopy(tt.dst, tt.src) != tt.wantCopy {
				t.Fatal("unexpected copy compatibility")
			}

			for _, same := range []bool{tt.src.Match(tt.dst), tt.dst.Match(tt.src)} {
				score := matchScore(tt.dst, tt.src, same)
				if (score != scoreIncompatible) != tt.wantMatch {
					t.Fatalf("unexpected score: %d", score)
				}
			}

			a, b := MatchMedia(src, dst)
			x, y := MatchMedia(dst, src)
			var wantSrc, wantDst *core.Codec
			if tt.wantMatch {
				wantSrc, wantDst = tt.src, tt.dst
			}
			if a != wantSrc || b != wantDst || x != wantDst || y != wantSrc || MatchCodec(dst, tt.src) != wantDst {
				t.Fatal("unexpected codec match")
			}
		})
	}
}

func TestAACCopyWithoutFMTP(t *testing.T) {
	lc := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 24000, 1, false))
	eld := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACELD, 24000, 1, false))
	unknown := &core.Codec{Name: core.CodecAAC, ClockRate: 24000, PayloadType: 96}
	dst := &core.Codec{Name: core.CodecAAC, ClockRate: 24000, PayloadType: 97}

	for _, tt := range []struct {
		src  *core.Codec
		want bool
	}{
		{lc, true},
		{eld, false},
		{unknown, true}, // preserve legacy copy when neither endpoint has FMTP
	} {
		if CanCopy(dst, tt.src) != tt.want || SameFormat(dst, tt.src) != tt.want {
			t.Fatalf("unexpected copy compatibility for %s (%s)", tt.src, tt.src.FmtpLine)
		}

		a := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{tt.src}}
		b := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: []*core.Codec{dst}, AllowTranscode: true}
		var wantSrc, wantDst *core.Codec
		if tt.want {
			wantSrc, wantDst = tt.src, dst
		}
		if x, y := MatchMedia(a, b); x != wantSrc || y != wantDst {
			t.Fatalf("unexpected forward match for %s (%s)", tt.src, tt.src.FmtpLine)
		}
		if x, y := MatchMedia(b, a); x != wantDst || y != wantSrc {
			t.Fatalf("unexpected reverse match for %s (%s)", tt.src, tt.src.FmtpLine)
		}
		if MatchCodec(b, tt.src) != wantDst {
			t.Fatalf("unexpected reconnect match for %s (%s)", tt.src, tt.src.FmtpLine)
		}
	}

	// MP4/MSE may still request AAC of any profile.
	if !CanCopy(&core.Codec{Name: core.CodecAAC}, eld) ||
		!CanCopy(&core.Codec{Name: core.CodecAAC, ClockRate: 24000, PayloadType: core.PayloadTypeRAW}, eld) {
		t.Fatal("AAC capability must preserve native passthrough")
	}
	if !CanCopy(eld.Clone(), eld) {
		t.Fatal("explicitly matching ELD must pass through")
	}
}
