package baichuan

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestRecoverAudio(t *testing.T) {
	audio := recoveryAACFixture()
	wire := append(append([]byte{9}, audio...), infoFixture()...)
	original := bytes.Clone(wire)
	stop := errors.New("stop")
	count := 0
	err := RecoverAudio(wire, func(packet MediaPacket) error {
		count++
		if packet.Kind != MediaAAC || !bytes.Equal(packet.Data, audio[8:]) {
			t.Fatalf("unexpected recovered packet: %+v", packet)
		}
		return stop
	})
	if err != stop || count != 1 || !bytes.Equal(wire, original) {
		t.Fatalf("packets=%d err=%v input changed=%t", count, err, !bytes.Equal(wire, original))
	}
}

func TestRecoverAudioShortVideoEndpoint(t *testing.T) {
	audio := makeAACFixture([]byte{0xff, 0xf1, 0x50, 0x80, 0x01, 0x20, 0x00, 0x55, 0x66}, 9)
	for _, test := range []struct {
		name  string
		data  []byte
		short bool
		want  int
	}{
		{"uncorroborated", audio[:17], false, 0},
		{"short video", audio[:17], true, 1},
		{"truncated ADTS", audio[:16], true, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			count := 0
			err := (MediaPacket{Data: test.data, ShortVideo: test.short}).RecoverAudio(func(packet MediaPacket) error {
				count++
				if packet.Kind != MediaAAC || !bytes.Equal(packet.Data, audio[8:17]) {
					t.Fatalf("unexpected recovered packet: %+v", packet)
				}
				return nil
			})
			if err != nil || count != test.want {
				t.Fatalf("recovered %d packets, want %d, err=%v", count, test.want, err)
			}
		})
	}
}

func TestRecoverAudioLimits(t *testing.T) {
	audio, successor := recoveryAACFixture(), infoFixture()
	wire := append(bytes.Repeat(audio, maxMediaPackets+1), successor...)
	count := 0
	yield := func(MediaPacket) error { count++; return nil }
	if err := RecoverAudio(wire, yield); err == nil || !strings.Contains(err.Error(), "recovered audio count exceeds limit") ||
		count != maxMediaPackets {
		t.Fatalf("packet limit: recovered=%d err=%v", count, err)
	}
	count = 0
	large := make([]byte, defaultMaxMediaFrame+1)
	copy(large, wire)
	if err := RecoverAudio(large, yield); err == nil || !strings.Contains(err.Error(), "rejected video exceeds limit") || count != 0 {
		t.Fatalf("frame limit: recovered=%d err=%v", count, err)
	}
}
