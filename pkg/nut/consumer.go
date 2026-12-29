package nut

import (
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
	"github.com/AlexxIT/go2rtc/pkg/h265"
	"github.com/AlexxIT/go2rtc/pkg/mjpeg"
	"github.com/pion/rtp"
)

// Consumer writes a live NUT stream with at most one video and one audio track.
// Register tracks with AddTrack, then call Start once. Stop may run concurrently
// with streaming; closing the transport must interrupt a blocked Write.
type Consumer struct {
	core.Connection

	// Metadata is written before the first frame. Set it before Start.
	Metadata map[string]string

	w io.WriteCloser

	mu      sync.Mutex // serialize audio/video writes and muxer initialization
	muxer   *Muxer
	streams []Stream
	video   bool
	origin  time.Time // local time of the first frame written
	err     error     // terminal muxer error, protected by mu

	waiter  core.Waiter
	stop    sync.Once
	stopErr error
}

// NewConsumer accepts complete frames or RTP packets of the supported codecs.
// Default medias select one compatible track of each kind, not all tracks.
func NewConsumer(w io.WriteCloser, medias []*core.Media) *Consumer {
	if medias == nil {
		medias = []*core.Media{
			{
				Kind:      core.KindVideo,
				Direction: core.DirectionSendonly,
				Codecs: []*core.Codec{
					{Name: core.CodecH264},
					{Name: core.CodecH265},
					{Name: core.CodecJPEG},
					{Name: core.CodecRAW},
				},
			},
			{
				Kind:      core.KindAudio,
				Direction: core.DirectionSendonly,
				Codecs: []*core.Codec{
					{Name: core.CodecAAC},
					{Name: core.CodecELD},
					{Name: core.CodecOpus},
					{Name: core.CodecPCMA},
					{Name: core.CodecPCMU},
					{Name: core.CodecPCM},
					{Name: core.CodecPCML},
					{Name: core.CodecG722},
				},
			},
		}
	}

	return &Consumer{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "nut",
			Protocol:   "pipe",
			Medias:     medias,
		},
		w: w,
	}
}

// AddTrack registers the stream header and connects a sender to the receiver.
// No data is written until Start: the NUT header must describe all tracks.
func (c *Consumer) AddTrack(media *core.Media, _ *core.Codec, receiver *core.Receiver) error {
	codec := receiver.Codec

	stream, err := codecStream(codec)
	if err != nil {
		return fmt.Errorf("nut: invalid input codec %s: %w", codec, err)
	}

	// The FFmpeg integration selects one input track of each kind.
	for _, s := range c.streams {
		if s.Class == stream.Class {
			return fmt.Errorf("nut: multiple %s tracks: %w", codec.Kind(), errInvalid)
		}
	}

	id := uint8(len(c.streams))
	c.streams = append(c.streams, stream)
	c.video = c.video || codec.IsVideo()

	var clock inputClock
	sender := core.NewSender(media, codec)
	sender.Handler = depay(codec, func(packet *rtp.Packet) {
		c.writePacket(id, codec, &clock, packet)
	})

	// Bind now so streams sees the track as used, but do not start its
	// sender yet. core.Sender already provides a bounded packet queue.
	sender.WithParent(receiver)
	c.Senders = append(c.Senders, sender)

	return nil
}

// depay adapts the graph's packet representation to complete access units.
// H26x repair also supplies missing parameter sets from SDP on raw tracks.
// Audio codecs other than AAC already carry a complete payload in each packet.
func depay(codec *core.Codec, handler core.HandlerFunc) core.HandlerFunc {
	switch codec.Name {
	case core.CodecH264:
		if codec.IsRTP() {
			return h264.RTPDepay(codec, handler)
		}
		return h264.RepairAVCC(codec, handler)

	case core.CodecH265:
		if codec.IsRTP() {
			return h265.RTPDepay(codec, handler)
		}
		return h265.RepairAVCC(codec, handler)

	case core.CodecJPEG:
		if codec.IsRTP() {
			return mjpeg.RTPDepay(handler)
		}

	case core.CodecAAC, core.CodecELD:
		if codec.IsRTP() {
			return aac.RTPDepay(codec, handler)
		}
	}

	return handler
}

