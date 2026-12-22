package webrtc

import (
	"fmt"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/webrtc/v4"
)

func (c *Conn) GetTrack(media *core.Media, codec *core.Codec) (*core.Receiver, error) {
	core.Assert(media.Direction == core.DirectionRecvonly)

	// GetTrack can be called concurrently by a consumer and OnTrack.
	// Serialize receiver lookup and creation to avoid duplicate receivers.
	c.receiverMu.Lock()
	defer c.receiverMu.Unlock()

	for _, track := range c.Receivers {
		if track.Codec == codec {
			return track, nil
		}
	}

	switch c.Mode {
	case core.ModePassiveConsumer: // backchannel from browser
		mimeType := MimeType(codec)
		if mimeType == "" {
			return nil, fmt.Errorf("webrtc: unsupported codec %s", codec.Name)
		}

		// set codec for consumer recv track so remote peer should send media with this codec
		params := []webrtc.RTPCodecParameters{{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:  mimeType,
				ClockRate: codec.ClockRate,
				Channels:  uint16(codec.Channels),
			},
			PayloadType: 0, // don't know if this necessary
		}}

		// keep codec of the already sending track on this transceiver
		// (sendonly => sendrecv after renegotiation)
		for _, sender := range c.Senders {
			if sender.Media.ID != media.ID || sender.Codec.Match(codec) {
				continue
			}

			if mimeType = MimeType(sender.Codec); mimeType == "" {
				continue
			}

			params = append(params, webrtc.RTPCodecParameters{
				RTPCodecCapability: webrtc.RTPCodecCapability{
					MimeType:  mimeType,
					ClockRate: sender.Codec.ClockRate,
					Channels:  uint16(sender.Codec.Channels),
				},
				PayloadType: webrtc.PayloadType(sender.Codec.PayloadType),
			})
		}

		tr := c.getTranseiver(media.ID)
		if tr == nil {
			return nil, fmt.Errorf("webrtc: no transceiver for MID %s", media.ID)
		}

		_ = tr.SetCodecPreferences(params)

	case core.ModePassiveProducer, core.ModeActiveProducer:
		// Passive producers: OBS Studio via WHIP or Browser
		// Active producers: go2rtc as WebRTC client or WebTorrent
		//
		// The remote may answer one media with several payload types and then
		// transmit on one that is not the first (Google Nest/SDM answers an
		// H264 offer with two payload types and streams on the second). A
		// consumer that attached before the first RTP packet already owns a
		// Receiver for the first codec, so OnTrack must reuse it instead of
		// creating a second Receiver that no consumer is wired to. Only a
		// compatible codec is adopted (same name, clock rate and channels);
		// a switch to a different codec still gets its own Receiver.
		for _, track := range c.Receivers {
			if track.Media == media && track.Codec.Match(codec) {
				track.Codec = codec
				return track, nil
			}
		}

	default:
		panic(core.Caller())
	}

	track := core.NewReceiver(media, codec)
	c.Receivers = append(c.Receivers, track)
	return track, nil
}

func (c *Conn) Start() error {
	c.closed.Wait()
	return nil
}

// Stop overrides core.Connection.Stop, because OnTrack can still be adding
// receivers in GetTrack while the connection is stopping.
func (c *Conn) Stop() error {
	c.receiverMu.Lock()
	receivers := append([]*core.Receiver(nil), c.Receivers...)
	c.receiverMu.Unlock()

	for _, receiver := range receivers {
		receiver.Close()
	}
	for _, sender := range c.Senders {
		sender.Close()
	}
	return c.pc.Close()
}
