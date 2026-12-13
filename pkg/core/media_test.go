package core

import (
	"net/url"
	"reflect"
	"slices"
	"testing"

	"github.com/pion/sdp/v3"
)

func TestMarshalSDP(t *testing.T) {
	medias := []*Media{{
		Kind: KindAudio, Direction: DirectionSendonly, ID: "track0",
		Codecs: []*Codec{
			{Name: CodecPCMU, ClockRate: 8000},
		},
	}}

	data, err := MarshalSDP("go2rtc/1.0.0", medias)
	if err != nil {
		t.Fatal(err)
	}

	sd := &sdp.SessionDescription{}
	if err := sd.Unmarshal(data); err != nil {
		t.Fatal(err)
	}
	if got := string(sd.SessionName); got != "go2rtc/1.0.0" {
		t.Errorf("session name = %q, want go2rtc/1.0.0", got)
	}
	if len(sd.MediaDescriptions) != 1 {
		t.Fatalf("media count = %d, want 1", len(sd.MediaDescriptions))
	}
	md := sd.MediaDescriptions[0]
	if got := md.MediaName.Media; got != "audio" {
		t.Errorf("media = %q, want audio", got)
	}
	if !slices.Equal(md.MediaName.Formats, []string{"0"}) {
		t.Errorf("formats = %v, want [0]", md.MediaName.Formats)
	}
	for _, want := range []sdp.Attribute{
		{Key: "rtpmap", Value: "0 PCMU/8000"},
		{Key: "sendonly"},
		{Key: "control", Value: "track0"},
	} {
		if !slices.Contains(md.Attributes, want) {
			t.Errorf("missing SDP attribute %+v in %v", want, md.Attributes)
		}
	}
}

func TestParseQuery(t *testing.T) {
	u, _ := url.Parse("rtsp://localhost:8554/camera1")
	medias := ParseQuery(u.Query())
	if got := medias; got != nil {
		t.Errorf("medias = %v, want nil", got)
	}

	for _, rawURL := range []string{
		"rtsp://localhost:8554/camera1?video",
		"rtsp://localhost:8554/camera1?video=copy",
		"rtsp://localhost:8554/camera1?video=any",
	} {
		u, _ = url.Parse(rawURL)
		medias = ParseQuery(u.Query())
		if want, got := []*Media{
			{Kind: KindVideo, Direction: DirectionSendonly, Codecs: []*Codec{{Name: CodecAny}}},
		}, medias; !reflect.DeepEqual(got, want) {
			t.Errorf("medias = %v, want %v", got, want)
		}
	}
}

func TestMediaClone(t *testing.T) {
	media := &Media{
		Kind:      KindAudio,
		Direction: DirectionRecvonly,
		Codecs:    []*Codec{{Name: CodecPCMU, ClockRate: 8000}},
		ID:        "audio",
	}
	clone := media.Clone()
	if !reflect.DeepEqual(clone, media) {
		t.Fatalf("clone = %+v, want %+v", clone, media)
	}
	if clone == media || clone.Codecs[0] == media.Codecs[0] {
		t.Fatal("clone shares media or codec with the original")
	}
	clone.Codecs[0].ClockRate = 16000
	if got := media.Codecs[0].ClockRate; got != 8000 {
		t.Fatalf("original clock rate = %d, want 8000", got)
	}
	clone.Codecs[0] = nil
	if media.Codecs[0] == nil {
		t.Fatal("clone shares the codec slice with the original")
	}
}
