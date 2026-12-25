package homekit

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/hap"
	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
	"github.com/pion/rtp"
)

const (
	typeSpeaker = "113"

	talkConfig = "F8F03000" // AAC-ELD, 16000 Hz, mono, 480 samples
	talkFrame  = 30 * time.Millisecond
)

// talkMedia returns nil if the camera has no speaker or doesn't support AAC-ELD 16 kHz.
func talkMedia(acc *hap.Accessory, codecs []camera.AudioCodecConfiguration) *core.Media {
	if acc.GetService(typeSpeaker) == nil || !slices.ContainsFunc(codecs, isTalkCodec) {
		return nil
	}
	return &core.Media{
		Kind:      core.KindAudio,
		Direction: core.DirectionSendonly,
		Codecs: []*core.Codec{
			{Name: core.CodecAAC, ClockRate: 16000, Channels: 1, FmtpLine: aac.FMTP + talkConfig},
		},
	}
}

func isTalkCodec(codec camera.AudioCodecConfiguration) bool {
	return codec.CodecType == camera.AudioCodecTypeAACELD &&
		slices.ContainsFunc(codec.CodecParams, func(param camera.AudioCodecParameters) bool {
			return param.Channels == 1 && slices.Contains(param.SampleRate, camera.AudioCodecSampleRate16Khz)
		})
}

// AddTrack sends audio to the camera speaker. Audio is dropped until the stream is started.
func (c *Client) AddTrack(media *core.Media, _ *core.Codec, track *core.Receiver) error {
	// codecs matching ignores the AAC profile, so ordinary AAC-LC can get here
	config := core.Between(track.Codec.FmtpLine, "config=", ";")
	if !strings.EqualFold(config, talkConfig) {
		return errors.New("homekit: camera speaker supports only AAC-ELD 16000 Hz mono with 480 samples")
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.stream != nil && c.talk == nil {
		return errors.New("homekit: stream is started without AAC-ELD 16000 Hz")
	}

	// the camera has one speaker, so a new track replaces the previous one
	for _, sender := range c.Senders {
		sender.Close()
	}

	sender := core.NewSender(media, track.Codec)
	sender.Handler = func(packet *rtp.Packet) {
		c.writeTalk(sender, packet)
	}
	if track.Codec.IsRTP() {
		sender.Handler = aac.RTPDepay(track.Codec, sender.Handler)
	}
	sender.HandleRTP(track)
	c.Senders = []*core.Sender{sender}
	return nil
}

// startTalk prepares one packetizer for all tracks of the stream, because the
// camera drops packets if the sequence starts again in the same SRTP session.
func (c *Client) startTalk() {
	codec := &core.Codec{FmtpLine: aac.FMTP + talkConfig}
	c.talk = aac.RTPPay(codec, func(packet *rtp.Packet) {
		if n, err := c.audioSession.WriteRTP(packet); err == nil {
			c.Send += n
		}
	})
}

// writeTalk sends one AAC frame in real time, because sources can send them in bursts.
func (c *Client) writeTalk(sender *core.Sender, packet *rtp.Packet) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// a replaced sender can still have packets in the queue
	if c.talk == nil || c.Senders[0] != sender {
		return
	}

	if wait := time.Until(c.talkNext); wait > 0 {
		time.Sleep(wait)
	} else {
		c.talkNext = time.Now()
	}
	c.talkNext = c.talkNext.Add(talkFrame)

	c.talk(packet)
}

// stopTalk stops sending and ends the stream, so the camera can release the speaker.
func (c *Client) stopTalk() {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.talk != nil && len(c.Senders) > 0 {
		_ = c.stream.Close()
	}
	c.talk = nil
}
