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
