package core

import (
	"fmt"
	"net/url"
	"reflect"
	"testing"

	"github.com/pion/sdp/v3"
)

func TestSDP(t *testing.T) {
	medias := []*Media{{
		Kind: KindAudio, Direction: DirectionSendonly,
		Codecs: []*Codec{
			{Name: CodecPCMU, ClockRate: 8000},
		},
	}}

	data, err := MarshalSDP("go2rtc/1.0.0", medias)
	if got := err; got != nil {
		t.Errorf("err = %v, want nil", got)
	}

	sd := &sdp.SessionDescription{}
	err = sd.Unmarshal(data)
	if got := err; got != nil {
		t.Errorf("err = %v, want nil", got)
	}
}

func TestParseQuery(t *testing.T) {
	u, _ := url.Parse("rtsp://localhost:8554/camera1")
	medias := ParseQuery(u.Query())
	if got := medias; got != nil {
		t.Errorf("medias = %v, want nil", got)
	}

	for _, rawULR := range []string{
		"rtsp://localhost:8554/camera1?video",
		"rtsp://localhost:8554/camera1?video=copy",
		"rtsp://localhost:8554/camera1?video=any",
	} {
		u, _ = url.Parse(rawULR)
		medias = ParseQuery(u.Query())
		if want, got := []*Media{
			{Kind: KindVideo, Direction: DirectionSendonly, Codecs: []*Codec{{Name: CodecAny}}},
		}, medias; !(reflect.DeepEqual(got, want)) {
			t.Errorf("medias = %v, want %v", got, want)
		}
	}
}

func TestClone(t *testing.T) {
	media1 := &Media{
		Kind:      KindVideo,
		Direction: DirectionRecvonly,
		Codecs: []*Codec{
			{Name: CodecPCMU, ClockRate: 8000},
		},
	}
	media2 := media1.Clone()

	p1 := fmt.Sprintf("%p", media1)
	p2 := fmt.Sprintf("%p", media2)
	if want, got := p1, p2; got == want {
		t.Fatalf("p2 = %q, want different from %q", got, want)
	}

	p3 := fmt.Sprintf("%p", media1.Codecs[0])
	p4 := fmt.Sprintf("%p", media2.Codecs[0])
	if want, got := p3, p4; got == want {
		t.Fatalf("p4 = %q, want different from %q", got, want)
	}
}
