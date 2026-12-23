package mp4

import (
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

// A consumer that joins a running H264 stream starts from the cached GOP:
// the replayed frames get the minimal duration (fast start), and audio
// starts where the replay ended instead of at zero.
// H265 matters for iPhone Safari: it plays HEVC over (Managed)MediaSource,
// where desktop Chrome on Linux falls back to audio only.
func TestConsumerGOPFastStart(t *testing.T) {
	for _, tc := range []struct {
		codec  string
		idr, p []byte
	}{
		{core.CodecH264, []byte{0x65, 0x88, 0x84, 0x00}, []byte{0x41, 0x9a, 0x02, 0x00}},
		{core.CodecH265, []byte{19 << 1, 1, 0xaf, 0x00}, []byte{1 << 1, 1, 0xd0, 0x00}},
	} {
		for _, cache := range []bool{true, false} {
			name := tc.codec + " cache off"
			if cache {
				name = tc.codec + " cache on"
			}
			t.Run(name, func(t *testing.T) {
				prev := core.GOPCache
				core.GOPCache = cache
				defer func() { core.GOPCache = prev }()

				videoCodec := &core.Codec{Name: tc.codec, ClockRate: 90000, PayloadType: 96}
				audioCodec := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 48000, 1, false))
				video := core.NewReceiver(nil, videoCodec)
				audio := core.NewReceiver(nil, audioCodec)

				// One IDR and 9 P frames at 30 fps, single NAL unit packets.
				const frames = 10
				var seq uint16
				var ts uint32
				send := func(payload []byte) {
					video.Input(&rtp.Packet{
						Header:  rtp.Header{Marker: true, SequenceNumber: seq, Timestamp: ts},
						Payload: payload,
					})
					seq++
					ts += 3000
				}
				send(tc.idr)
				for i := 1; i < frames; i++ {
					send(tc.p)
				}

				c := NewConsumer(nil)
				c.FastStart = true
				defer c.Stop()
				if err := c.AddTrack(c.Medias[0], nil, video); err != nil {
					t.Fatal(err)
				}
				if err := c.AddTrack(c.Medias[1], audioCodec, audio); err != nil {
					t.Fatal(err)
				}

				samples := func() (uint32, uint64, uint64) {
					c.mu.Lock()
					defer c.mu.Unlock()
					return c.muxer.index, c.muxer.dts[0], c.muxer.dts[1]
				}

				if !cache {
					// Without the cache nothing plays until the next keyframe.
					time.Sleep(50 * time.Millisecond)
					if n, _, _ := samples(); n != 0 {
						t.Fatalf("%d samples before a live keyframe", n)
					}
					return
				}

				deadline := time.Now().Add(time.Second)
				for {
					if n, _, _ := samples(); n == frames && !c.Senders[0].Replaying() {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("replay did not finish")
					}
					time.Sleep(time.Millisecond)
				}

				const minDuration = 90000/1000 + 1
				_, videoDTS, _ := samples()
				if videoDTS != frames*minDuration || !c.fastStart {
					t.Fatalf("video dts %d, want %d (fast start)", videoDTS, frames*minDuration)
				}

				audio.Input(&rtp.Packet{Header: rtp.Header{Timestamp: 123456}, Payload: []byte{0x21, 0x10}})
				for {
					if _, _, audioDTS := samples(); audioDTS != 0 {
						// The first audio sample starts at the video time, then lasts 1024.
						if want := uint64(frames*minDuration*48000/90000 + 1024); audioDTS != want {
							t.Fatalf("audio dts %d, want %d", audioDTS, want)
						}
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("audio not muxed")
					}
					time.Sleep(time.Millisecond)
				}

				// A live frame after the replay gets its real duration back.
				send(tc.p)
				for {
					if _, dts, _ := samples(); dts != videoDTS {
						if dts-videoDTS != 3000 {
							t.Fatalf("live frame duration %d, want 3000", dts-videoDTS)
						}
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("live frame not muxed")
					}
					time.Sleep(time.Millisecond)
				}

				for _, s := range c.Senders {
					s.Close()
					s.Wait()
				}
			})
		}
	}
}

func TestMuxerSyncTrack(t *testing.T) {
	m := &Muxer{}
	m.AddTrack(&core.Codec{Name: core.CodecH264, ClockRate: 90000})
	m.AddTrack(&core.Codec{Name: core.CodecAAC, ClockRate: 16000})
	m.dts[0] = 90000 // 1 s

	m.SyncTrack(1, 0, m.dts[0])
	if m.dts[1] != 16000 {
		t.Fatalf("dts %d", m.dts[1])
	}

	// A track with samples is never moved.
	m.dts[0] = 180000
	m.SyncTrack(1, 0, m.dts[0])
	if m.dts[1] != 16000 {
		t.Fatalf("dts %d", m.dts[1])
	}
}

