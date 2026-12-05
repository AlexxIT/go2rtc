package rtsp

import (
	"errors"
	"io"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h265"
	"github.com/AlexxIT/go2rtc/pkg/mjpeg"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/pion/rtp"
)

func (c *Conn) GetMedias() []*core.Media {
	//core.Assert(c.Medias != nil)
	return c.Medias
}

func (c *Conn) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) (err error) {
	var channel byte

	switch c.mode {
	case core.ModeActiveProducer: // backchannel
		c.stateMu.Lock()
		defer c.stateMu.Unlock()

		if c.state.Load() == StatePlay {
			// try a separate session first, so the running session is not interrupted
			if err = c.addBackchannel(media, codec, track); err == nil {
				return
			}
			c.Fire("RTSP backchannel session failed: " + err.Error())

			if err = c.Reconnect(); err != nil {
				return
			}
		}

		if channel, err = c.SetupMedia(media); err != nil {
			return
		}

		c.state.Store(StateSetup)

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
	// important to send original codec for valid IsRTP check
	sender.Handler = c.packetWriter(track.Codec, channel, codec.PayloadType)

	if c.mode == core.ModeActiveProducer {
		// Fix Reolink Doorbell https://github.com/AlexxIT/go2rtc/issues/331
		switch track.Codec.Name {
		case core.CodecPCMA:
			sender.Handler = pcm.RepackG711(true, sender.Handler)
		case core.CodecPCMU:
			// Newer Reolink doorbell firmware negotiates PCMU instead of PCMA.
			// It needs the same repack, but with monotonic timestamps: with
			// zeroTS the camera replays frames and the audio doubles.
			sender.Handler = pcm.RepackG711(false, sender.Handler)
		}
	}

	sender.HandleRTP(track)

	c.Senders = append(c.Senders, sender)
	return nil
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

	video := codec.IsVideo()
	if video {
		buf = make([]byte, startVideoBuf)
	} else {
		buf = make([]byte, startAudioBuf)
	}

	flushBuf := func() {
		//log.Printf("[rtsp] channel:%2d write_size:%6d buffer_size:%6d", channel, n, len(buf))
		if err := c.writeInterleavedData(buf[:n]); err == nil {
			c.Send += n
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
		case core.CodecAAC:
			handlerFunc = aac.RTPPay(handlerFunc)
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
