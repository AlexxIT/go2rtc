package h264

import (
	"bytes"
	"encoding/hex"
	"reflect"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

func TestAVCCToCodec(t *testing.T) {
	s := "000000196764001fac2484014016ec0440000003004000000c23c60c920000000568ee32c8b0000000d365"
	b, _ := hex.DecodeString(s)
	codec := AVCCToCodec(b)
	if got := codec.FmtpLine; got != "packetization-mode=1;profile-level-id=64001f;sprop-parameter-sets=Z2QAH6wkhAFAFuwEQAAAAwBAAAAMI8YMkg==,aO4yyLA=" {
		t.Fatalf("codec.FmtpLine = %q, want %q", got, "packetization-mode=1;profile-level-id=64001f;sprop-parameter-sets=Z2QAH6wkhAFAFuwEQAAAAwBAAAAMI8YMkg==,aO4yyLA=")
	}
}

func TestRepairAVCCDoesNotMutateInputPacket(t *testing.T) {
	codec := &core.Codec{FmtpLine: "sprop-parameter-sets=Zw==,aA=="}
	idr := []byte{NALUTypeIFrame}
	want := JoinNALU([]byte{0x67}, []byte{0x68}, idr)

	for _, test := range []struct {
		name    string
		payload []byte
	}{
		{"IDR", JoinNALU(idr)},
		{"SEI before IDR", JoinNALU([]byte{NALUTypeSEI}, idr)},
		{"empty NAL before IDR", append(make([]byte, 4), JoinNALU(idr)...)},
		{"empty NAL between SEI and IDR", append(append(JoinNALU([]byte{NALUTypeSEI}), 0, 0, 0, 0), JoinNALU(idr)...)},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := &rtp.Packet{Header: rtp.Header{Timestamp: 123}, Payload: bytes.Clone(test.payload)}
			var output *rtp.Packet
			repair := RepairAVCC(codec, func(packet *rtp.Packet) {
				output = packet
			})
			repair(input)

			if want, got := test.payload, input.Payload; !bytes.Equal(got, want) {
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
			if got := output.Payload; !bytes.Equal(got, want) {
				t.Fatalf("output.Payload = %x, want %x", got, want)
			}
		})
	}
}

func TestRepairAVCCDropsStandaloneSEI(t *testing.T) {
	input := &rtp.Packet{Payload: JoinNALU([]byte{NALUTypeSEI})}
	repair := RepairAVCC(&core.Codec{}, func(*rtp.Packet) {
		t.Fatal("forwarded a packet without a NAL unit")
	})
	repair(input)
}

func TestRepairAVCCDropsMalformedPayload(t *testing.T) {
	for _, test := range []struct {
		name    string
		payload []byte
	}{
		{"empty payload", nil},
		{"empty NAL", make([]byte, 4)},
		{"truncated SEI", []byte{0, 0, 0, 8, NALUTypeSEI}},
		{"oversized NAL", []byte{0xFF, 0xFF, 0xFF, 0xFF, NALUTypeSEI}},
		{"SEI with short tail", append(JoinNALU([]byte{NALUTypeSEI}), 0, 0, 0)},
		{"IDR with short tail", append(JoinNALU([]byte{NALUTypeIFrame}), 0, 0)},
	} {
		t.Run(test.name, func(t *testing.T) {
			repair := RepairAVCC(&core.Codec{}, func(*rtp.Packet) {
				t.Fatal("forwarded a malformed AVCC packet")
			})
			original := bytes.Clone(test.payload)
			repair(&rtp.Packet{Payload: test.payload})
			if want, got := original, test.payload; !((got == nil) == (want == nil) && bytes.Equal(got, want)) {
				t.Fatalf("test.payload = %x, want %x", got, want)
			}
		})
	}
}

func TestAVCCHelpersStopAtMalformedNALU(t *testing.T) {
	valid := JoinNALU([]byte{NALUTypePFrame})
	malformed := append(bytes.Clone(valid), 0, 0, 0)

	if want, got := [][]byte{valid}, SplitNALU(malformed); !reflect.DeepEqual(got, want) {
		t.Fatalf("SplitNALU(malformed) = %v, want %v", got, want)
	}
	if want, got := []byte{NALUTypePFrame}, NALUTypes(malformed); !bytes.Equal(got, want) {
		t.Fatalf("NALUTypes(malformed) = %x, want %x", got, want)
	}
}

func TestAVCCToCodecDropsMalformedInputSafely(t *testing.T) {
	for _, avcc := range [][]byte{
		nil,
		{},
		{0},
		{0, 0, 0},
		{0, 0, 0, 2, NALUTypeSPS}, // length exceeds payload
		{0, 0, 0, 1, NALUTypeSPS}, // too short to contain profile fields
	} {
		codec := AVCCToCodec(avcc)
		if got := codec.Name; got != core.CodecH264 {
			t.Fatalf("codec.Name = %q, want %q", got, core.CodecH264)
		}
	}
}

func FuzzAVCCToCodec(f *testing.F) {
	f.Add([]byte{})
	f.Add(JoinNALU([]byte{NALUTypeSPS, 0x42, 0, 0x1e}, []byte{NALUTypePPS, 0}))
	f.Add([]byte{0xff, 0xff, 0xff, 0xff, NALUTypeSPS})
	f.Add([]byte{0, 0, 0, 1, NALUTypeSPS})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			return
		}
		codec := AVCCToCodec(data)
		if codec == nil || codec.Name != core.CodecH264 || codec.ClockRate != 90000 {
			t.Fatalf("unexpected codec: %+v", codec)
		}
		nalus, types := SplitNALU(data), NALUTypes(data)
		if len(nalus) != len(types) {
			t.Fatalf("NALU count = %d, type count = %d", len(nalus), len(types))
		}
		for i, nalu := range nalus {
			if len(nalu) > 4 && NALUType(nalu) != types[i] {
				t.Fatalf("NALU %d: type = %d, want %d", i, types[i], NALUType(nalu))
			}
		}
	})
}
