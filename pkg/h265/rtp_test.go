package h265

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/pion/rtp"
)

func TestRTPDepayIgnoresFUContinuationWithoutStart(t *testing.T) {
	var output *rtp.Packet
	depay := RTPDepay(&core.Codec{FmtpLine: "sprop-vps=QAE="}, func(packet *rtp.Packet) {
		output = packet
	})

	// End an IDR FU without ending the access unit, leaving the prepended VPS
	// in the buffer. A later orphan continuation must not be treated as active.
	depay(&rtp.Packet{Header: rtp.Header{SequenceNumber: 1}, Payload: []byte{0x62, 1, 0x80 | NALUTypeIFrame, 0xAA}})
	depay(&rtp.Packet{Header: rtp.Header{SequenceNumber: 2}, Payload: []byte{0x62, 1, 0x40 | NALUTypeIFrame, 0xBB}})
	depay(&rtp.Packet{Header: rtp.Header{SequenceNumber: 3, Marker: true}, Payload: []byte{0x62, 1, NALUTypeIFrame, 0xCC}})

	if got := output; got != nil {
		t.Fatalf("output = %v, want nil", got)
	}
}

func TestRTPDepayReassemblesFU(t *testing.T) {
	var output *rtp.Packet
	depay := RTPDepay(&core.Codec{}, func(packet *rtp.Packet) {
		output = packet
	})
	fragments := [][]byte{
		[]byte{0x62, 1, 0x80 | NALUTypeIFrame, 0xAA},
		[]byte{0x62, 1, 0x40 | NALUTypeIFrame, 0xBB, 0xCC},
	}
	for i, payload := range fragments {
		packet := &rtp.Packet{
			Header:  rtp.Header{SequenceNumber: uint16(10 + i)},
			Payload: payload,
		}
		packet.Marker = i == len(fragments)-1
		depay(packet)
	}

	if got := output; got == nil {
		t.Fatalf("output = %v, want non-nil", got)
	}
	if want, got := h264.JoinNALU([]byte{byte(NALUTypeIFrame << 1), 1, 0xAA, 0xBB, 0xCC}), output.Payload; !bytes.Equal(got, want) {
		t.Fatalf("output.Payload = %x, want %x", got, want)
	}
}

func TestRTPDepayDropsShortFU(t *testing.T) {
	depay := RTPDepay(&core.Codec{}, func(*rtp.Packet) {
		t.Fatal("forwarded a short FU")
	})
	for _, payload := range [][]byte{{0x62, 1, 0x80}, {0x62, 1, 0x40}} {
		depay(&rtp.Packet{Header: rtp.Header{Marker: true}, Payload: payload})
	}
}

// Haima camera 1920x1080
const testFmtpLine = "profile-id=1;sprop-vps=QAEMAf//IUAAAAMAkAAAAwAAAwCWJQJA;sprop-sps=QgEBIUAAAAMAkAAAAwAAAwCWoAPAgBDlnruRKFzUBAQEEAAAAwAQAAADAUCA;sprop-pps=RAHA88Dm2Q=="

func TestRTPDepayAggregationPacket(t *testing.T) {
	// ffmpeg and go2rtc RTSP output: AP(VPS, SPS, PPS), FU(IDR)...
	vps, sps, pps := GetParameterSet(testFmtpLine)
	idr := testNALU(NALUTypeIFrame, 300)
	pFrame := testNALU(NALUTypePFrame, 100)
	sei := testNALU(NALUTypePrefixSEI, 30)

	fu := testFU(idr, 120)
	if got := len(fu); got != 3 {
		t.Fatalf("len(fu) = %v, want %v", got, 3)
	}

	codec := &core.Codec{
		Name:      core.CodecH265,
		ClockRate: 90000,
		FmtpLine:  testFmtpLine,
	}

	aus := testDepay(codec,
		testAU(testAP(vps, sps, pps), fu[0], fu[1], fu[2]),
		testAU(testAP(pFrame, sei)),
	)

	if got := len(aus); got != 2 {
		t.Fatalf("len(aus) = %v, want %v", got, 2)
	}

	// Parameter sets from the AP, without a second copy from the SDP.
	if want, got := h264.JoinNALU(vps, sps, pps, idr), aus[0]; !bytes.Equal(got, want) {
		t.Fatalf("aus[0] = %x, want %x", got, want)
	}
	if !IsKeyframe(aus[0]) {
		t.Fatalf("IsKeyframe(aus[0]) = false, want true")
	}
	if want, got := h264.JoinNALU(pFrame, sei), aus[1]; !bytes.Equal(got, want) {
		t.Fatalf("aus[1] = %x, want %x", got, want)
	}
}

