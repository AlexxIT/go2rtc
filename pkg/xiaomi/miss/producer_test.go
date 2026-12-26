package miss

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

type fakeConn struct {
	Conn
	mu    sync.Mutex
	start time.Time
	sent  []time.Duration
}

func (c *fakeConn) WriteCommand(uint32, []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, time.Since(c.start))
	return nil
}

// A viewer that joins right after another one still gets a keyframe request, a moment later.
// Several early requests make one.
func TestRequestKeyframeDelaysEarlyRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := &fakeConn{start: time.Now()}
		codec := &core.Codec{Name: core.CodecH265, ClockRate: 90000}
		media := &core.Media{Kind: core.KindVideo, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{codec}}
		p := &Producer{client: &Client{Conn: conn, key: make([]byte, 32)}}
		p.Medias = []*core.Media{media}
		track, err := p.GetTrack(media, codec)
		if err != nil {
			t.Fatal(err)
		}

		track.RequestKeyframe()
		time.Sleep(keyframeInterval / 2)
		track.RequestKeyframe()
		track.RequestKeyframe()
		time.Sleep(10 * keyframeInterval)
		track.RequestKeyframe()
		time.Sleep(10 * keyframeInterval)
		synctest.Wait()

		want := []time.Duration{0, keyframeInterval, 10*keyframeInterval + keyframeInterval/2}
		if len(conn.sent) != len(want) {
			t.Fatalf("requests at %v, want %v", conn.sent, want)
		}
		for i := range want {
			if conn.sent[i] != want[i] {
				t.Fatalf("requests at %v, want %v", conn.sent, want)
			}
		}
	})
}