// Senders start replaying inside AddTrack, while later AddTrack calls still
// add muxer tracks. Run with -race.
func TestConsumerGOPAddTrackRace(t *testing.T) {
	prev := core.GOPCache
	core.GOPCache = true
	defer func() { core.GOPCache = prev }()

	audioCodec := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 48000, 1, false))
	video := core.NewReceiver(nil, &core.Codec{Name: core.CodecH264, ClockRate: 90000, PayloadType: 96})
	audio := core.NewReceiver(nil, audioCodec)
	for i := 0; i < 300; i++ {
		payload := []byte{0x41, 0x9a, 0x02, 0x00}
		if i == 0 {
			payload = []byte{0x65, 0x88, 0x84, 0x00}
		}
		video.Input(&rtp.Packet{Header: rtp.Header{Marker: true, SequenceNumber: uint16(i), Timestamp: uint32(i * 3000)}, Payload: payload})
	}

	for i := 0; i < 20; i++ {
		c := NewConsumer(nil)
		c.FastStart = true
		if err := c.AddTrack(c.Medias[0], nil, video); err != nil {
			t.Fatal(err)
		}
		if err := c.AddTrack(c.Medias[1], audioCodec, audio); err != nil {
			t.Fatal(err)
		}
		for _, s := range c.Senders {
			s.Close()
			s.Wait()
		}
		_ = c.Stop()
	}
}

// Without FastStart (HLS, stream.mp4 downloads) the consumer ignores the cache.
func TestConsumerGOPNoFastStart(t *testing.T) {
	prev := core.GOPCache
	core.GOPCache = true
	defer func() { core.GOPCache = prev }()

	video := core.NewReceiver(nil, &core.Codec{Name: core.CodecH264, ClockRate: 90000, PayloadType: 96})
	video.Input(&rtp.Packet{Header: rtp.Header{Marker: true}, Payload: []byte{0x65, 0x88, 0x84, 0x00}})

	c := NewConsumer(nil)
	defer c.Stop()
	if err := c.AddTrack(c.Medias[0], nil, video); err != nil {
		t.Fatal(err)
	}
	defer c.Senders[0].Wait()
	defer c.Senders[0].Close()
	time.Sleep(20 * time.Millisecond)
	c.mu.Lock()
	n := c.muxer.index
	c.mu.Unlock()
	if n != 0 || c.Senders[0].ReplayGOP {
		t.Fatalf("replayed %d samples without FastStart", n)
	}
}

// Audio that arrives after live video frames still starts where the replay
// ended: starting it later would leave the start of the timeline without
// audio, and Safari's buffered range is the intersection of the tracks.
func TestConsumerGOPAudioStartsAtReplayEnd(t *testing.T) {
	prev := core.GOPCache
	core.GOPCache = true
	defer func() { core.GOPCache = prev }()

	audioCodec := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 48000, 1, false))
	video := core.NewReceiver(nil, &core.Codec{Name: core.CodecH264, ClockRate: 90000, PayloadType: 96})
	audio := core.NewReceiver(nil, audioCodec)

	var seq uint16
	var ts uint32
	send := func(payload []byte) {
		video.Input(&rtp.Packet{Header: rtp.Header{Marker: true, SequenceNumber: seq, Timestamp: ts}, Payload: payload})
		seq++
		ts += 3000
	}
	const frames = 5
	send([]byte{0x65, 0x88, 0x84, 0x00})
	for i := 1; i < frames; i++ {
		send([]byte{0x41, 0x9a, 0x02, 0x00})
	}

	c := NewConsumer(nil)
	c.FastStart = true
	defer c.Stop()
	if err := c.AddTrack(c.Medias[0], nil, video); err != nil {
		t.Fatal(err)
	}
	if err := c.AddTrack(c.Medias[1], audioCodec, audio); err != nil {
		t.Fatal(err)
	}

	wait := func(cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(time.Second); ; time.Sleep(time.Millisecond) {
			c.mu.Lock()
			ok := cond()
			c.mu.Unlock()
			if ok {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("timeout")
			}
		}
	}

	wait(func() bool { return c.muxer.index == frames && !c.Senders[0].Replaying() })
	// Two live frames (100 ms of video) before any audio.
	send([]byte{0x41, 0x9a, 0x02, 0x00})
	send([]byte{0x41, 0x9a, 0x02, 0x00})
	wait(func() bool { return c.muxer.index == frames+2 })

	audio.Input(&rtp.Packet{Payload: []byte{0x21, 0x10}})
	wait(func() bool { return c.muxer.dts[1] != 0 })

	const minDuration = 90000/1000 + 1
	c.mu.Lock()
	got := c.muxer.dts[1]
	c.mu.Unlock()
	if want := uint64(frames*minDuration*48000/90000 + 1024); got != want {
		t.Fatalf("audio dts %d, want %d (replay end), not after the live frames", got, want)
	}

	for _, s := range c.Senders {
		s.Close()
		s.Wait()
	}
}
