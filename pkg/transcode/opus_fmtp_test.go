package transcode

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/opus"
	"github.com/pion/rtp"
)

func TestOpusReceiverFMTP(t *testing.T) {
	for _, tt := range []struct {
		name, fmtp string
		srcRate    uint32
		srcCh      uint8
		raw        bool
		wantRate   uint16
		wantCh     uint8
		wantBytes  int
	}{
		{"default mono", "", 48000, 2, false, 48000, 1, 80},
		{"explicit mono", "stereo=0", 48000, 2, false, 48000, 1, 80},
		{"stereo", "stereo=1", 48000, 2, false, 48000, 2, 160},
		{"mono source", "stereo=1", 16000, 1, false, 16000, 1, 60},
		{"NB limit", "maxplaybackrate=8000", 48000, 2, false, 8000, 1, 40},
		{"MB limit", "maxplaybackrate=12000", 48000, 2, false, 8000, 1, 40},
		{"WB limit", "maxplaybackrate=16000", 48000, 2, false, 16000, 1, 60},
		{"22 kHz limit", "maxplaybackrate=22050", 48000, 2, false, 16000, 1, 60},
		{"SWB limit", "maxplaybackrate=24000", 48000, 2, false, 24000, 1, 80},
		{"32 kHz limit", "maxplaybackrate=32000", 48000, 2, false, 24000, 1, 80},
		{"FB threshold", "maxplaybackrate=40000", 48000, 2, false, 48000, 1, 80},
		{"44 kHz limit", "maxplaybackrate=44100", 48000, 2, false, 48000, 1, 80},
		{"do not upsample", "maxplaybackrate=48000", 8000, 2, false, 8000, 1, 40},
		{"total stereo bitrate", "stereo=1;maxaveragebitrate=32000", 48000, 2, false, 48000, 2, 80},
		{"round bitrate down", "maxaveragebitrate=23999", 48000, 2, false, 48000, 1, 59},
		{"minimum bitrate", "maxaveragebitrate=6000", 48000, 2, false, 48000, 1, 15},
		{"minimum stereo bitrate", "stereo=1;maxaveragebitrate=6000", 48000, 2, false, 48000, 2, 15},
		{"do not increase bitrate", "maxaveragebitrate=510000", 8000, 1, false, 8000, 1, 40},
		{"combined limits", " Stereo = 1 ; MAXPLAYBACKRATE = 16000 ; maxaveragebitrate=16199;unknown=1", 48000, 2, false, 16000, 2, 40},
		{"sender hints ignored", "sprop-stereo=1;sprop-maxcapturerate=8000", 48000, 2, false, 48000, 1, 80},
		{"invalid values", "stereo=2;maxplaybackrate=7999;maxaveragebitrate=5999", 48000, 2, false, 48000, 1, 80},
		{"invalid syntax", "stereo;maxplaybackrate=abc;maxaveragebitrate=99999999999999999999", 48000, 2, false, 48000, 1, 80},
		{"out of range", "stereo=-1;maxplaybackrate=48001;maxaveragebitrate=510001", 48000, 2, false, 48000, 1, 80},
		{"raw ignores RTP FMTP", "stereo=0;maxplaybackrate=8000;maxaveragebitrate=6000", 16000, 1, true, 16000, 2, 120},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src := &core.Codec{Name: core.CodecPCML, ClockRate: tt.srcRate, Channels: tt.srcCh, PayloadType: core.PayloadTypeRAW}
			dst := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2, PayloadType: 111, FmtpLine: tt.fmtp}
			if tt.raw {
				dst.PayloadType = core.PayloadTypeRAW
			}
			originalSrc, originalDst := *src, *dst
			decoder, err := opus.NewDecoder(48000, 2)
			if err != nil {
				t.Fatal(err)
			}
			var pcm [1920]int16
			var count int
			h := Handler(dst, src, func(p *rtp.Packet) {
				header := opus.UnmarshalHeader(p.Payload)
				if header.SampleRate != tt.wantRate || header.Channels != tt.wantCh || len(p.Payload) != tt.wantBytes {
					t.Fatalf("packet: rate=%d channels=%d bytes=%d", header.SampleRate, header.Channels, len(p.Payload))
				}
				if opus.PacketSamples(p.Payload) != 960 || p.Timestamp != uint32(count)*960 || p.SequenceNumber != uint16(count) || dst.IsRTP() && p.PayloadType != dst.PayloadType {
					t.Fatalf("wrong RTP header: %+v", p.Header)
				}
				if n, err := decoder.Decode(pcm[:], p.Payload); err != nil || n != len(pcm) {
					t.Fatalf("decoded %d samples: %v", n, err)
				}
				count++
			})
			if h == nil {
				t.Fatal("missing handler")
			}

			// Two unequal channels and an incomplete frame followed by two
			// complete frames exercise filtering and buffering, not just TOC.
			input := make([]byte, int(tt.srcRate)/25*int(tt.srcCh)*2)
			for i := 0; i < len(input)/2; i++ {
				v := int16(9000 * math.Sin(float64(i)*0.13))
				binary.LittleEndian.PutUint16(input[2*i:], uint16(v))
			}
			step := int(tt.srcRate) / 100 * int(tt.srcCh) * 2
			h(&rtp.Packet{Payload: input[:step]})
			if count != 0 {
				t.Fatal("incomplete frame emitted")
			}
			h(&rtp.Packet{Payload: input[step:]})
			if count != 2 || *src != originalSrc || *dst != originalDst {
				t.Fatalf("packets: %d or modified codec", count)
			}
		})
	}
}

func TestOpusFMTPDirection(t *testing.T) {
	src := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2, FmtpLine: "stereo=0;maxplaybackrate=8000;maxaveragebitrate=6000"}
	dst := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2, FmtpLine: "stereo=1"}
	if rate, channels, bitrate := opusEncoderFormat(dst, src); rate != 48000 || channels != 2 || bitrate != 64000 {
		t.Fatalf("source receiver preferences applied: %d/%d/%d", rate, channels, bitrate)
	}

	// Do not turn a copy-compatible stream into an automatic transcode.
	if !CanCopy(src, dst) || !CanCopy(dst, src) {
		t.Fatal("receiver preferences changed passthrough compatibility")
	}
}
