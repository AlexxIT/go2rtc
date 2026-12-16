package rtsp

import (
	"errors"
	"io"
	"math/rand/v2"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h265"
	"github.com/AlexxIT/go2rtc/pkg/mjpeg"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
)

func (c *Conn) GetMedias() []*core.Media {
	//core.Assert(c.Medias != nil)
	return c.Medias
}

func (c *Conn) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) (err error) {
	var channel byte

	// Reject an unsupported audio conversion before SETUP or reconnect.
	// AddTrack may also be called directly, outside stream negotiation.
	if c.mode == core.ModeActiveProducer && backchannelNeedsTranscode(codec, track.Codec) &&
		!transcode.CanTranscode(codec, track.Codec) {
		return errors.New("rtsp: unsupported audio transcoding")
	}

	switch c.mode {
	case core.ModeActiveProducer: // backchannel
		c.stateMu.Lock()
		defer c.stateMu.Unlock()

		// A new microphone may arrive before the stream cleans up the old one.
		c.pruneSenders()

		// A previous fallback may have configured the backchannel in the
		// main session. Disconnecting the microphone does not undo that SETUP.
		// Channel zero is valid, so check for the presence of the map entry.
		var configured bool
		channel, configured = c.setupChannels[media]
		if !configured && c.state.Load() == StatePlay {
			failed := "session"
			if c.NoPlay && c.Transport != "udp" {
				// A camera that plays the backchannel without a new PLAY and may
				// refuse a separate session, like a Dahua doorbell. UDP needs
				// sockets that Handle has already started with.
				failed = "setup"
				if channel, err = c.SetupMedia(media); err == nil {
					configured = true
				}
			} else if err = c.addBackchannel(media, track); err == nil {
				// Tried a separate session first to avoid interrupting video.
				// The separate session negotiates its own output codec.
				return
			}

			if !configured {
				c.Fire("RTSP backchannel " + failed + " failed: " + err.Error())

				// Some cameras require backchannel in the main session.
				// Reconnect restores previously configured tracks before PLAY.
				if err = c.Reconnect(); err != nil {
					return
				}
				channel, configured = c.setupChannels[media]
			}
		}

		if !configured {
			if channel, err = c.SetupMedia(media); err != nil {
				return
			}
		}

		// Reusing a transport in a playing session must not trigger another
		// PLAY. A new or reconnected session still needs to start playing.
		if c.state.Load() != StatePlay {
			c.state.Store(StateSetup)
		}

	case core.ModePassiveConsumer:
		channel = byte(len(c.Senders)) * 2

		// for consumer is better to use original track codec
		codec = track.Codec.Clone()
		// generate new payload type, starting from 96
		codec.PayloadType = byte(96 + len(c.Senders))

	default:
		panic(core.Caller())
	}

	// save original codec to sender (can have Codec.Name = ANY)
	sender := core.NewSender(media, codec)
	// Only the active RTSP client sends transcoded backchannel audio.
	// The passive RTSP server retains the original packetization path.
	if c.mode == core.ModeActiveProducer {
		sender.Handler = c.backchannelWriter(codec, track.Codec, channel)
		if sender.Handler == nil {
			return errors.New("rtsp: unsupported backchannel codec")
		}
	} else {
		// important to send original codec for valid IsRTP check
		sender.Handler = c.packetWriter(track.Codec, channel, codec.PayloadType)
	}

	sender.HandleRTP(track)

	c.Senders = append(c.Senders, sender)
	return nil
}

func backchannelNeedsTranscode(dst, src *core.Codec) bool {
	return (pcm.BytesPerRTPTick(dst) != 0 || dst.Name == core.CodecAAC) &&
		!transcode.SameFormat(dst, src)
}

// backchannelWriter builds the same audio pipeline for the main and separate
// RTSP sessions. It converts samples only when the destination format differs
// from the source. The existing sender queue serializes calls to the handler.
func (c *Conn) backchannelWriter(dst, src *core.Codec, channel byte) core.HandlerFunc {
	// When copying, packetWriter still needs the source's raw/RTP format.
	wire := src

	convert := backchannelNeedsTranscode(dst, src)
	if convert {
		// AAC is already packetized by the transcoder. PCM/G.711/G.722
		// payloads are passed directly to the writer in the output byte order.
		wire = dst
		if dst.Name != core.CodecAAC {
			// Avoid applying RTP-specific input processing (LittleToBig) again.
			wire = dst.Clone()
			wire.PayloadType = core.PayloadTypeRAW
		}
	}

	// Use the actual sample format for packetization, but always use the
	// payload type negotiated with the camera for the outgoing RTP header.
	handler := c.packetWriter(wire, channel, dst.PayloadType)

	// Apply the existing A-law workaround to the output, not the input.
	if wire.Name == core.CodecPCMA {
		// Fix Reolink Doorbell https://github.com/AlexxIT/go2rtc/issues/331
		handler = pcm.RepackG711(true, handler)
	}

	// Wrap the writer last so samples are converted before repacketization.
	// transcode.Handler generates timestamps in the output sample clock.
	if convert {
		handler = transcode.Handler(dst, src, handler)
	}

	return handler
}

