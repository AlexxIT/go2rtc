package reolink

import (
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/baichuan"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

func TestProfileDeliversOnlyEnabledTracks(t *testing.T) {
	for _, tc := range []struct {
		kind, disabled string
	}{
		{core.KindVideo, "audio"},
		{core.KindAudio, "video"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			p, _, _ := dialFake(t, "reolink://admin:secret@camera/main?backchannel=0&"+tc.disabled+"=0")
			defer p.Stop()
			medias := p.GetMedias()
			if len(medias) != 1 || medias[0].Kind != tc.kind || len(p.Receivers) != 1 {
				t.Fatalf("unexpected advertised media: %v", medias)
			}
			receiver, err := p.GetTrack(medias[0], medias[0].Codecs[0])
			requireNoError(t, err)
			if receiver != p.Receivers[0] {
				t.Fatal("GetTrack returned a different receiver")
			}
			packets := make(chan *rtp.Packet, 2)
			tapReceiver(receiver, packets)
			startTestProducer(p)
			recvRTP(t, packets, tc.kind)
		})
	}
}

func TestRegistryBackchannelOnlySource(t *testing.T) {
	format := baichuan.TalkFormat{SampleRate: 16000, SamplesPerBlock: 1016}
	opener := &fakeProfileOpener{talk: &format}
	registry := testRegistry(opener.open)
	producer := dialTestProducer(t, registry, "reolink://admin:secret@camera/sub?video=0&audio=false")
	if len(producer.Receivers) != 0 || len(producer.Medias) != 1 ||
		producer.Medias[0].Direction != core.DirectionSendonly {
		t.Fatalf("unexpected backchannel-only medias=%v receivers=%d", producer.Medias, len(producer.Receivers))
	}
	checkProducerStop(t, producer)
	if !opener.input(0).closed.Load() {
		t.Fatal("backchannel-only stop returned before preview closed")
	}
}

func TestRegistryRejectsUnsupportedBackchannelOnlySource(t *testing.T) {
	opener := &fakeProfileOpener{}
	registry := testRegistry(opener.open)
	_, err := registry.Dial("reolink://admin:secret@camera/sub?video=0&audio=0")
	if err == nil || !strings.Contains(err.Error(), "requires camera talkback") {
		t.Fatalf("unexpected unsupported backchannel result: %v", err)
	}
	if opener.count() != 1 || !opener.input(0).closed.Load() {
		t.Fatal("unsupported backchannel-only source leaked its preview")
	}
	registry.mu.Lock()
	cameras := len(registry.cameras)
	registry.mu.Unlock()
	if cameras != 0 {
		t.Fatalf("unsupported backchannel-only source retained %d cameras", cameras)
	}
}
