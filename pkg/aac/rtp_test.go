package aac

import (
	"bytes"
	"encoding/hex"
	"slices"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

func TestRTPBuggyAAC(t *testing.T) {
	// Compatibility case for cameras that send ADTS directly.
	// https://github.com/AlexxIT/go2rtc/issues/1328
	payload, err := hex.DecodeString("fff16080431ffc211ad4458aa309a1c0a8761a230502b7c74b2b5499252a010555e32e460128303c8ace4fd3260d654a424f7e7c65eddc96735fc6f1ac0edf94fdefa0e0bd6370da1c07b9c0e77a9d6e86b196a1ac7439dcafadcffcf6d89f60ac67f8884868e931383ad3e40cf5495470d1f606ef6f7624d285b951ebfa0e42641ab98f1371182b237d14f1bd16ad714fa2f1c6a7d23ebde7a0e34a2eca156a608a4caec49d9dca4b6fe2a09e9cdbf762c5b4148a3914abb7959c991228b0837b5988334b9fc18b8fac689b5ca1e4661573bbb8b253a86cae7ec14ace49969a9a76fd571ab6e650764cb59114d61dcedf07ac61b39e4ac66adebfd0d0ab45d518dd3c161049823f150864d977cf0855172ac8482e4b25fe911325d19617558c5405af74aff5492e4599bee53f2dbdf0503730af37078550f84c956b7ee89aae83c154fa2fa6e6792c5ddd5cd5cf6bb96bf055fee7f93bed59ffb039daee5ea7e5593cb194e9091e417c67d8f73026a6a6ae056e808f7c65c03d1b9197d3709ceb63bc7b979f7ba71df5e7c6395d99d6ea229000a6bc16fb4346d6b27d32f5d8d1200736d9366d59c0c9547210813b602473da9c46f9015bbb37594c1dd90cd6a36e96bd5d6a1445ab93c9e65505ec2c722bb4cc27a10600139a48c83594dde145253c386f6627d8c6e5102fe3828a590c709bc87f55b37e97d1ae72b017b09c6bb2c13299817bb45cc67318e10b6822075b97c6a03ec1c0")
	if err != nil {
		t.Fatal(err)
	}
	packet := &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			Marker:         true,
			SequenceNumber: 36944,
			Timestamp:      4217191328,
			SSRC:           12892774,
		},
		Payload: payload,
	}

	var packets int
	RTPDepay(nil, func(packet *core.Packet) {
		packets++
		if want := payload[ADTSHeaderSize:]; !bytes.Equal(packet.Payload, want) {
			t.Errorf("payload = %x, want %x", packet.Payload, want)
		}
	})(packet)
	if packets != 1 {
		t.Fatalf("packets = %d, want 1", packets)
	}
}

func TestMalformedRTP(t *testing.T) {
	// AU-header-length fields are in bits. These cover absent/truncated headers,
	// unsupported partial AU headers, and AU sizes larger than the remaining data.
	tests := []struct {
		name    string
		payload []byte
	}{
		{name: "empty"},
		{name: "one byte", payload: []byte{0}},
		{name: "truncated header", payload: []byte{0, 16}},
		{name: "partial AU header", payload: []byte{0, 8, 0, 0}},
		{name: "oversized AU header section", payload: []byte{0, 32, 0, 0}},
		{name: "oversized AU", payload: []byte{0, 16, 0x08, 0x00, 1}},
	}

	codec := &core.Codec{FmtpLine: FMTP + "1408"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			packet := &rtp.Packet{Payload: tt.payload}
			RTPDepay(codec, func(*core.Packet) { called = true })(packet)
			if called {
				t.Fatalf("called = true, want false")
			}

			RTPToADTS(codec, func(*core.Packet) { called = true })(packet)
			if called {
				t.Fatalf("called = true, want false")
			}

			RTPTimeSize(tt.payload)
			if got := RTPToCodec(tt.payload); got != nil {
				t.Fatalf("RTPToCodec(tt.payload) = %v, want nil", got)
			}
		})
	}
}