const (
	startVideoBuf      = 32 * 1024   // 32KB
	startAudioBuf      = 2 * 1024    // 2KB
	maxBuf             = 1024 * 1024 // 1MB
	rtpHdr             = 12          // basic RTP header size
	intHdr             = 4           // interleaved header size
	maxInterleavedSize = 0xFFFF
)

func (c *Conn) packetWriter(codec *core.Codec, channel, payloadType uint8) core.HandlerFunc {
	var buf []byte
	var n int

	ssrc := rand.Uint32() | 1

	video := codec.IsVideo()
	if video {
		buf = make([]byte, startVideoBuf)
	} else {
		buf = make([]byte, startAudioBuf)
	}

	flushBuf := func() {
		//log.Printf("[rtsp] channel:%2d write_size:%6d buffer_size:%6d", channel, n, len(buf))
		if err := c.writeInterleavedData(buf[:n]); err == nil {
			// senders of different microphones share the connection
			c.writeMu.Lock()
			c.Send += n
			c.writeMu.Unlock()
		}
		n = 0
	}

	handlerFunc := func(packet *rtp.Packet) {
		if c.state.Load() == StateNone {
			return
		}

		clone := rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				Marker:         packet.Marker,
				PayloadType:    payloadType,
				SequenceNumber: packet.SequenceNumber,
				Timestamp:      packet.Timestamp,
				SSRC:           packet.SSRC,
			},
			Payload: packet.Payload,
		}

		// Packetizers may leave SSRC unset. Keep a stable SSRC for this track.
		if clone.SSRC == 0 {
			clone.SSRC = ssrc
		}

		if !video {
			packet.Marker = true // better to have marker on all audio packets
		}

		if len(packet.Payload) > maxInterleavedSize-rtpHdr {
			return
		}

		size := rtpHdr + len(packet.Payload)

		if need := n + intHdr + size; need > len(buf) {
			if need > maxBuf {
				flushBuf()
				need = intHdr + size
			}
			if l := len(buf); need > l {
				buf = append(buf, make([]byte, max(l*2, need)-l)...)
			}
		}

		//log.Printf("[RTP] codec: %s, size: %6d, ts: %10d, pt: %2d, ssrc: %d, seq: %d, mark: %v", codec.Name, len(packet.Payload), packet.Timestamp, packet.PayloadType, packet.SSRC, packet.SequenceNumber, packet.Marker)

		chunk := buf[n:]
		_ = chunk[4] // bounds
		chunk[0] = '$'
		chunk[1] = channel
		chunk[2] = byte(size >> 8)
		chunk[3] = byte(size)

		if _, err := clone.MarshalTo(chunk[4:]); err != nil {
			return
		}

		n += 4 + size

		if !packet.Marker || !c.playOK.Load() {
			// collect continious video packets to buffer
			// or wait OK for PLAY command for backchannel
			//log.Printf("[rtsp] collecting buffer ok=%t", c.playOK)
			return
		}

		flushBuf()
	}

	if !codec.IsRTP() {
		switch codec.Name {
		case core.CodecH264:
			handlerFunc = h264.RTPPay(c.PacketSize, handlerFunc)
		case core.CodecH265:
			handlerFunc = h265.RTPPay(c.PacketSize, handlerFunc)
		case core.CodecAAC, core.CodecELD:
			handlerFunc = aac.RTPPay(codec, handlerFunc)
		case core.CodecJPEG:
			handlerFunc = mjpeg.RTPPay(handlerFunc)
		}
	} else if codec.Name == core.CodecPCML {
		handlerFunc = pcm.LittleToBig(handlerFunc)
	} else if c.PacketSize != 0 {
		switch codec.Name {
		case core.CodecH264:
			handlerFunc = h264.RTPPay(c.PacketSize, handlerFunc)
			handlerFunc = h264.RTPDepay(codec, handlerFunc)
		case core.CodecH265:
			handlerFunc = h265.RTPPay(c.PacketSize, handlerFunc)
			handlerFunc = h265.RTPDepay(codec, handlerFunc)
		}
	}

	return handlerFunc
}

func (c *Conn) writeInterleavedData(data []byte) error {
	if c.Transport != "udp" {
		return c.write(data)
	}

	for len(data) > 0 {
		if len(data) < intHdr {
			return io.ErrUnexpectedEOF
		}
		if data[0] != '$' {
			return errors.New("invalid RTSP interleaved header")
		}

		channel := data[1]
		size := int(data[2])<<8 | int(data[3])
		if intHdr+size > len(data) {
			return io.ErrUnexpectedEOF
		}
		rtpData := data[intHdr : intHdr+size]

		if _, err := c.WriteToUDP(rtpData, channel); err != nil {
			return err
		}

		data = data[intHdr+size:]
	}

	return nil
}
