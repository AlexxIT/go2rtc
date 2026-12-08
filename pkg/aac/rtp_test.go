package aac

import (
	"bytes"
	"encoding/hex"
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
	RTPDepay(func(packet *core.Packet) {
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
			RTPDepay(func(*core.Packet) { called = true })(packet)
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

func TestRTPPaySamples(t *testing.T) {
	var packets []*rtp.Packet
	pay := RTPPaySamples(480, func(packet *rtp.Packet) {
		packets = append(packets, packet)
	})

	for i := 0; i < 3; i++ {
		pay(&rtp.Packet{Header: rtp.Header{Version: RTPPacketVersionAAC}, Payload: make([]byte, 100)})
	}

	require.Len(t, packets, 3)
	for i, packet := range packets {
		require.Equal(t, uint16(i), packet.SequenceNumber)
		require.Equal(t, uint32(i*480), packet.Timestamp)
		// one AU-header: 16 bits of headers, then size 100 << 3, index 0
		require.Equal(t, []byte{0x00, 0x10, 0x03, 0x20}, packet.Payload[:4])
		require.Len(t, packet.Payload, 104)
	}
}