func TestRTPDepayTimestamp(t *testing.T) {
	var timestamps []uint32
	depay := RTPDepay(nil, func(packet *core.Packet) {
		timestamps = append(timestamps, packet.Timestamp)
	})

	// Two one-byte AUs, crossing the 32-bit timestamp boundary.
	depay(&rtp.Packet{
		Header:  rtp.Header{Timestamp: 0xfffffc00},
		Payload: []byte{0, 32, 0, 8, 0, 8, 1, 2},
	})

	// One AU was lost: preserve the gap in the source clock.
	depay(&rtp.Packet{
		Header:  rtp.Header{Timestamp: 2048},
		Payload: []byte{0, 16, 0, 8, 3},
	})

	// Cameras sending ADTS directly must also retain the input timestamp.
	depay(&rtp.Packet{
		Header:  rtp.Header{Timestamp: 3072},
		Payload: []byte{0xff, 0xf1, 0x60, 0x40, 0x01, 0x1f, 0xfc, 4},
	})

	want := []uint32{0xfffffc00, 0, 2048, 3072}
	if !slices.Equal(timestamps, want) {
		t.Fatalf("timestamps = %v, want %v", timestamps, want)
	}
}

func TestRTPFrameLength(t *testing.T) {
	for _, tt := range []struct {
		name string
		conf string
		want uint32
	}{
		{"default", "", 1024},
		{"invalid", "zz", 1024},
		{"truncated", "f8ec", 1024},
		{"LC", "1408", 1024},
		{"LC short", "140c", 960},
		{"LD", hex.EncodeToString(EncodeConfig(TypeAACLD, 24000, 1, false)), 512},
		{"LD short", hex.EncodeToString(EncodeConfig(TypeAACLD, 24000, 1, true)), 480},
		{"ELD", "f8ec2000", 512},
		{"ELD short", "f8ec3000", 480},
	} {
		t.Run(tt.name, func(t *testing.T) {
			codec := &core.Codec{FmtpLine: FMTP + tt.conf}
			var timestamps []uint32
			depay := RTPDepay(codec, func(packet *core.Packet) {
				timestamps = append(timestamps, packet.Timestamp)
			})
			depay(&rtp.Packet{
				Header:  rtp.Header{Timestamp: 100},
				Payload: []byte{0, 32, 0, 8, 0, 8, 1, 2},
			})
			depay(&rtp.Packet{
				Header:  rtp.Header{Timestamp: 100 + 3*tt.want},
				Payload: []byte{0, 16, 0, 8, 3},
			})
			if want := []uint32{100, 100 + tt.want, 100 + 3*tt.want}; !slices.Equal(timestamps, want) {
				t.Fatalf("depay timestamps = %v, want %v", timestamps, want)
			}

			timestamps = nil
			pay := RTPPay(codec, func(packet *core.Packet) {
				timestamps = append(timestamps, packet.Timestamp)
			})
			for range 3 {
				pay(&rtp.Packet{Payload: []byte{1}})
			}
			if want := []uint32{0, tt.want, 2 * tt.want}; !slices.Equal(timestamps, want) {
				t.Fatalf("pay timestamps = %v, want %v", timestamps, want)
			}
		})
	}
}

func TestRTPPayTimestampGaps(t *testing.T) {
	tests := []struct {
		name string
		in   []uint32
		want []uint32
	}{
		{"steady", []uint32{500, 1524, 2548}, []uint32{0, 1024, 2048}},
		{"rounded timestamps", []uint32{0, 1056, 2016, 3072}, []uint32{0, 1024, 2048, 3072}},
		{"outage", []uint32{0, 1024, 481024, 482048}, []uint32{0, 1024, 481024, 482048}},
		{"no timestamps", []uint32{0, 0, 0, 0, 0, 0, 0}, []uint32{0, 1024, 2048, 3072, 4096, 5120, 6144}},
		{"restart, then outage", []uint32{900000, 901024, 0, 1024, 481024}, []uint32{0, 1024, 2048, 3072, 483072}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []uint32
			pay := RTPPay(&core.Codec{ClockRate: 48000}, func(packet *core.Packet) {
				got = append(got, packet.Timestamp)
			})
			for _, ts := range tt.in {
				pay(&rtp.Packet{Header: rtp.Header{Timestamp: ts}, Payload: []byte{1}})
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("timestamps = %v, want %v", got, tt.want)
			}
		})
	}
}
