package reolink

import (
	"bytes"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/baichuan"
)

func TestH265ParameterSetTransitions(t *testing.T) {
	pipeline := configuredPipeline(t, testVideoKeyframe("H265", 0))
	first, err := pipeline.frame(testVideoKeyframe("H265", 1_000_000))
	requireNoError(t, err)
	if !first.valid() {
		t.Fatal("initial HEVC keyframe did not reach output")
	}

	compound := testH265CompoundFrame(1_050_000)
	if got, err := pipeline.frame(compound); err != nil || got.valid() {
		t.Fatalf("compound keyframe entered output: valid=%t err=%v", got.valid(), err)
	}

	multislice := testVideoKeyframe("H265", 1_100_000)
	multislice.Data = append(multislice.Data, 0, 0, 0, 1, 0x26, 1, 0x40)
	newParameters := bytes.Clone(multislice.Data)
	newParameters[5] ^= 8 // Change the VPS layer ID.
	if got, err := pipeline.frame(multislice); err != nil || !got.valid() {
		t.Fatalf("stable multislice keyframe failed to resynchronize: valid=%t err=%v", got.valid(), err)
	}

	for i := range 2 {
		changed := multislice
		changed.Data = bytes.Clone(newParameters)
		changed.Timestamp = 1_150_000 + uint32(i)*50_000
		got, err := pipeline.frame(changed)
		if i == 0 && (got.valid() || err != nil) {
			t.Fatalf("first changed keyframe entered output: valid=%t err=%v", got.valid(), err)
		}
		if i == 1 && (got.valid() || err == nil || !strings.Contains(err.Error(), "parameter sets changed")) {
			t.Fatalf("confirmed parameter change did not request reconnect: valid=%t err=%v", got.valid(), err)
		}
	}
}

func testH265CompoundFrame(timestamp uint32) baichuan.MediaPacket {
	packet := testVideoKeyframe("H265", timestamp)
	packet.Data = append(packet.Data, annexB(
		[]byte{2, 1, 0x80}, []byte{2, 1, 0x80}, []byte{2, 1, 0x80},
	)...)
	return packet
}

func TestH265RequiresPictureAndKnownParameters(t *testing.T) {
	vps, sps, pps := []byte{0x40, 1, 0x80}, []byte{0x42, 1, 0x80}, []byte{0x44, 1, 0x80}
	idr, orphan, delta := []byte{0x26, 1, 0x80}, []byte{0x26, 1, 0x40}, []byte{2, 1, 0x80}
	for _, data := range [][]byte{annexB(vps, sps, pps[:2], idr), annexB(vps, sps, pps, orphan)} {
		if validVideoConfig("H265", encodeAnnexBToAVCC("H265", data)) {
			t.Fatal("incomplete HEVC keyframe configured video")
		}
	}
	m := configuredPipeline(t, testVideoKeyframe("H265", 0))
	var ts uint32
	check := func(kind baichuan.MediaKind, want bool, nalus ...[]byte) {
		t.Helper()
		ts += 50_000
		before := m.videoTS
		frame, err := m.frame(baichuan.MediaPacket{Kind: kind, Codec: "H265", Timestamp: ts, Data: annexB(nalus...)})
		if err != nil || frame.valid() != want || !want && m.videoTS != before {
			t.Fatalf("timestamp %d: valid=%t clock=%+v err=%v", ts, frame.valid(), m.videoTS, err)
		}
	}
	check(baichuan.MediaVideoI, true, vps, sps, pps, idr)
	check(baichuan.MediaVideoP, false, pps)
	check(baichuan.MediaVideoP, true, pps, delta)
	check(baichuan.MediaVideoP, false, []byte{0x44, 1, 0x81}, delta)
	check(baichuan.MediaVideoP, false, delta)
	check(baichuan.MediaVideoI, false, vps, sps, pps, orphan)
	check(baichuan.MediaVideoP, false, delta)
	check(baichuan.MediaVideoI, true, vps, sps, pps, idr, orphan)
}

func TestH264RejectsUnescapedSliceData(t *testing.T) {
	bad := testH264Keyframe(1_050_000)
	bad.Data = append(bad.Data, 0x55, 0, 0, 0, 0x7e)
	var fresh mediaPipeline
	if err := fresh.probeVideo(bad); err != nil || fresh.videoMedia != nil {
		t.Fatalf("malformed IDR changed probe state: %v", err)
	}
	m := configuredPipeline(t, testH264Keyframe(0))
	check := func(packet baichuan.MediaPacket, valid, malformed bool) {
		t.Helper()
		before := m.videoTS
		frame, err := m.frame(packet)
		if err != nil || frame.valid() != valid || frame.malformed != malformed || !valid && m.videoTS != before {
			t.Fatalf("timestamp %d: valid=%t malformed=%t clock=%+v err=%v", packet.Timestamp, frame.valid(), frame.malformed, m.videoTS, err)
		}
	}
	check(testH264Keyframe(1_000_000), true, false)
	check(bad, false, true)
	check(testH264PFrame(1_100_000), false, false)
	good := testH264Keyframe(1_150_000)
	good.Data = append(good.Data, annexB([]byte{0x65, 0x40, 0, 0, 3, 0, 0x80, 0, 0, 0})...)
	check(good, true, false)
	bad = testH264PFrame(1_200_000)
	bad.Data = append(bad.Data, 0, 0, 0, 0x7e)
	check(bad, false, true)
	check(testH264PFrame(1_250_000), false, false)
	check(testH264Keyframe(1_300_000), true, false)
}