// writePacket is called by the sender goroutines. Keep the entire NUT frame
// (including its header and any syncpoint) under one lock to prevent interleaving.
func (c *Consumer) writePacket(id uint8, codec *core.Codec, clock *inputClock, packet *rtp.Packet) {
	c.mu.Lock()
	defer c.mu.Unlock()

	data := packet.Payload
	if c.err != nil || len(data) == 0 {
		return
	}

	key := true
	switch codec.Name {
	case core.CodecH264:
		key = h264.IsKeyframe(data)
	case core.CodecH265:
		key = h265.IsKeyframe(data)
	case core.CodecRAW:
		if len(data) != rawSize(c.streams[id]) {
			return
		}
	}

	// Start with a keyframe when video is present. The first frame may
	// also provide the dimensions missing from the codec metadata.
	now := time.Now()
	if c.muxer == nil {
		if c.video {
			// Drop audio and interframes until the first decodable video frame.
			// No separate startup buffer: FFmpeg starts from a clean keyframe.
			if !codec.IsVideo() || !key || !videoDimensions(&c.streams[id], codec, data) {
				return
			}
		}

		// Capture the common origin before writing headers to a blocking pipe.
		c.origin = now
		c.muxer, c.err = NewMuxer(c.w, c.streams)
		if c.err == nil {
			for name, value := range c.Metadata {
				if c.err = c.muxer.WriteMetadata(name, value); c.err != nil {
					break
				}
			}
		}
		if c.err != nil {
			_ = c.w.Close()
			c.waiter.Done(c.err)
			return
		}
	}

	pts := clock.timestamp(packet.Timestamp, now.Sub(c.origin), codec.ClockRate)

	// A reordered frame can precede the chosen starting timestamp.
	// This muxer accepts non-negative PTS only.
	if pts < 0 {
		return
	}

	if codec.Name == core.CodecH264 || codec.Name == core.CodecH265 {
		// Never modify a shared packet from the media graph.
		data = annexb.DecodeAVCC(data, true)
		if len(data) == 0 {
			return
		}
	}

	// A write failure must wake the FFmpeg stdout reader, not just stop
	// accepting input packets. The transport owner will reap the process.
	c.err = c.muxer.WriteFrame(Frame{
		StreamID: id,
		PTS:      pts,
		Key:      key,
		Data:     data,
	})
	if c.err != nil {
		_ = c.w.Close()
		c.waiter.Done(c.err)
		return
	}

	c.Send += len(data)
}

// Start enables the registered senders. It does not wait for a keyframe or
// for FFmpeg to consume the input.
func (c *Consumer) Start() {
	for _, sender := range c.Senders {
		sender.Start()
	}
}

// Wait blocks until the output fails or Stop is called.
func (c *Consumer) Wait() error {
	return c.waiter.Wait()
}

// Stop closes the transport and detaches the tracks. It is safe to call twice.
func (c *Consumer) Stop() error {
	// Close the pipe before waiting for goroutines that may be writing to it.
	// Do not take mu: a blocked writer holds it until the pipe is closed.
	c.stop.Do(func() {
		c.stopErr = c.w.Close()

		for _, sender := range c.Senders {
			sender.Close()
		}

		for _, sender := range c.Senders {
			sender.Wait()
		}
		c.waiter.Done(nil)
	})

	return c.stopErr
}

// Anchor each track to the common local clock, then preserve RTP intervals
// (including timestamp wraparound). This is not RTCP/NTP synchronization.
type inputClock struct {
	started bool
	last    uint32
	pts     int64
}

func (c *inputClock) timestamp(ts uint32, elapsed time.Duration, rate uint32) int64 {
	// Unsigned subtraction followed by int32 handles the 32-bit RTP wrap
	// and small negative deltas from reordered video frames.
	delta := int64(int32(ts - c.last))

	// RTP timestamps may reset on reconnect. Treat jumps over 10 seconds
	// as discontinuities and re-anchor without rewinding the stream.
	// Millisecond precision is sufficient for the initial A/V offset and
	// avoids overflowing elapsed nanoseconds multiplied by the clock rate.
	if limit := 10 * int64(rate); !c.started || delta > limit || delta < -limit {
		c.pts = max(c.pts, elapsed.Milliseconds()*int64(rate)/1000)
		c.started = true
	} else {
		c.pts += delta
	}

	c.last = ts
	return c.pts
}
