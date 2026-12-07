package h265

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/pion/rtp"
)

func TestRepairAVCCDropsMalformedPayload(t *testing.T) {
	repair := RepairAVCC(&core.Codec{}, func(*rtp.Packet) {
		t.Fatal("forwarded a malformed AVCC packet")
	})

	for _, payload := range [][]byte{
		nil,
		{0, 0, 0},
		{0, 0, 0, 0},
		h264.JoinNALU([]byte{NALUTypeIFrame << 1}),
		{0, 0, 0, 3, NALUTypeIFrame << 1, 1},
	} {
		repair(&rtp.Packet{Payload: payload})
		if IsKeyframe(payload) {
			t.Fatalf("IsKeyframe(payload) = true, want false")
		}
	}
}

func TestAVCCToCodecDropsMalformedInputSafely(t *testing.T) {
	for _, avcc := range [][]byte{
		nil,
		{},
		{0},
		{0, 0, 0},
		{0, 0, 0, 0},
		{0, 0, 0, 1, 0x40},       // one-byte NAL header
		{0, 0, 0, 2, 0x40},       // truncated NAL
		{0, 0, 0, 3, 0x40, 0x01}, // declared length exceeds payload
	} {
		codec := AVCCToCodec(avcc)
		if got := codec.Name; got != core.CodecH265 {
			t.Fatalf("codec.Name = %q, want %q", got, core.CodecH265)
		}
	}
}

func TestTypesStopsAtMalformedNALU(t *testing.T) {
	valid := h264.JoinNALU([]byte{NALUTypePFrame << 1, 1})
	malformed := append(bytes.Clone(valid), 0, 0, 0)

	if want, got := []byte{NALUTypePFrame}, Types(malformed); !bytes.Equal(got, want) {
		t.Fatalf("Types(malformed) = %x, want %x", got, want)
	}
	if got := len(Types(nil)); got != 0 {
		t.Fatalf("len(Types(nil)) = %v, want %v", got, 0)
	}
}

func TestSafariPayDropsMalformedAVCC(t *testing.T) {
	for _, payload := range [][]byte{
		nil,
		{0, 0, 0},
		{0, 0, 0, 4, 0x40, 0x01},
	} {
		pay := SafariPay(1200, func(*rtp.Packet) {
			t.Fatal("forwarded malformed AVCC")
		})
		pay(&rtp.Packet{
			Header:  rtp.Header{Version: h264.RTPPacketVersionAVC},
			Payload: payload,
		})
	}
}

func TestRepairAVCCPreservesKeyframeWithEmptyNAL(t *testing.T) {
	idr := []byte{NALUTypeIFrame << 1, 1}
	payload := append(make([]byte, 4), h264.JoinNALU(idr)...)
	payload = append(payload, 0, 0, 0, 0)
	original := bytes.Clone(payload)
	// VPS: 40 01.
	codec := &core.Codec{FmtpLine: "sprop-vps=QAE="}
	input := &rtp.Packet{Header: rtp.Header{Timestamp: 123, Marker: true}, Payload: payload}
	var output *rtp.Packet
	repair := RepairAVCC(codec, func(packet *rtp.Packet) {
		output = packet
	})
	repair(input)

	if !IsKeyframe(input.Payload) {
		t.Fatalf("IsKeyframe(input.Payload) = false, want true")
	}
	if want, got := original, input.Payload; !bytes.Equal(got, want) {
		t.Fatalf("input.Payload = %x, want %x", got, want)
	}
	if got := output; got == nil {
		t.Fatalf("output = %v, want non-nil", got)
	}
	if want, got := input, output; got == want {
		t.Fatalf("output = %v, want different from %v", got, want)
	}
	if want, got := input.Header, output.Header; !reflect.DeepEqual(got, want) {
		t.Fatalf("output.Header = %v, want %v", got, want)
	}
	if want, got := h264.JoinNALU([]byte{0x40, 1}, idr), output.Payload; !bytes.Equal(got, want) {
		t.Fatalf("output.Payload = %x, want %x", got, want)
	}
}

func TestNALUTypeShortPayload(t *testing.T) {
	for size := range 4 + h265NaluHeaderSize {
		if got := NALUType(make([]byte, size)); got != byte(0xFF) {
			t.Fatalf("NALUType(make([]byte, size)) = %v, want %v", got, byte(0xFF))
		}
	}
	if got := NALUType(h264.JoinNALU([]byte{0, 1})); got != 0 {
		t.Fatalf("NALUType(h264.JoinNALU([]byte{0, 1})) = %v, want %v", got, 0)
	}
}

func FuzzAVCCToCodec(f *testing.F) {
	f.Add([]byte{})
	f.Add(h264.JoinNALU([]byte{0x40, 1}, []byte{0x42, 1}, []byte{0x44, 1}))
	f.Add([]byte{0xff, 0xff, 0xff, 0xff, 0x42, 1})
	f.Add([]byte{0, 0, 0, 1, 0x42})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			return
		}
		codec := AVCCToCodec(data)
		if codec == nil || codec.Name != core.CodecH265 || codec.ClockRate != 90000 {
			t.Fatalf("unexpected codec: %+v", codec)
		}
	})
}
