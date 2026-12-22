package reolink

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/baichuan"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
)

func (m *mediaPipeline) configureVideo(packet baichuan.MediaPacket) error {
	payload := annexb.EncodeToAVCC(packet.Data)
	if !validVideoConfig(packet.Codec, payload) {
		return mediaErrorf("reolink: invalid %s keyframe", packet.Codec)
	}
	return m.configureVideoPayload(packet.Codec, payload)
}

func configuredPipeline(t *testing.T, packets ...baichuan.MediaPacket) *mediaPipeline {
	t.Helper()
	m := &mediaPipeline{}
	configurePipeline(t, m, packets...)
	return m
}

func configurePipeline(t *testing.T, m *mediaPipeline, packets ...baichuan.MediaPacket) {
	t.Helper()
	for _, packet := range packets {
		var err error
		switch packet.Kind {
		case baichuan.MediaVideoI:
			err = m.configureVideo(packet)
		case baichuan.MediaAAC:
			err = m.configureAudio(packet)
		default:
			t.Fatalf("cannot configure pipeline with media kind %d", packet.Kind)
		}
		if err != nil {
			t.Fatalf("configure media kind %d: %v", packet.Kind, err)
		}
	}
}

func annexB(nalus ...[]byte) []byte {
	var data []byte
	for _, nalu := range nalus {
		data = append(data, 0, 0, 0, 1)
		data = append(data, nalu...)
	}
	return data
}

func TestProbeH264AdvertisesCompleteParameterSets(t *testing.T) {
	sps0, pps0 := []byte{0x67, 0x64, 0, 0x16, 0x80}, []byte{0x68, 0xe0, 0x80}
	sps1, pps1 := []byte{0x67, 0x64, 0, 0x1f, 0x50}, []byte{0x68, 0x49}
	pps1ForSPS0 := []byte{0x68, 0x58}
	idr0, idr1 := []byte{0x65, 0xbc}, []byte{0x65, 0xb5}
	// A long first_mb_in_slice value exercises emulation prevention in the header.
	escapedIDR1 := []byte{0x65, 0, 0, 3, 1, 0, 0, 3, 0, 0xd4}
	for _, test := range []struct {
		name string
		nals [][]byte
		idr  []byte
		want [][]byte
	}{
		{"PPS first", [][]byte{pps0, sps0}, idr0, [][]byte{sps0, pps0}},
		{"multiple sets", [][]byte{pps1, pps0, sps0, sps1, pps0}, idr0, [][]byte{sps0, pps0, sps1, pps1}},
		{"unused SPS first", [][]byte{sps1, sps0, pps0}, idr0, [][]byte{sps0, pps0, sps1}},
		{"unused PPS first", [][]byte{sps0, pps1, pps0}, idr0, [][]byte{sps0, pps0, pps1}},
		{"active second pair", [][]byte{sps0, pps0, sps1, pps1}, idr1, [][]byte{sps1, pps1, sps0, pps0}},
		{"escaped slice header", [][]byte{sps0, pps0, sps1, pps1}, escapedIDR1, [][]byte{sps1, pps1, sps0, pps0}},
		{"active second PPS", [][]byte{sps0, pps0, pps1ForSPS0}, idr1, [][]byte{sps0, pps1ForSPS0, pps0}},
		{"unknown PPS", [][]byte{sps0, pps0, sps1, pps1}, []byte{0x65, 0xb7}, [][]byte{sps0, pps0, sps1, pps1}},
		{"truncated slice header", [][]byte{sps0, pps0, sps1, pps1}, []byte{0x65, 0x80}, [][]byte{sps0, pps0, sps1, pps1}},
	} {
		t.Run(test.name, func(t *testing.T) {
			pipeline := &mediaPipeline{}
			data := annexB(append(test.nals, test.idr)...)
			packet := baichuan.MediaPacket{Kind: baichuan.MediaVideoI, Codec: "H264", Data: data}
			if err := pipeline.probeVideo(packet); err != nil || pipeline.videoMedia == nil {
				t.Fatalf("probe did not configure H264: %v", err)
			}
			fmtp := pipeline.videoMedia.Codecs[0].FmtpLine
			prefix := fmt.Sprintf("packetization-mode=1;profile-level-id=%x;sprop-parameter-sets=", test.want[0][1:4])
			if !strings.HasPrefix(fmtp, prefix) {
				t.Fatalf("invalid H264 fmtp: %q", fmtp)
			}
			sets := strings.Split(strings.TrimPrefix(fmtp, prefix), ",")
			if len(sets) != len(test.want) {
				t.Fatalf("got %d sets, want %d", len(sets), len(test.want))
			}
			for i, set := range sets {
				data, err := base64.StdEncoding.DecodeString(set)
				if err != nil || !bytes.Equal(data, test.want[i]) {
					t.Fatalf("parameter set %d: %x, %v", i, data, err)
				}
			}
			sps, pps := h264.GetParameterSet(fmtp)
			if !bytes.Equal(sps, test.want[0]) || !bytes.Equal(pps, test.want[1]) {
				t.Fatalf("existing consumers read SPS=%x PPS=%x", sps, pps)
			}
		})
	}
}

