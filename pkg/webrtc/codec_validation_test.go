package webrtc

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/sdp/v3"
	pion "github.com/pion/webrtc/v4"
)

func TestUnmatchedRemoteTrack(t *testing.T) {
	pc, err := pion.NewPeerConnection(pion.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	for _, mode := range []core.Mode{core.ModePassiveConsumer, core.ModePassiveProducer, core.ModeActiveProducer} {
		c := &Conn{pc: pc, Mode: mode}
		if media, codec := c.getMediaCodec(nil); media != nil || codec != nil {
			t.Fatalf("mode %v: unexpected match", mode)
		}
	}
}

func TestSendRecvFiltersNonMediaCodecs(t *testing.T) {
	md := &sdp.MediaDescription{
		MediaName: sdp.MediaName{Media: "audio", Formats: []string{"111", "126"}},
		Attributes: []sdp.Attribute{
			{Key: "sendrecv"},
			{Key: "mid", Value: "0"},
			{Key: "rtpmap", Value: "111 opus/48000/2"},
			{Key: "rtpmap", Value: "126 telephone-event/8000"},
		},
	}
	medias := UnmarshalMedias([]*sdp.MediaDescription{md})
	if len(medias) != 2 {
		t.Fatalf("got %d medias, want 2", len(medias))
	}
	for _, media := range medias {
		if len(media.Codecs) != 1 || media.Codecs[0].Name != core.CodecOpus {
			t.Fatalf("unexpected codecs: %v", media.Codecs)
		}
	}
}

func TestGetTrackRejectsUnsupportedCodec(t *testing.T) {
	c := &Conn{Mode: core.ModePassiveConsumer}
	codec := &core.Codec{Name: "TELEPHONE-EVENT", ClockRate: 8000, PayloadType: 126}
	media := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{codec}}
	if MimeType(codec) != "" {
		t.Fatal("unexpected MIME type")
	}
	if track, err := c.GetTrack(media, codec); err == nil || track != nil || len(c.Receivers) != 0 {
		t.Fatalf("unsupported codec accepted: %v, %v", track, err)
	}
}
