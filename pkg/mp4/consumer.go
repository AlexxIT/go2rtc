package mp4

import (
	"errors"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h265"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
)

type Consumer struct {
	core.Connection
	wr    *core.WriteBuffer
	muxer *Muxer
	mu    sync.Mutex
	start bool
	once  sync.Once

	Rotate int `json:"-"`
	ScaleX int `json:"-"`
	ScaleY int `json:"-"`
}

func NewConsumer(medias []*core.Media) *Consumer {
	if medias == nil {
		// default local medias
		medias = []*core.Media{
			{
				Kind:      core.KindVideo,
				Direction: core.DirectionSendonly,
				Codecs: []*core.Codec{
					{Name: core.CodecH264},
					{Name: core.CodecH265},
				},
			},
			{
				Kind:      core.KindAudio,
				Direction: core.DirectionSendonly,
				Codecs: []*core.Codec{
					{Name: core.CodecAAC},
				},
			},
		}
	}

	// AAC and FLAC without a sample rate describe output capabilities.
	// Allow native encoding when no compatible source codec can be copied.
	for _, media := range medias {
		if media.Kind != core.KindAudio {
			continue
		}
		for _, codec := range media.Codecs {
			if (codec.Name == core.CodecFLAC || codec.Name == core.CodecAAC) && codec.ClockRate == 0 {
				media.AllowTranscode = true
				break
			}
		}
	}

	wr := core.NewWriteBuffer(nil)
	return &Consumer{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "mp4",
			Medias:     medias,
			Transport:  wr,
		},
		muxer: &Muxer{},
		wr:    wr,
	}
}

func (c *Consumer) AddTrack(media *core.Media, dst *core.Codec, track *core.Receiver) error {
	trackID := byte(len(c.Senders))

	codec := track.Codec.Clone()
	handler := core.NewSender(media, codec)

	switch track.Codec.Name {
	case core.CodecH264:
		handler.Handler = func(packet *rtp.Packet) {
			if !c.start {
				if !h264.IsKeyframe(packet.Payload) {
					return
				}
				c.start = true
			}

			// important to use Mutex because right fragment order
			c.mu.Lock()
			b := c.muxer.GetPayload(trackID, packet)
			if n, err := c.wr.Write(b); err == nil {
				c.Send += n
			}
			c.mu.Unlock()
		}

		if track.Codec.IsRTP() {
			handler.Handler = h264.RTPDepay(track.Codec, handler.Handler)
		} else {
			handler.Handler = h264.RepairAVCC(track.Codec, handler.Handler)
		}

	case core.CodecH265:
		handler.Handler = func(packet *rtp.Packet) {
			if !c.start {
				if !h265.IsKeyframe(packet.Payload) {
					return
				}
				c.start = true
			}

			// important to use Mutex because right fragment order
			c.mu.Lock()
			b := c.muxer.GetPayload(trackID, packet)
			if n, err := c.wr.Write(b); err == nil {
				c.Send += n
			}
			c.mu.Unlock()
		}

		if track.Codec.IsRTP() {
			handler.Handler = h265.RTPDepay(track.Codec, handler.Handler)
		} else {
			handler.Handler = h265.RepairAVCC(track.Codec, handler.Handler)
		}

	default:
		handler.Handler = func(packet *rtp.Packet) {
			if !c.start {
				return
			}

			// important to use Mutex because right fragment order
			c.mu.Lock()
			b := c.muxer.GetPayload(trackID, packet)
			if n, err := c.wr.Write(b); err == nil {
				c.Send += n
			}
			c.mu.Unlock()
		}

		src := track.Codec
		if dst == nil || dst.Name == core.CodecAny || dst.Name == core.CodecAll {
			dst = src
		}

		// MP4 uses FLAC to carry PCM, G.711 and G.722 audio.
		// Preserve the source sample rate and channel count.
		switch dst.Name {
		case core.CodecG722, core.CodecPCM, core.CodecPCML, core.CodecPCMA, core.CodecPCMU:
			dst = &core.Codec{Name: core.CodecFLAC}
		}

		// Copy supported audio codecs without reencoding. AAC needs raw
		// access units in MP4, so remove RTP packetization if necessary.
		if transcode.CanCopy(dst, src) {
			switch src.Name {
			case core.CodecAAC:
				if src.IsRTP() {
					handler.Handler = aac.RTPDepay(src, handler.Handler)
				}
			case core.CodecOpus, core.CodecMP3: // no changes
			default:
				handler.Handler = nil
			}
			break
		}

		// Resolve the requested output to a concrete AAC or FLAC format.
		out := transcode.OutputCodec(dst, src)
		if out == nil {
			return errors.New("mp4: unsupported audio conversion")
		}

		// Update the cloned codec in place: the sender already references it,
		// and the muxer must describe the encoded audio, not the input.
		*codec = *out
		// MP4 stores raw AAC access units, never RTP AU headers.
		if codec.Name == core.CodecAAC {
			codec.PayloadType = core.PayloadTypeRAW
		}
		handler.Handler = transcode.Handler(codec, src, handler.Handler)
	}

	if handler.Handler == nil {
		s := "mp4: unsupported codec: " + track.Codec.String()
		println(s)
		return errors.New(s)
	}

	c.muxer.AddTrack(codec)

	handler.HandleRTP(track)
	c.Senders = append(c.Senders, handler)

	return nil
}

// Codecs describes the init segment, so it waits for the audio first.
func (c *Consumer) Codecs() []*core.Codec {
	c.once.Do(c.dropSilentAudio)
	// not the senders: a dropped track keeps its sender, but leaves the muxer
	return slices.DeleteFunc(slices.Clone(c.muxer.codecs), func(codec *core.Codec) bool { return codec == nil })
}

// dropSilentAudio removes audio tracks that the source declares but never
// sends, because players don't start until every track has data.
func (c *Consumer) dropSilentAudio() {
	video := slices.IndexFunc(c.Senders, func(s *core.Sender) bool { return s.Codec.IsVideo() })
	if video < 0 {
		return
	}

	silent := func(s *core.Sender) bool { return s.Codec.IsAudio() && !s.HasPackets() }

	// Wait 1 second from the first video packet, so a slow source keeps its
	// audio (and 10 seconds in total if video never arrives). Longer is risky,
	// Frigate's player gives up after 3 seconds without the codecs.
	for total, live := 0, 0; total < 200 && live < 20 && slices.ContainsFunc(c.Senders, silent); total++ {
		time.Sleep(50 * time.Millisecond)
		if c.Senders[video].HasPackets() {
			live++
		}
	}

	for trackID, sender := range c.Senders {
		if silent(sender) {
			sender.Close()
			sender.Wait() // no fragments after the track is gone
			c.muxer.codecs[trackID] = nil
		}
	}
}

func (c *Consumer) WriteTo(wr io.Writer) (int64, error) {
	c.once.Do(c.dropSilentAudio)

	if len(c.Senders) == 1 && c.Senders[0].Codec.IsAudio() {
		c.start = true
	}

	init, err := c.muxer.GetInit()
	if err != nil {
		return 0, err
	}

	if c.Rotate != 0 {
		PatchVideoRotate(init, c.Rotate)
	}
	if c.ScaleX != 0 && c.ScaleY != 0 {
		PatchVideoScale(init, c.ScaleX, c.ScaleY)
	}

	if _, err = wr.Write(init); err != nil {
		return 0, err
	}

	return c.wr.WriteTo(wr)
}