func TestWritePacketChecksH264InterFrameParameters(t *testing.T) {
	sps, pps := []byte{0x67, 0x64, 0, 0x16, 0x80}, []byte{0x68, 0xee, 0x3c, 0x80}
	changed := []byte{0x68, 0xee, 0x3c, 0x81}
	idr, delta := []byte{0x65, 0x80}, []byte{0x41, 0x80}
	for _, test := range []struct {
		name string
		nals [][]byte
	}{
		{"PPS only", [][]byte{changed, delta}},
		{"complete sets", [][]byte{sps, changed, delta}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var ts uint32
			packet := func(kind baichuan.MediaKind, nalus ...[]byte) baichuan.MediaPacket {
				ts += 50_000
				return baichuan.MediaPacket{Kind: kind, Codec: "H264", Timestamp: ts, Data: annexB(nalus...)}
			}
			pipeline := &mediaPipeline{}
			requireNoError(t, pipeline.configureVideo(packet(baichuan.MediaVideoI, sps, pps, idr)))
			check := func(p baichuan.MediaPacket, valid bool) {
				t.Helper()
				if frame, err := pipeline.videoFrame(p); err != nil || frame.valid() != valid {
					t.Fatalf("timestamp %d: frame=%v error=%v, want valid=%v", p.Timestamp, frame.valid(), err, valid)
				}
			}
			check(packet(baichuan.MediaVideoP, append(append([]byte(nil), pps...), 0), delta), true)
			check(packet(baichuan.MediaVideoP, test.nals...), false)
			check(packet(baichuan.MediaVideoP, delta), false)
			check(packet(baichuan.MediaVideoI, sps, pps, idr), true)
			check(packet(baichuan.MediaVideoP, delta), true)
			check(packet(baichuan.MediaVideoI, sps, changed, idr), false)
			check(packet(baichuan.MediaVideoP, test.nals...), false)
			_, err := pipeline.videoFrame(packet(baichuan.MediaVideoI, sps, changed, idr))
			if err == nil || !strings.Contains(err.Error(), "parameter sets changed") {
				t.Fatalf("confirmed configuration change did not trigger reconnect: %v", err)
			}
		})
	}
}

func TestConfigureVideoBoundsH264ParameterSets(t *testing.T) {
	data := excessH264Keyframe(t)
	err := (&mediaPipeline{}).configureVideo(baichuan.MediaPacket{
		Kind: baichuan.MediaVideoI, Codec: "H264", Data: data,
	})
	if err == nil || !strings.Contains(err.Error(), "parameter sets exceed 64") {
		t.Fatalf("unexpected parameter-set limit error: %v", err)
	}
}

func h264TestNALUs(t *testing.T) (sps, pps, idr []byte) {
	t.Helper()
	sps, err := base64.StdEncoding.DecodeString("Z2QAFqwa0BQF/yzcBAQFAAADAAEAAAMAHo8UIqA=")
	requireNoError(t, err)
	return sps, []byte{0x68, 0xee, 0x3c, 0x80}, []byte{0x65, 0}
}

func excessH264Keyframe(t *testing.T) []byte {
	t.Helper()
	sps, pps, idr := h264TestNALUs(t)
	return append(bytes.Repeat(annexB(sps), 64), annexB(pps, idr)...)
}

func testVideoKeyframe(codec string, timestamp uint32) baichuan.MediaPacket {
	if codec == "H264" {
		return testH264Keyframe(timestamp)
	}
	return baichuan.MediaPacket{
		Kind: baichuan.MediaVideoI, Codec: "H265", Timestamp: timestamp,
		Data: []byte{
			0, 0, 0, 1, 0x40, 1, 0x80,
			0, 0, 0, 1, 0x42, 1, 0x80,
			0, 0, 0, 1, 0x44, 1, 0x80,
			0, 0, 0, 1, 0x26, 1, 0x80,
		},
	}
}

func testVideoPFrame(codec string, timestamp uint32) baichuan.MediaPacket {
	if codec == "H264" {
		return testH264PFrame(timestamp)
	}
	return baichuan.MediaPacket{
		Kind: baichuan.MediaVideoP, Codec: "H265", Timestamp: timestamp,
		Data: []byte{0, 0, 0, 1, 2, 1, 0x80},
	}
}
