package homekit

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

type snapshotProducer struct{ core.Connection }

func (*snapshotProducer) Start() error { return nil }

func TestGetImage(t *testing.T) {
	for _, tc := range []struct {
		name  string
		delay time.Duration
		want  string
	}{
		{"jpeg", time.Second, "frame"},
		{"timeout", 16 * time.Second, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				stream, err := streams.New(t.Name())
				if err != nil {
					t.Fatal(err)
				}
				defer streams.Delete(t.Name())

				codec := &core.Codec{Name: core.CodecJPEG, PayloadType: core.PayloadTypeRAW}
				media := &core.Media{Kind: core.KindVideo, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{codec}}
				prod := &snapshotProducer{}
				prod.Medias = []*core.Media{media}
				track, _ := prod.GetTrack(media, codec)
				stream.AddProducer(prod)

				frame := time.AfterFunc(tc.delay, func() {
					track.WriteRTP(&rtp.Packet{Payload: []byte("frame")})
				})
				defer frame.Stop()

				s := &server{stream: t.Name()}
				got := s.GetImage(nil, 640, 480)
				if string(got) != tc.want {
					t.Fatalf("got %q, want %q", got, tc.want)
				}
				synctest.Wait()
				if len(track.Senders()) != 0 {
					t.Fatal("snapshot consumer still attached")
				}
			})
		})
	}
}
