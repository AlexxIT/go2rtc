package baichuan

import (
	"encoding/binary"
	"strings"
	"testing"
)

func TestMediaParserRecoversRejectedVideoHeader(t *testing.T) {
	for _, field := range []int{4, 8, 12} {
		bad := recoveryPFixture("H264")[:mediaVideoHeaderSize]
		binary.LittleEndian.PutUint32(bad[field:], ^uint32(0))
		p := newTestMediaParser(t, Limits{MaxMediaFrame: 128, MaxMediaBuffer: 256, MaxResync: 64})
		decoy := recoveryPFixture("H264")
		decoy[mediaVideoHeaderSize] = 1 // Invalid Annex B prefix.
		wire := append(append(bad, decoy...), recoveryPFixture("H265")...)
		appendMedia(t, p, wire[:len(wire)-5])
		packets := appendMedia(t, p, wire[len(wire)-5:], MediaDiscontinuity, MediaVideoP)
		if packets[1].Codec != "H265" {
			t.Fatalf("recovered wrong frame after invalid header field %d: %+v", field, packets[1])
		}
	}
}

func TestMediaParserRejectedVideoWindow(t *testing.T) {
	const window = 64
	for _, beyond := range []int{0, 1} {
		p := newTestMediaParser(t, Limits{MaxResync: window})
		offset := mediaVideoHeaderSize + window + beyond
		wire := makeVideoFixture(videoFrameFixture{
			magic: mediaPFrameMin, codec: "nope", payload: make([]byte, window+mediaRecoveryLookahead),
		})
		copy(wire[offset:], recoveryPFixture("H264"))
		copy(wire[offset+32:], infoFixture())
		packets, err := p.Append(wire)
		if beyond == 0 {
			if err != nil || len(packets) != 3 || packets[0].Kind != MediaDiscontinuity ||
				packets[1].Kind != MediaVideoP || packets[2].Kind != MediaInfo {
				t.Fatalf("failed to recover at window edge: packets=%+v err=%v", packets, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "unsupported video codec") || len(packets) != 0 {
			t.Fatalf("recovered beyond window: packets=%+v err=%v", packets, err)
		}
	}
}

func TestMediaParserAdjustsKeyframeBoundary(t *testing.T) {
	for _, short := range []bool{false, true} {
		p := newTestMediaParser(t, Limits{})
		video := videoFixture()[:35]
		if short {
			binary.LittleEndian.PutUint32(video[8:12], 100)
		}
		fixture := append(video, infoFixture()...)
		if short {
			appendMedia(t, p, fixture)
			fixture = make([]byte, 140-len(fixture))
		}
		packets := appendMedia(t, p, fixture, MediaVideoI, MediaInfo)
		stats := p.Stats()
		if string(packets[0].Data) != "\x01\x02\x03" || packets[0].ShortVideo != short ||
			stats.BoundaryAdjustments != 1 || (stats.ShortVideoUnits == 1) != short {
			t.Fatalf("bad recovery with short=%t: packet=%+v stats=%+v", short, packets[0], stats)
		}
	}
}

func TestMediaParserRecoversCorroboratedPBoundary(t *testing.T) {
	fixture := brokenPWithAAC()
	p := newTestMediaParser(t, Limits{})
	appendMedia(t, p, fixture[:100])
	appendMedia(t, p, fixture[100:], MediaDiscontinuity, MediaAAC, MediaInfo, MediaInfo)

	fixture[48+8+4] = 2 // AAC size differs from ADTS.
	p = newTestMediaParser(t, Limits{})
	packets, err := p.Append(fixture)
	requireNoError(t, err)
	if len(packets) != 3 || packets[0].Kind != MediaDiscontinuity || packets[1].Kind != MediaInfo || packets[2].Kind != MediaInfo {
		t.Fatalf("invalid AAC anchor disrupted recovery: %+v", packets)
	}
}

func TestMediaParserRecoversADPCMUnderflow(t *testing.T) {
	p := newTestMediaParser(t, Limits{})
	b := makeADPCMFixture(nil, 2, 0)
	appendMedia(t, p, append(b, infoFixture()...), MediaDiscontinuity, MediaInfo)
}

func TestMediaParserRecoversInconsistentAudioSize(t *testing.T) {
	p := newTestMediaParser(t, Limits{})
	b := makeAACFixture([]byte{0, 0}, 2)
	binary.LittleEndian.PutUint16(b[6:8], 3)
	appendMedia(t, p, append(b, infoFixture()...), MediaDiscontinuity, MediaInfo)
}
