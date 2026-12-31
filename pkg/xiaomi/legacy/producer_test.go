package legacy

import (
	"errors"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/tutk"
)

func TestVideoCodecSkipsInvalidFrame(t *testing.T) {
	// a frame that is not Annex B gives an empty AVCC: used to panic
	// "index out of range [4] with length 0" in h264.NALUType
	garbage := []byte{0xff, 0xf1, 0x60, 0x40, 0x0f, 0xe2, 0x0c, 0x01}

	for _, codec := range []byte{tutk.CodecH264, tutk.CodecH265} {
		if c := videoCodec(codec, garbage); c != nil {
			t.Fatalf("codec %x: expected nil, got %v", codec, c)
		}
		if c := videoCodec(codec, nil); c != nil {
			t.Fatalf("codec %x: expected nil for empty frame, got %v", codec, c)
		}
	}
}

func TestVideoCodecH264(t *testing.T) {
	sps := []byte{0, 0, 0, 1, 0x67, 0x42, 0x00, 0x2a, 0xd9, 0x40, 0x78, 0x02, 0x27, 0xe5, 0x84, 0x00, 0x00, 0x03, 0x00, 0x04, 0x00, 0x00, 0x03, 0x00, 0xf0, 0x3c, 0x60, 0xc9, 0x20}
	c := videoCodec(tutk.CodecH264, sps)
	if c == nil || c.Name != core.CodecH264 {
		t.Fatalf("expected H264 codec, got %v", c)
	}
}

type fakeReader struct {
	packets [][2][]byte
	reads   int
}

func (f *fakeReader) SetDeadline(time.Time) error { return nil }

func (f *fakeReader) ReadPacket() (hdr, payload []byte, err error) {
	if f.reads >= len(f.packets) {
		return nil, nil, errors.New("timeout")
	}
	p := f.packets[f.reads]
	f.reads++
	return p[0], p[1], nil
}

func TestProbeVideoOnly(t *testing.T) {
	sps := []byte{0, 0, 0, 1, 0x67, 0x42, 0x00, 0x2a, 0xd9, 0x40, 0x78, 0x02, 0x27, 0xe5, 0x84, 0x00, 0x00, 0x03, 0x00, 0x04, 0x00, 0x00, 0x03, 0x00, 0xf0, 0x3c, 0x60, 0xc9, 0x20}
	// a camera without audio: probe must stop by itself, not wait for the deadline
	f := &fakeReader{packets: [][2][]byte{{{tutk.CodecH264}, sps}}}

	medias, err := probe(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(medias) != 1 || medias[0].Kind != core.KindVideo {
		t.Fatalf("expected one video media, got %v", medias)
	}
}

func TestProbeAudioSampleRate(t *testing.T) {
	sps := []byte{0, 0, 0, 1, 0x67, 0x42, 0x00, 0x2a, 0xd9, 0x40, 0x78, 0x02, 0x27, 0xe5, 0x84, 0x00, 0x00, 0x03, 0x00, 0x04, 0x00, 0x00, 0x03, 0x00, 0xf0, 0x3c, 0x60, 0xc9, 0x20}

	tests := []struct {
		name      string
		hdr       []byte
		codec     string
		clockRate uint32
	}{
		{
			name:      "pcma_8khz_zero_flags",
			hdr:       []byte{tutk.CodecPCMA, 0x00, 0x00, 0x00},
			codec:     core.CodecPCMA,
			clockRate: 8000,
		},
		{
			name:      "pcma_8khz_16bit_mono",
			hdr:       []byte{tutk.CodecPCMA, 0x00, 0x02, 0x00},
			codec:     core.CodecPCMA,
			clockRate: 8000,
		},
		{
			name:      "pcma_16khz_16bit_mono",
			hdr:       []byte{tutk.CodecPCMA, 0x00, 0x0e, 0x00},
			codec:     core.CodecPCMA,
			clockRate: 16000,
		},
		{
			name:      "pcma_out_of_range_flags_fallback",
			hdr:       []byte{tutk.CodecPCMA, 0x00, 0x3c, 0x00},
			codec:     core.CodecPCMA,
			clockRate: 8000,
		},
		{
			name:      "pcma_short_header_fallback",
			hdr:       []byte{tutk.CodecPCMA},
			codec:     core.CodecPCMA,
			clockRate: 8000,
		},
		{
			name:      "pcml_8khz_zero_flags",
			hdr:       []byte{tutk.CodecPCML, 0x00, 0x00, 0x00},
			codec:     core.CodecPCML,
			clockRate: 8000,
		},
		{
			name:      "pcml_16khz_16bit_mono",
			hdr:       []byte{tutk.CodecPCML, 0x00, 0x0e, 0x00},
			codec:     core.CodecPCML,
			clockRate: 16000,
		},
		{
			name:      "xiaobai_keeps_8khz",
			hdr:       []byte{codecXiaobaiPCMA, 0x00, 0x0e, 0x00},
			codec:     core.CodecPCMA,
			clockRate: 8000,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeReader{
				packets: [][2][]byte{
					{{tutk.CodecH264}, sps},
					{tc.hdr, make([]byte, 160)},
				},
			}

			medias, err := probe(f)
			if err != nil {
				t.Fatal(err)
			}
			if len(medias) != 2 || medias[1].Kind != core.KindAudio || len(medias[1].Codecs) != 1 {
				t.Fatalf("expected video+audio medias, got %v", medias)
			}
			got := medias[1].Codecs[0]
			if got.Name != tc.codec || got.ClockRate != tc.clockRate {
				t.Fatalf("expected %s/%d, got %s/%d", tc.codec, tc.clockRate, got.Name, got.ClockRate)
			}
		})
	}
}