func TestRTPDepayAggregationPacketBroken(t *testing.T) {
	vps, sps, pps := GetParameterSet(testFmtpLine)
	idr := testNALU(NALUTypeIFrame, 100)

	ap := testAP(vps, sps, pps)

	for _, tt := range []struct {
		name    string
		payload []byte
	}{
		{"empty", []byte{h265NaluAggregationPacketType << 1, 1}},
		{"short length", []byte{h265NaluAggregationPacketType << 1, 1, 0}},
		{"zero length", []byte{h265NaluAggregationPacketType << 1, 1, 0, 0}},
		{"short NALU", []byte{h265NaluAggregationPacketType << 1, 1, 0, 1, 0}},
		{"truncated NALU", ap[:len(ap)-1]},
		{"trailing byte", append(bytes.Clone(ap), 0)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			aus := testDepay(&core.Codec{},
				testAU(vps, tt.payload, idr),
				testAU(testAP(vps, sps, pps), idr),
			)

			if got := len(aus); got != 2 {
				t.Fatalf("len(aus) = %v, want %v", got, 2)
			}

			// No buffered NALUs from before or inside the broken AP.
			if want, got := h264.JoinNALU(idr), aus[0]; !bytes.Equal(got, want) {
				t.Fatalf("aus[0] = %x, want %x", got, want)
			}

			// The next access unit is unaffected.
			if want, got := h264.JoinNALU(vps, sps, pps, idr), aus[1]; !bytes.Equal(got, want) {
				t.Fatalf("aus[1] = %x, want %x", got, want)
			}
		})
	}
}

func TestRTPDepayMarkedSEI(t *testing.T) {
	// Haima cameras end access units with small marked SEI packets.
	vps, sps, pps := GetParameterSet(testFmtpLine)
	idr := testNALU(NALUTypeIFrame, 300)
	pFrame1 := testNALU(NALUTypePFrame, 300)
	pFrame2 := testNALU(NALUTypePFrame, 100)
	prefixSEI := testNALU(NALUTypePrefixSEI, 70)
	suffixSEI := testNALU(NALUTypeSuffixSEI, 20)

	fuI := testFU(idr, 120)
	fuP := testFU(pFrame1, 120)

	aus := testDepay(&core.Codec{},
		testAU(vps, sps, pps, fuI[0], fuI[1], fuI[2], prefixSEI),
		testAU(fuP[0], fuP[1], fuP[2], prefixSEI),
		testAU(pFrame2, suffixSEI),
		testAU(testAP(vps, sps, pps), fuI[0], fuI[1], fuI[2], prefixSEI),
	)

	if got := len(aus); got != 4 {
		t.Fatalf("len(aus) = %v, want %v", got, 4)
	}
	if want, got := h264.JoinNALU(vps, sps, pps, idr, prefixSEI), aus[0]; !bytes.Equal(got, want) {
		t.Fatalf("aus[0] = %x, want %x", got, want)
	}
	if !IsKeyframe(aus[0]) {
		t.Fatalf("IsKeyframe(aus[0]) = false, want true")
	}
	if want, got := h264.JoinNALU(pFrame1, prefixSEI), aus[1]; !bytes.Equal(got, want) {
		t.Fatalf("aus[1] = %x, want %x", got, want)
	}
	if want, got := h264.JoinNALU(pFrame2, suffixSEI), aus[2]; !bytes.Equal(got, want) {
		t.Fatalf("aus[2] = %x, want %x", got, want)
	}
	if want, got := h264.JoinNALU(vps, sps, pps, idr, prefixSEI), aus[3]; !bytes.Equal(got, want) {
		t.Fatalf("aus[3] = %x, want %x", got, want)
	}
}

func TestRTPDepayMarkedNALUnits(t *testing.T) {
	// RtspServer https://github.com/AlexxIT/go2rtc/issues/244
	// sends marked VPS, marked SPS, marked PPS, marked SEI, marked IFrame.
	vps, sps, pps := GetParameterSet(testFmtpLine)
	idr := testNALU(NALUTypeIFrame, 300)
	sei := testNALU(NALUTypePrefixSEI, 30)

	fu := testFU(idr, 120)

	aus := testDepay(&core.Codec{},
		testAU(vps),
		testAU(sps),
		testAU(pps),
		testAU(sei),
		testAU(fu[0], fu[1], fu[2]),
	)

	if got := len(aus); got != 1 {
		t.Fatalf("len(aus) = %v, want %v", got, 1)
	}

	// SEI before picture data is skipped without breaking the sequence.
	if want, got := h264.JoinNALU(vps, sps, pps, idr), aus[0]; !bytes.Equal(got, want) {
		t.Fatalf("aus[0] = %x, want %x", got, want)
	}
}

