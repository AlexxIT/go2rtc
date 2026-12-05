package mp4

import (
	"context"
	"errors"
	"io"
	"sync"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h265"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/pion/rtp"
)

type Consumer struct {
	core.Connection
	wr    *core.WriteBuffer
	muxer *Muxer
	mu    sync.Mutex
	start bool

	h264Ready chan struct{}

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

func (c *Consumer) AddTrack(media *core.Media, _ *core.Codec, track *core.Receiver) error {
	trackID := byte(len(c.Senders))

	codec := track.Codec.Clone()
	handler := core.NewSender(media, codec)

	var isKeyframe func([]byte) bool
	var h264Ready chan struct{}
	handler.Handler = func(packet *rtp.Packet) {
		c.mu.Lock()
		defer c.mu.Unlock()

		if !c.start {
			if isKeyframe == nil || !isKeyframe(packet.Payload) {
				return
			}

			if h264Ready != nil {
				// HomeKit and other sources can send SPS/PPS only in-band.
				fmtp := h264.AVCCToCodec(packet.Payload).FmtpLine
				sps, pps := h264.GetParameterSet(fmtp)
				if len(sps) >= 4 && len(pps) != 0 {
					configured := codec.Clone()
					configured.FmtpLine = fmtp
					c.muxer.codecs[trackID] = configured
				}
				close(h264Ready)
			}
			c.start = true
		}

		// Keep fragments from different tracks in muxer order.
		b := c.muxer.GetPayload(trackID, packet)
		if n, err := c.wr.Write(b); err == nil {
			c.Send += n
		}
	}

	switch track.Codec.Name {
	case core.CodecH264:
		isKeyframe = h264.IsKeyframe
		sps, pps := h264.GetParameterSet(codec.FmtpLine)
		if len(sps) == 0 || len(pps) == 0 {
			h264Ready = make(chan struct{})
		}

		if track.Codec.IsRTP() {
			handler.Handler = h264.RTPDepay(track.Codec, handler.Handler)
		} else {
			handler.Handler = h264.RepairAVCC(track.Codec, handler.Handler)
		}

	case core.CodecH265:
		isKeyframe = h265.IsKeyframe

		if track.Codec.IsRTP() {
			handler.Handler = h265.RTPDepay(track.Codec, handler.Handler)
		} else {
			handler.Handler = h265.RepairAVCC(track.Codec, handler.Handler)
		}

	default:
		switch track.Codec.Name {
		case core.CodecAAC:
			if track.Codec.IsRTP() {
				handler.Handler = aac.RTPDepay(handler.Handler)
			}
		case core.CodecOpus, core.CodecMP3: // no changes
		case core.CodecPCMA, core.CodecPCMU, core.CodecPCM, core.CodecPCML:
			codec.Name = core.CodecFLAC
			if codec.Channels == 2 {
				// hacky way for support two channels audio
				codec.Channels = 1
				codec.ClockRate *= 2
			}
			handler.Handler = pcm.FLACEncoder(track.Codec.Name, codec.ClockRate, handler.Handler)

		default:
			handler.Handler = nil
		}
	}

	if handler.Handler == nil {
		s := "mp4: unsupported codec: " + track.Codec.String()
		println(s)
		return errors.New(s)
	}

	c.mu.Lock()
	c.muxer.AddTrack(codec)
	if h264Ready != nil {
		c.h264Ready = h264Ready
	}
	c.mu.Unlock()

	handler.HandleRTP(track)
	c.Senders = append(c.Senders, handler)

	return nil
}

func (c *Consumer) WriteTo(wr io.Writer) (int64, error) {
	return c.writeTo(wr, nil)
}

// WriteMSETo announces the content type before writing the initialization
// segment. When the track description lacks SPS/PPS, wait for its first IDR.
func (c *Consumer) WriteMSETo(ctx context.Context, wr io.Writer, announce func(string)) error {
	if c.h264Ready != nil {
		select {
		case <-c.h264Ready:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	_, err := c.writeTo(wr, announce)
	return err
}

func (c *Consumer) writeTo(wr io.Writer, announce func(string)) (int64, error) {
	c.mu.Lock()
	if len(c.Senders) == 1 && c.Senders[0].Codec.IsAudio() {
		c.start = true
	}

	init, err := c.muxer.GetInit()
	var contentType string
	if announce != nil {
		contentType = ContentType(c.muxer.codecs)
	}
	c.mu.Unlock()

	if err != nil {
		return 0, err
	}

	if c.Rotate != 0 {
		PatchVideoRotate(init, c.Rotate)
	}
	if c.ScaleX != 0 && c.ScaleY != 0 {
		PatchVideoScale(init, c.ScaleX, c.ScaleY)
	}

	if announce != nil {
		announce(contentType)
	}
	if _, err = wr.Write(init); err != nil {
		return 0, err
	}

	return c.wr.WriteTo(wr)
}
