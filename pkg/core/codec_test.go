package core

import (
	"encoding/json"
	"testing"

	"github.com/pion/sdp/v3"
)

func TestUnmarshalCodec(t *testing.T) {
	tests := []struct {
		name        string
		payloadType string
		attrs       []sdp.Attribute
		bandwidth   []sdp.Bandwidth
		want        Codec
	}{
		{
			name: "valid H264", payloadType: "96",
			attrs: []sdp.Attribute{
				{Key: "rtpmap", Value: "96 h264/90000"},
				{Key: "fmtp", Value: "96 packetization-mode=1"},
			},
			want: Codec{Name: CodecH264, ClockRate: 90000, PayloadType: 96, FmtpLine: "packetization-mode=1"},
		},
		{
			name: "trailing space", payloadType: "96",
			attrs: []sdp.Attribute{{Key: "rtpmap", Value: "96 H264/90000 "}},
			want:  Codec{Name: CodecH264, ClockRate: 90000, PayloadType: 96},
		},
		{
			name: "stereo", payloadType: "111",
			attrs: []sdp.Attribute{{Key: "rtpmap", Value: "111 opus/48000/2"}},
			want:  Codec{Name: CodecOpus, ClockRate: 48000, Channels: 2, PayloadType: 111},
		},
		{
			name: "mono", payloadType: "96",
			attrs: []sdp.Attribute{{Key: "rtpmap", Value: "96 PCMA/8000/1"}},
			want:  Codec{Name: CodecPCMA, ClockRate: 8000, PayloadType: 96},
		},
		{
			name: "Hikvision PCM", payloadType: "96",
			attrs: []sdp.Attribute{{Key: "rtpmap", Value: "96 PCM/16000"}},
			want:  Codec{Name: CodecPCML, ClockRate: 16000, PayloadType: 96},
		},
		{
			name: "static payload fallback", payloadType: "0",
			attrs: []sdp.Attribute{{Key: "rtpmap", Value: "0 PCMU"}},
			want:  Codec{Name: CodecPCMU, ClockRate: 8000},
		},
		{
			name: "static G722", payloadType: "9",
			want: Codec{Name: CodecG722, ClockRate: 8000, PayloadType: 9},
		},
		{
			name: "static stereo", payloadType: "10",
			want: Codec{Name: CodecPCM, ClockRate: 44100, Channels: 2, PayloadType: 10},
		},
		{
			name: "FFmpeg PCM fallback", payloadType: "96",
			bandwidth: []sdp.Bandwidth{{Bandwidth: 1411}},
			want:      Codec{Name: CodecPCML, ClockRate: 44100, Channels: 2, PayloadType: 96},
		},
		{
			name: "exact payload type", payloadType: "9",
			attrs: []sdp.Attribute{
				{Key: "rtpmap", Value: "96 H264/90000"},
				{Key: "fmtp", Value: "96 packetization-mode=1"},
				{Key: "rtpmap", Value: "9 G722/8000"},
				{Key: "fmtp", Value: "9 test=1"},
			},
			want: Codec{Name: CodecG722, ClockRate: 8000, PayloadType: 9, FmtpLine: "test=1"},
		},
		{
			name: "ignore other payload type", payloadType: "97",
			attrs: []sdp.Attribute{
				{Key: "rtpmap", Value: "96 H264/90000"},
				{Key: "fmtp", Value: "96 packetization-mode=1"},
			},
			want: Codec{Name: "97", PayloadType: 97},
		},
		{
			name: "valid mapping after malformed mapping", payloadType: "96",
			attrs: []sdp.Attribute{
				{Key: "rtpmap", Value: "96 H265/invalid"},
				{Key: "rtpmap", Value: "96 H264/90000"},
			},
			want: Codec{Name: CodecH264, ClockRate: 90000, PayloadType: 96},
		},
		{
			name: "maximum uint32 clock rate", payloadType: "96",
			attrs: []sdp.Attribute{{Key: "rtpmap", Value: "96 H264/4294967295"}},
			want:  Codec{Name: CodecH264, ClockRate: 4294967295, PayloadType: 96},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			md := &sdp.MediaDescription{Attributes: tt.attrs, Bandwidth: tt.bandwidth}
			if got := UnmarshalCodec(md, tt.payloadType); *got != tt.want {
				t.Fatalf("UnmarshalCodec() = %#v, want %#v", *got, tt.want)
			}
		})
	}
}

func TestUnmarshalCodecMalformedRtpmap(t *testing.T) {
	for _, value := range []string{
		"96",
		"96 ",
		"96 H264",
		"96 H264/",
		"96 /90000",
		"96 H264/invalid",
		"96 H264/-1",
		"96 H264/+90000",
		"96 H264/0",
		"96 H264/4294967296",
		"96 H264/18446744073709551616",
		"96 H264/90000/2/3",
	} {
		t.Run(value, func(t *testing.T) {
			md := &sdp.MediaDescription{Attributes: []sdp.Attribute{{Key: "rtpmap", Value: value}}}
			want := Codec{Name: "96", PayloadType: 96}
			if got := UnmarshalCodec(md, "96"); *got != want {
				t.Fatalf("UnmarshalCodec() = %#v, want %#v", *got, want)
			}
		})
	}
}

func TestG722Codec(t *testing.T) {
	for _, name := range []string{"g722", "adpcm_g722"} {
		codec := ParseCodecString(name)
		if want := (Codec{Name: CodecG722, ClockRate: 8000}); codec == nil || *codec != want {
			t.Fatalf("ParseCodecString(%s) = %#v, want %#v", name, codec, want)
		}
	}

	codec := ParseCodecString("g722")
	if got := codec.SampleRate(); got != 16000 {
		t.Fatalf("SampleRate() = %d, want 16000", got)
	}
}

func TestCodecMarshalJSON(t *testing.T) {
	// The callback is a startup option, not a setting to change concurrently.
	prev := CodecJSON
	t.Cleanup(func() { CodecJSON = prev })

	c := &Codec{Name: CodecG722, ClockRate: 8000}
	b, err := json.Marshal(c)
	if want := `"G722/8000"`; err != nil || string(b) != want {
		t.Fatalf("default JSON = %s, error = %v, want %s", b, err, want)
	}

	CodecJSON = func(c *Codec) ([]byte, error) {
		return json.Marshal(c.Name)
	}
	b, err = json.Marshal(c)
	if err != nil || string(b) != `"G722"` {
		t.Fatalf("custom JSON = %s, error = %v", b, err)
	}

	b, err = json.Marshal((*Codec)(nil))
	if err != nil || string(b) != "null" {
		t.Fatalf("nil codec JSON = %s, error = %v", b, err)
	}
}