func TestRTPDepayInterruptedFU(t *testing.T) {
	idr := testNALU(NALUTypeIFrame, 300)
	pFrame := testNALU(NALUTypePFrame, 100)
	sei := testNALU(NALUTypePrefixSEI, 30)
	fu := testFU(idr, 120)

	for _, tt := range []struct {
		name    string
		payload []byte
	}{
		{"AP", testAP(pFrame, sei)},
		{"SEI", sei},
		{"VPS", testNALU(NALUTypeVPS, 20)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			aus := testDepay(&core.Codec{},
				testAU(fu[0], tt.payload),
				testAU(fu[1], fu[2]),
				testAU(pFrame),
			)

			// A non-FU packet interrupts the unfinished NALU.
			// Its remaining FU fragments must also be discarded.
			if got := len(aus); got != 1 {
				t.Fatalf("len(aus) = %v, want %v", got, 1)
			}
			if want, got := h264.JoinNALU(pFrame), aus[0]; !bytes.Equal(got, want) {
				t.Fatalf("aus[0] = %x, want %x", got, want)
			}
		})
	}
}

func TestRTPDepayMarkedSEIAfterPacketLoss(t *testing.T) {
	idr := testNALU(NALUTypeIFrame, 100)
	sei := testNALU(NALUTypePrefixSEI, 30)
	pFrame := testNALU(NALUTypePFrame, 100)

	var aus [][]byte

	depay := RTPDepay(&core.Codec{}, func(packet *rtp.Packet) {
		aus = append(aus, bytes.Clone(packet.Payload))
	})

	depay(&rtp.Packet{
		Header:  rtp.Header{SequenceNumber: 1},
		Payload: idr,
	})

	// Packet 2 is lost. The SEI must not complete a broken access unit.
	depay(&rtp.Packet{
		Header:  rtp.Header{SequenceNumber: 3, Marker: true},
		Payload: sei,
	})

	if got := len(aus); got != 0 {
		t.Fatalf("len(aus) = %v, want %v", got, 0)
	}

	// Recover on the next access unit.
	depay(&rtp.Packet{
		Header:  rtp.Header{SequenceNumber: 4, Marker: true},
		Payload: pFrame,
	})

	if got := len(aus); got != 1 {
		t.Fatalf("len(aus) = %v, want %v", got, 1)
	}
	if want, got := h264.JoinNALU(pFrame), aus[0]; !bytes.Equal(got, want) {
		t.Fatalf("aus[0] = %x, want %x", got, want)
	}
}

func TestRTPPayDepayAggregation(t *testing.T) {
	vps, sps, pps := GetParameterSet(testFmtpLine)
	idr := testNALU(NALUTypeIFrame, 100)
	sei := testNALU(NALUTypePrefixSEI, 30)

	payload := h264.JoinNALU(vps, sps, pps, idr, sei)

	var aus [][]byte
	var packets int

	depay := RTPDepay(&core.Codec{}, func(packet *rtp.Packet) {
		aus = append(aus, bytes.Clone(packet.Payload))
	})

	pay := RTPPay(1472, func(packet *rtp.Packet) {
		packets++

		// All NALUs fit into one aggregation packet.
		if got := (packet.Payload[0] >> 1) & 0x3F; got != byte(h265NaluAggregationPacketType) {
			t.Fatalf("(packet.Payload[0]>>1)&0x3F = %v, want %v", got, byte(h265NaluAggregationPacketType))
		}

		depay(packet)
	})

	pay(&rtp.Packet{
		Header: rtp.Header{
			Version: h264.RTPPacketVersionAVC,
		},
		Payload: payload,
	})

	if got := packets; got != 1 {
		t.Fatalf("packets = %v, want %v", got, 1)
	}
	if got := len(aus); got != 1 {
		t.Fatalf("len(aus) = %v, want %v", got, 1)
	}
	if want, got := payload, aus[0]; !bytes.Equal(got, want) {
		t.Fatalf("aus[0] = %x, want %x", got, want)
	}
}

// testNALU returns a NAL unit with header and payload of the given size.
func testNALU(nuType byte, size int) []byte {
	b := make([]byte, 2+size)
	b[0] = nuType << 1
	b[1] = 1 // TID

	for i := 2; i < len(b); i++ {
		b[i] = byte(i)
	}

	return b
}

