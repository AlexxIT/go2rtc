package webrtc

import (
	"errors"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h265"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/pion/rtp"
)

func (c *Conn) GetMedias() []*core.Media {
	return WithResampling(c.Medias)
}

func (c *Conn) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	core.Assert(media.Direction == core.DirectionSendonly)

	if media.Kind == core.KindAudio && codec.ClockRate == 0 {
		// Resolve a source alias to the real negotiated codec. Keep the
		// negotiated codec in Sender for SDP and subsequent renegotiation.
		codec = targetCodec(media, codec)
		if codec == nil {
			return errors.New("webrtc: unsupported audio transcoding")
		}
	}

	for _, sender := range c.Senders {
		if sender.Codec == codec {
			sender.Bind(track)
			return nil
		}
	}

	switch c.Mode {
	case core.ModePassiveConsumer: // video/audio for browser
	case core.ModeActiveProducer: // go2rtc as WebRTC client (backchannel)
	case core.ModePassiveProducer: // WebRTC/WHIP
	default:
		panic(core.Caller())
	}

	localTrack := c.GetSenderTrack(media.ID)
	if localTrack == nil {
		return errors.New("webrtc: can't get track")
	}

	payloadType := codec.PayloadType

	sender := core.NewSender(media, codec)
	sender.Handler = func(packet *rtp.Packet) {
		c.Send += packet.MarshalSize()
		//important to send with remote PayloadType
		_ = localTrack.WriteRTP(payloadType, packet)
	}

	switch track.Codec.Name {
	case core.CodecH264:
		sender.Handler = h264.RTPPay(1200, sender.Handler)
		if track.Codec.IsRTP() {
			sender.Handler = h264.RTPDepay(track.Codec, sender.Handler)
		} else {
			sender.Handler = h264.RepairAVCC(track.Codec, sender.Handler)
		}

	case core.CodecH265:
		sender.Handler = h265.RTPPay(1200, sender.Handler)
		if track.Codec.IsRTP() {
			sender.Handler = h265.RTPDepay(track.Codec, sender.Handler)
		} else {
			sender.Handler = h265.RepairAVCC(track.Codec, sender.Handler)
		}

	case core.CodecPCMA, core.CodecPCMU, core.CodecPCM, core.CodecPCML, core.CodecG722:
		if codec.Name == core.CodecPCMA || codec.Name == core.CodecPCMU {
			// Fix audio quality https://github.com/AlexxIT/WebRTC/issues/500
			sender.Handler = pcm.RepackG711(false, sender.Handler)
		}

		if !track.Codec.Match(codec) {
			sender.Handler = pcm.TranscodeHandler(codec, track.Codec, sender.Handler)
			if sender.Handler == nil {
				return errors.New("webrtc: unsupported audio transcoding")
			}
		}
	}

	// TODO: rewrite this dirty logic
	// maybe not best solution, but ActiveProducer connected before AddTrack
	if c.Mode != core.ModeActiveProducer {
		sender.Bind(track)
	} else {
		sender.HandleRTP(track)
	}

	localTrack.setSender(sender)

	c.Senders = append(c.Senders, sender)
	return nil
}

// targetCodec resolves a matching alias to the first real codec with the same
// payload type. Aliases are always appended after the negotiated codecs.
func targetCodec(media *core.Media, alias *core.Codec) *core.Codec {
	for _, codec := range media.Codecs {
		if codec.PayloadType == alias.PayloadType && codec.ClockRate != 0 {
			return codec
		}
	}
	return nil
}
