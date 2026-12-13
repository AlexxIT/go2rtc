package mp4

import (
	"errors"
	"io"
	"sync"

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

		// Legacy PCM filters select the input, but MP4 stores FLAC.
		switch dst.Name {
		case core.CodecG722, core.CodecPCM, core.CodecPCML, core.CodecPCMA, core.CodecPCMU:
			dst = &core.Codec{Name: core.CodecFLAC}
		}

		// Copy supported audio codecs without reencoding. AAC needs raw
		// access units in MP4, so remove RTP packetization if necessary.
		copyCodec := src.Match(dst)
		if dst.Name == core.CodecAAC && dst.ClockRate != 0 {
			copyCodec = transcode.SameFormat(dst, src)
		}
		if copyCodec {
			switch src.Name {
			case core.CodecAAC:
				if src.IsRTP() {
					handler.Handler = aac.RTPDepay(handler.Handler)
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

func (c *Consumer) WriteTo(wr io.Writer) (int64, error) {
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