// testAP joins NAL units into one Aggregation Packet (RFC 7798 4.4.2).
func testAP(nalus ...[]byte) []byte {
	b := []byte{h265NaluAggregationPacketType << 1, 1}

	for _, nalu := range nalus {
		b = binary.BigEndian.AppendUint16(b, uint16(len(nalu)))
		b = append(b, nalu...)
	}

	return b
}

// testFU splits a NAL unit into Fragmentation Units (RFC 7798 4.4.3).
func testFU(nalu []byte, size int) (payloads [][]byte) {
	nuType := (nalu[0] >> 1) & 0x3F

	for b := nalu[2:]; len(b) > 0; {
		n := min(size, len(b))
		header := nuType

		if len(payloads) == 0 {
			header |= 0x80 // start
		}
		if n == len(b) {
			header |= 0x40 // end
		}

		payload := []byte{nalu[0]&0x81 | NALUTypeFU<<1, nalu[1], header}
		payloads = append(payloads, append(payload, b[:n]...))
		b = b[n:]
	}

	return
}

// testAU returns RTP packets with the marker on the last packet.
func testAU(payloads ...[]byte) []*rtp.Packet {
	packets := make([]*rtp.Packet, len(payloads))

	for i, payload := range payloads {
		packets[i] = &rtp.Packet{Payload: payload}
	}

	packets[len(packets)-1].Marker = true

	return packets
}

// testDepay returns AVCC access units from consecutive RTP packets.
func testDepay(codec *core.Codec, aus ...[]*rtp.Packet) (payloads [][]byte) {
	depay := RTPDepay(codec, func(packet *rtp.Packet) {
		// RTPDepay reuses its buffer for the next access unit.
		payloads = append(payloads, bytes.Clone(packet.Payload))
	})

	var seq uint16 = 65530 // check rollover

	for _, au := range aus {
		for _, packet := range au {
			packet.Version = 2
			packet.SequenceNumber = seq
			seq++
			depay(packet)
		}
	}

	return
}

// Dahua / CP Plus: the slices of a picture arrive as one NAL unit separated by
// start codes, parameter sets with a trailing zero byte.
func TestRTPDepaySplitsStartCodesInNALU(t *testing.T) {
	var output *rtp.Packet
	depay := RTPDepay(&core.Codec{}, func(packet *rtp.Packet) {
		output = packet
	})

	vps := []byte{0x40, 0x01, 0x0C, 0x01, 0x00}                               // VPS + trailing zero
	slice1 := []byte{0x26, 0x01, 0xAF, 0x11}                                  // IDR, first slice
	slice2 := []byte{0x26, 0x01, 0x2F, 0x22}                                  // IDR, second slice
	idr := append(append(append([]byte{}, slice1...), 0, 0, 0, 1), slice2...) // 4-byte start code inside

	depay(&rtp.Packet{Header: rtp.Header{SequenceNumber: 1}, Payload: vps})
	depay(&rtp.Packet{Header: rtp.Header{SequenceNumber: 2}, Payload: []byte{0x62, 1, 0x80 | NALUTypeIFrame, idr[2], idr[3], idr[4]}})
	depay(&rtp.Packet{Header: rtp.Header{SequenceNumber: 3, Marker: true}, Payload: append([]byte{0x62, 1, 0x40 | NALUTypeIFrame}, idr[5:]...)})

	if output == nil {
		t.Fatal("no output")
	}
	want := h264.JoinNALU(vps[:4], slice1, slice2)
	if !bytes.Equal(output.Payload, want) {
		t.Fatalf("payload = %x, want %x", output.Payload, want)
	}
}

// A well-formed access unit is passed on as it is, also when a length prefix
// itself contains 00 00 01 (a NAL unit of 256 bytes).
func TestRTPDepayKeepsWellFormedNALU(t *testing.T) {
	var output *rtp.Packet
	depay := RTPDepay(&core.Codec{}, func(packet *rtp.Packet) {
		output = packet
	})

	nalu := append([]byte{0x02, 0x01}, bytes.Repeat([]byte{0xAA}, 254)...)
	depay(&rtp.Packet{Header: rtp.Header{SequenceNumber: 1, Marker: true}, Payload: nalu})

	if output == nil {
		t.Fatal("no output")
	}
	if want := h264.JoinNALU(nalu); !bytes.Equal(output.Payload, want) {
		t.Fatalf("payload changed: %x", output.Payload[:8])
	}
}
