package webrtc

import (
	"errors"

	"github.com/AlexxIT/go2rtc/pkg/av1"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h265"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// AddTrack connects an input receiver to the negotiated outgoing WebRTC media.
// codec describes the remote peer's format; track.Codec describes the input.
func (c *Conn) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	core.Assert(media.Direction == core.DirectionSendonly)

	// PCM conversion and repacketization keep state specific to the input.
	// Rebuild the audio pipeline when a new source is attached (e.g. TTS),
	// even if the negotiated output codec remains unchanged.
	// Find the old sender by media as the new source may select another
	// PCM codec or payload type on the same transceiver.
	pcmOutput := pcm.BytesPerRTPTick(codec) != 0
	replace := -1
	for i, sender := range c.Senders {
		if sender.Media == media && pcmOutput && pcm.BytesPerRTPTick(sender.Codec) != 0 {
			replace = i
			break
		}
		// Preserve the existing reuse path for other codecs.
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

	// The local track belongs to the negotiated MID and survives replacing
	// the sender, so its RTP sequence number and audio clock are preserved.
	localTrack := c.GetSenderTrack(media.ID)
	if localTrack == nil {
		return errors.New("webrtc: can't get track")
	}

	// Use the remote payload type, never the input packet's payload type.
	payloadType := codec.PayloadType
	// Nonzero for G.711 and G.722: bytes per RTP tick used by the local
	// track to advance its RTP clock independently of the sender.
	var frameSize int

	sender := core.NewSender(media, codec)
	sender.Handler = func(packet *rtp.Packet) {
		c.Send += packet.MarshalSize()
		_ = localTrack.writeRTP(payloadType, packet, frameSize)
	}

	// Build the pipeline from output to input: each wrapper runs before
	// the handler it wraps. Choose the output encoding from negotiation;
	// for video, use the input format to decide whether depay is needed.
	switch codec.Name {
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

	case core.CodecAV1:
		// repacketize to browser-safe MTU (RTSP sources are often TCP-interleaved
		// and can carry RTP packets larger than the WebRTC path MTU)
		sender.Handler = av1.RTPPay(1200, sender.Handler)
		if track.Codec.IsRTP() {
			sender.Handler = av1.RTPDepay(sender.Handler)
		}

	case core.CodecPCMA, core.CodecPCMU:
		// Keep the G.711 repacketization workaround for WebRTC audio quality.
		// https://github.com/AlexxIT/WebRTC/issues/500
		// The local track supplies timestamps, so the repacker leaves them zero.
		frameSize = pcm.BytesPerFrame(codec)
		sender.Handler = pcm.RepackG711(true, sender.Handler)
		// G.711 may also need conversion, just like linear PCM.
		fallthrough
	case core.CodecG722, core.CodecPCM, core.CodecPCML:
		if codec.Name == core.CodecG722 {
			frameSize = pcm.BytesPerRTPTick(codec)
		}
		// The matcher has selected the destination format. Convert only
		// when the sample encoding, rate or channel count differs.
		// Wrapping last ensures G.711 repacketization sees converted samples.
		if !transcode.SameFormat(codec, track.Codec) {
			sender.Handler = transcode.Handler(codec, track.Codec, sender.Handler)
			if sender.Handler == nil {
				return errors.New("webrtc: unsupported audio transcoding")
			}
		}
	}

	// Replace the previous sender only after the new pipeline is ready.
	// If conversion failed, the existing sender has not been disturbed.
	if replace >= 0 {
		// Detach the old source and drain its queue before attaching the new
		// one. This prevents the two senders from interleaving RTP packets.
		old := c.Senders[replace]
		old.Close()
		old.Wait()
		c.Senders[replace] = sender
	} else {
		c.Senders = append(c.Senders, sender)
	}

	// Attach the input and keep the local track linked to the current
	// sender so incoming RTCP keyframe requests reach the correct source.
	sender.Bind(track)
	localTrack.setSender(sender)

	// Initial passive senders start on connection; new senders added during
	// renegotiation start in GetAnswer. Active producers and replacements
	// on connected peers must start here because the connection callback
	// may already have run.
	if c.Mode == core.ModeActiveProducer || replace >= 0 && c.pc.ConnectionState() == webrtc.PeerConnectionStateConnected {
		sender.Start()
	}
	return nil
}
