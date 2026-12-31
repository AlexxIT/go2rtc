package tapo

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/mpegts"
)

func (c *Client) GetMedias() []*core.Media {
	if c.medias == nil {
		video, audio, ok := c.probe()
		if !ok && c.isStarted() {
			// started for the backchannel only, so the stream can't be probed,
			// use the codecs of the first Tapo cameras
			video = &core.Codec{Name: core.CodecH264, ClockRate: 90000, PayloadType: core.PayloadTypeRAW}
			audio = &core.Codec{Name: core.CodecPCMA, ClockRate: 8000, PayloadType: 8}
		}
		// If the camera sends nothing (privacy mode), there is no video and audio,
		// so the stream takes them from the next source.

		var medias []*core.Media
		if video != nil {
			medias = append(medias, &core.Media{
				Kind:      core.KindVideo,
				Direction: core.DirectionRecvonly,
				Codecs:    []*core.Codec{video},
			})
		}
		if audio != nil {
			medias = append(medias, &core.Media{
				Kind:      core.KindAudio,
				Direction: core.DirectionRecvonly,
				Codecs:    []*core.Codec{audio},
			})
		}
		// don't know if all Tapo has this capabilities...
		medias = append(medias, &core.Media{
			Kind:      core.KindAudio,
			Direction: core.DirectionSendonly,
			Codecs: []*core.Codec{
				{Name: core.CodecPCMA, ClockRate: 8000, PayloadType: 8},
			},
		})

		for _, media := range medias {
			if c.Media != "" && !strings.Contains(c.Media, media.Kind) {
				continue
			}
			if !c.Backchannel && media.Direction == core.DirectionSendonly {
				continue
			}
			c.medias = append(c.medias, media)
		}
	}

	return c.medias
}

func (c *Client) GetTrack(media *core.Media, codec *core.Codec) (*core.Receiver, error) {
	for _, track := range c.receivers {
		if track.Codec == codec {
			return track, nil
		}
	}

	if err := c.SetupStream(); err != nil {
		return nil, err
	}

	track := core.NewReceiver(media, codec)
	switch media.Kind {
	case core.KindVideo, core.KindAudio:
		track.ID = mpegts.StreamType(codec)
	}
	c.receivers = append(c.receivers, track)
	return track, nil
}

var probeTimeout = core.ProbeTimeout

// probeAudioTime is how long probe waits for audio packets (in video time),
// if the first PMT has no audio track. Some cameras (C840) add the audio track
// in a later PMT, a few milliseconds after the video track.
const probeAudioTime = mpegts.ClockRate / 2

// probe starts the stream and reads it until it knows the codecs of the tracks,
// like an RTSP client reads them from the SDP. Cameras send H264 or H265 video
// and PCMA, PCMU, AAC or Opus audio.
// Packets read during the probe are kept for Handle.
// ok is false if the stream can't be probed or the camera sends no PMT.
func (c *Client) probe() (video, audio *core.Codec, ok bool) {
	if err := c.SetupStream(); err != nil {
		return
	}

	_ = c.conn1.SetReadDeadline(time.Now().Add(probeTimeout))
	defer c.conn1.SetReadDeadline(time.Time{})

	var video0 uint32 // timestamp of the first video packet
	var hasVideo bool

	for {
		pkt, err := c.readPacket()
		if err != nil {
			if audio != nil && audio.ClockRate == 0 {
				audio = nil // no AAC packet before the timeout
			}
			return
		}

		if pkt.PayloadType == mpegts.StreamTypeMetadata {
			// the demuxer returns stream types from the first PMT before any PES packet
			ok = true
			for _, streamType := range pkt.Payload {
				switch streamType {
				case mpegts.StreamTypeH264:
					video = &core.Codec{Name: core.CodecH264, ClockRate: 90000, PayloadType: core.PayloadTypeRAW}
				case mpegts.StreamTypeH265:
					video = &core.Codec{Name: core.CodecH265, ClockRate: 90000, PayloadType: core.PayloadTypeRAW}
				case mpegts.StreamTypePCMATapo, mpegts.StreamTypePCMUTapo,
					mpegts.StreamTypeAAC, mpegts.StreamTypePrivateOPUS:
					audio = audioCodec(streamType, nil)
				}
			}
			continue
		}

		if err = c.packets.Add(pkt); err != nil {
			return
		}

		switch pkt.PayloadType {
		case mpegts.StreamTypeH264, mpegts.StreamTypeH265:
			if !hasVideo {
				video0, hasVideo = pkt.Timestamp, true
			} else if audio == nil && int32(pkt.Timestamp-video0) >= probeAudioTime {
				// signed difference, because the first timestamps can go back
				return // no audio track
			}
		case mpegts.StreamTypePCMATapo, mpegts.StreamTypeAAC, mpegts.StreamTypePrivateOPUS:
			// PCMU packets are already transcoded to PCMA in readPacket
			if audio == nil || audio.ClockRate == 0 {
				audio = audioCodec(pkt.PayloadType, pkt.Payload)
			}
		}

		if ok && audio != nil && audio.ClockRate != 0 {
			return
		}
	}
}

// audioCodec returns the codec of the audio stream type. AAC config comes
// with the first AAC packet, so without it the codec has zero ClockRate.
func audioCodec(streamType byte, payload []byte) *core.Codec {
	switch streamType {
	case mpegts.StreamTypePCMATapo, mpegts.StreamTypePCMUTapo:
		// PCMU is transcoded to PCMA in readPacket
		return &core.Codec{Name: core.CodecPCMA, ClockRate: 8000, PayloadType: 8}
	case mpegts.StreamTypePrivateOPUS:
		return &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}
	case mpegts.StreamTypeAAC:
		if payload != nil {
			if codec := aac.RTPToCodec(payload); codec != nil {
				return codec
			}
		}
		return &core.Codec{Name: core.CodecAAC}
	}
	return nil
}

func (c *Client) isStarted() bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.started
}

func (c *Client) Start() error {
	c.stateMu.Lock()
	c.started = true
	c.stateMu.Unlock()

	return c.Handle()
}

func (c *Client) Stop() error {
	for _, receiver := range c.receivers {
		receiver.Close()
	}
	if c.sender != nil {
		c.sender.Close()
	}
	return c.Close()
}

func (c *Client) MarshalJSON() ([]byte, error) {
	info := &core.Connection{
		ID:         core.ID(c),
		FormatName: c.url.Scheme,
		Protocol:   "http",
		Medias:     c.medias,
		Recv:       c.recv,
		Receivers:  c.receivers,
		Send:       c.send,
	}
	if c.sender != nil {
		info.Senders = []*core.Sender{c.sender}
	}
	if c.conn1 != nil {
		info.RemoteAddr = c.conn1.RemoteAddr().String()
	}
	return json.Marshal(info)
}
