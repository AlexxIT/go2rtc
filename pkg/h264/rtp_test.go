package h264

import (
	"bytes"
	"encoding/hex"
	"reflect"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

func TestRTPDepayFUA(t *testing.T) {
	// Create a FU-A fragment. The FU header contains the NAL unit
	// type and the Start (0x80) and End (0x40) bits.
	fu := func(seq uint16, ts uint32, header byte, data ...byte) *rtp.Packet {
		return &rtp.Packet{
			Header: rtp.Header{
				SequenceNumber: seq,
				Timestamp:      ts,
				Marker:         header&0x40 != 0,
			},
			Payload: append([]byte{0x60 | fuaNALUType, header}, data...),
		}
	}

	// Create a non-fragmented NAL unit.
	nal := func(seq uint16, ts uint32, marker bool, data ...byte) *rtp.Packet {
		return &rtp.Packet{
			Header: rtp.Header{
				SequenceNumber: seq,
				Timestamp:      ts,
				Marker:         marker,
			},
			Payload: data,
		}
	}

	tests := []struct {
		name    string
		packets []*rtp.Packet
		want    [][]byte
	}{
		{
			name: "valid_fragments",
			packets: []*rtp.Packet{
				fu(10, 100, 0x81, 0x11), // start
				fu(11, 100, 0x01, 0x22), // middle
				fu(12, 100, 0x41, 0x33), // end
			},
			want: [][]byte{
				{0, 0, 0, 4, 0x61, 0x11, 0x22, 0x33},
			},
		},
		{
			name: "missing_start",
			packets: []*rtp.Packet{
				// A consumer joins in the middle of an IDR.
				fu(10, 100, 0x05, 0x11),
				fu(11, 100, 0x45, 0x22),
			},
			want: nil,
		},
		{
			name: "missing_start_recovery",
			packets: []*rtp.Packet{
				// Ignore the incomplete IDR.
				fu(10, 100, 0x05, 0x11),
				fu(11, 100, 0x45, 0x22),

				// Accept the next complete NAL unit.
				fu(12, 200, 0x81, 0x33),
				fu(13, 200, 0x41, 0x44),
			},
			want: [][]byte{
				{0, 0, 0, 3, 0x61, 0x33, 0x44},
			},
		},
		{
			name: "missing_end",
			packets: []*rtp.Packet{
				fu(10, 100, 0x81, 0x11),

				// A new start must discard the unfinished NAL
				// even if sequence numbers are continuous.
				fu(11, 200, 0x81, 0x22),
				fu(12, 200, 0x41, 0x33),
			},
			want: [][]byte{
				{0, 0, 0, 3, 0x61, 0x22, 0x33},
			},
		},
		{
			name: "missing_middle",
			packets: []*rtp.Packet{
				fu(10, 100, 0x81, 0x11),
				// Sequence number 11 is missing.
				fu(12, 100, 0x41, 0x33),
			},
			want: nil,
		},
		{
			name: "missing_middle_recovery",
			packets: []*rtp.Packet{
				fu(10, 100, 0x81, 0x11),
				fu(12, 100, 0x41, 0x33),

				// The next NAL must not contain stale fragments.
				fu(13, 200, 0x81, 0x44),
				fu(14, 200, 0x41, 0x55),
			},
			want: [][]byte{
				{0, 0, 0, 3, 0x61, 0x44, 0x55},
			},
		},
		{
			name: "out_of_order",
			packets: []*rtp.Packet{
				fu(10, 100, 0x81, 0x11),
				fu(12, 100, 0x01, 0x33),
				fu(11, 100, 0x01, 0x22),
				fu(13, 100, 0x41, 0x44),
			},
			want: nil,
		},
		{
			name: "duplicate_fragment",
			packets: []*rtp.Packet{
				fu(10, 100, 0x81, 0x11),
				fu(11, 100, 0x01, 0x22),
				fu(11, 100, 0x01, 0x22),
				fu(12, 100, 0x41, 0x33),
			},
			want: nil,
		},
		{
			name: "sequence_number_wraparound",
			packets: []*rtp.Packet{
				fu(65534, 100, 0x81, 0x11),
				fu(65535, 100, 0x01, 0x22),
				fu(0, 100, 0x41, 0x33),
			},
			want: [][]byte{
				{0, 0, 0, 4, 0x61, 0x11, 0x22, 0x33},
			},
		},
		{
			name: "interrupted_by_single_nal",
			packets: []*rtp.Packet{
				fu(10, 100, 0x81, 0x11),

				// A non-fragmented NAL interrupts the FU-A.
				nal(11, 200, true, 0x61, 0x22),

				// The old FU-A must no longer be active.
				fu(12, 100, 0x41, 0x33),

				// Verify that fragmentation still works.
				fu(13, 300, 0x81, 0x44),
				fu(14, 300, 0x41, 0x55),
			},
			want: [][]byte{
				{0, 0, 0, 2, 0x61, 0x22},
				{0, 0, 0, 3, 0x61, 0x44, 0x55},
			},
		},
		{
			name: "discard_incomplete_access_unit",
			packets: []*rtp.Packet{
				// Buffer a NAL without the marker bit.
				nal(10, 100, false, 0x61, 0x11),

				// The next NAL is fragmented and damaged.
				fu(11, 100, 0x81, 0x22),
				fu(13, 100, 0x41, 0x33),

				// The previous access unit must be discarded.
				nal(14, 200, true, 0x61, 0x44),
			},
			want: [][]byte{
				{0, 0, 0, 2, 0x61, 0x44},
			},
		},
		{
			name: "single_nal",
			packets: []*rtp.Packet{
				nal(10, 100, true, 0x61, 0x11),
				nal(11, 200, true, 0x61, 0x22),
			},
			want: [][]byte{
				{0, 0, 0, 2, 0x61, 0x11},
				{0, 0, 0, 2, 0x61, 0x22},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got [][]byte

			handler := RTPDepay(
				&core.Codec{
					Name:      core.CodecH264,
					ClockRate: 90000,
				},
				func(packet *core.Packet) {
					if got := packet.Version; got != uint8(RTPPacketVersionAVC) {
						t.Fatalf("packet.Version = %v, want %v", got, uint8(RTPPacketVersionAVC))
					}

					// Copy the payload because RTPDepay may reuse its buffer.
					got = append(got, append([]byte(nil), packet.Payload...))
				},
			)

			for _, packet := range tt.packets {
				handler(packet)
			}

			if want, got := tt.want, got; !reflect.DeepEqual(got, want) {
				t.Fatalf("got = %v, want %v", got, want)
			}
		})
	}
}

// Synthetic 148-byte High profile SPS (1920x1080) with seq_scaling_matrix_present_flag=1
// and six explicit 4x4 scaling lists (emulation prevention applied).
const testLongSPS = "67640028ad9008804302003f0780ec1c0370680cc1802f0580ac1445011008604007e0f01d83806e0d01983005e0b01582884008804302003f0780ec1c0370680cc1802f0580ac1442c04402181001f83c0760e01b8340660c01782c0560a21c022010c0800fc1e03b0700dc1a0330600bc1602b05104404402181001f83c0760e01b8340660c01782c05601013680780227e540"

const (
	testShortSPS = "6764001fac2484014016ec0440000003004000000c23c60c92"
	testPPS      = "68ee3cb0"
	testSEI1     = "060601c480"
	testSEI2     = "0601012480"
	testIDR      = "6588840015fffef7c9efc0a4f61ad6fe4f3d23e1ef19403eb066afaf6d21ffecc1"
)

func mustDecodeHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func depayPayloads(payloads ...[]byte) [][]byte {
	var out [][]byte
	handler := RTPDepay(&core.Codec{Name: core.CodecH264}, func(packet *rtp.Packet) {
		out = append(out, bytes.Clone(packet.Payload))
	})
	for i, payload := range payloads {
		handler(&rtp.Packet{
			Header:  rtp.Header{Marker: i == len(payloads)-1, SequenceNumber: uint16(i), Timestamp: 90000},
			Payload: payload,
		})
	}
	return out
}

func splitFUA(nalu []byte, size int) [][]byte {
	var packets [][]byte
	indicator := nalu[0]&0xE0 | fuaNALUType
	typ := nalu[0] & 0x1F
	body := nalu[1:]
	for i := 0; i < len(body); i += size {
		end := min(i+size, len(body))
		header := typ
		if i == 0 {
			header |= 0x80
		}
		if end == len(body) {
			header |= 0x40
		}
		packets = append(packets, append([]byte{indicator, header}, body[i:end]...))
	}
	return packets
}

func TestRTPDepayLongSPSValidAVCC(t *testing.T) {
	sps := mustDecodeHex(t, testLongSPS)
	if len(sps) < PSMaxSize {
		t.Fatalf("len(sps) = %d, want >= %d", len(sps), PSMaxSize)
	}

	idr := mustDecodeHex(t, testIDR)
	payloads := [][]byte{sps, mustDecodeHex(t, testPPS), mustDecodeHex(t, testSEI1), mustDecodeHex(t, testSEI2)}
	payloads = append(payloads, splitFUA(idr, 10)...)

	out := depayPayloads(payloads...)
	if len(out) != 1 {
		t.Fatalf("len(out) = %d, want 1", len(out))
	}
	au := out[0]

	if !isValidAVCC(au) {
		t.Fatal("expected valid AVCC access unit")
	}
	wantTypes := []byte{NALUTypeSPS, NALUTypePPS, NALUTypeSEI, NALUTypeSEI, NALUTypeIFrame}
	if got := NALUTypes(au); !bytes.Equal(got, wantTypes) {
		t.Fatalf("NALUTypes(au) = %v, want %v", got, wantTypes)
	}
	if !IsKeyframe(au) {
		t.Fatal("expected IsKeyframe(au) = true")
	}

	nalus := SplitNALU(au)
	if !bytes.Equal(nalus[0][4:], sps) {
		t.Fatal("SPS payload mismatch")
	}
	if !bytes.Equal(nalus[4][4:], idr) {
		t.Fatal("IDR payload mismatch")
	}

	decoded := DecodeSPS(nalus[0][4:])
	if decoded == nil {
		t.Fatal("DecodeSPS returned nil")
	}
	if w, h := decoded.Size(); w != 1920 || h != 1080 {
		t.Fatalf("decoded.Size() = %dx%d, want 1920x1080", w, h)
	}
}

func TestRTPDepayAnnexBInAVCCRepaired(t *testing.T) {
	for _, tt := range []struct {
		name string
		sps  string
	}{
		{name: "short_sps", sps: testShortSPS},
		{name: "long_sps", sps: testLongSPS},
	} {
		t.Run(tt.name, func(t *testing.T) {
			idr := mustDecodeHex(t, testIDR)
			for len(idr) < PSMaxSize {
				idr = append(idr, 0xAA)
			}
			packet := mustDecodeHex(t, tt.sps)
			packet = append(packet, 0, 0, 0, 1)
			packet = append(packet, mustDecodeHex(t, testPPS)...)
			packet = append(packet, 0, 0, 0, 1)
			packet = append(packet, idr...)

			out := depayPayloads(packet)
			if len(out) != 1 {
				t.Fatalf("len(out) = %d, want 1", len(out))
			}
			au := out[0]

			if !isValidAVCC(au) {
				t.Fatal("expected repaired AU to be valid AVCC")
			}
			wantTypes := []byte{NALUTypeSPS, NALUTypePPS, NALUTypeIFrame}
			if got := NALUTypes(au); !bytes.Equal(got, wantTypes) {
				t.Fatalf("NALUTypes(au) = %v, want %v", got, wantTypes)
			}
			if !IsKeyframe(au) {
				t.Fatal("expected IsKeyframe(au) = true")
			}
			if got := SplitNALU(au)[2][4:]; !bytes.Equal(got, idr) {
				t.Fatal("repaired IDR payload mismatch")
			}
		})
	}
}

func TestIsValidAVCC(t *testing.T) {
	sps := mustDecodeHex(t, testLongSPS)
	valid := JoinNALU(sps, mustDecodeHex(t, testPPS), mustDecodeHex(t, testIDR))

	tests := []struct {
		name string
		data []byte
		want bool
	}{
		{name: "valid_multi_nalu", data: valid, want: true},
		{name: "valid_single_nalu", data: JoinNALU(sps), want: true},
		{name: "empty", data: nil, want: false},
		{name: "truncated_nalu", data: valid[:len(valid)-1], want: false},
		{name: "trailing_byte", data: append(bytes.Clone(valid), 0), want: false},
		{name: "zero_length_nalu", data: append(bytes.Clone(valid), 0, 0, 0, 0, 0x65), want: false},
		{name: "length_overflow", data: []byte{0xFF, 0xFF, 0xFF, 0xFF, 0x67}, want: false},
		{name: "forbidden_zero_bit_set", data: JoinNALU([]byte{0xE7, 0x64}), want: false},
		{name: "start_code_3byte_inside_nalu", data: JoinNALU(append(bytes.Clone(sps), 0, 0, 1, 0x68)), want: false},
		{name: "start_code_4byte_inside_nalu", data: JoinNALU(append(bytes.Clone(sps), 0, 0, 0, 1, 0x68)), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isValidAVCC(tt.data); got != tt.want {
				t.Fatalf("isValidAVCC() = %v, want %v", got, tt.want)
			}
		})
	}
}
