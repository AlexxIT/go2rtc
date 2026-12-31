package rtsp

import (
	"errors"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
)

// addBackchannel - send backchannel with a separate RTSP session, so the running
// session (video and audio from the camera) is not interrupted by a reconnect.
// Used when two-way audio is enabled for an already playing stream.
func (c *Conn) addBackchannel(media *core.Media, track *core.Receiver) (err error) {
	// A new consumer may arrive before the stream has cleaned up the old one.
	c.stopUnusedBackchannel()

	if c.backchannel != nil {
		return errors.New("rtsp: backchannel session already exists")
	}

	bc := NewClient(c.uri)
	bc.Backchannel = true
	bc.PacketSize = c.PacketSize
	bc.Timeout = c.Timeout
	bc.TLSConfig = c.TLSConfig
	bc.Transport = c.Transport
	bc.UserAgent = c.UserAgent

	if err = bc.Dial(); err != nil {
		return
	}

	defer func() {
		if err != nil {
			_ = bc.Close()
		}
	}()

	if err = bc.Describe(); err != nil {
		return
	}

	var bcMedia *core.Media
	for _, m := range bc.Medias {
		if m.ID == media.ID && m.Direction == media.Direction {
			bcMedia = m
			break
		}
	}
	if bcMedia == nil {
		return errors.New("rtsp: backchannel media not found")
	}

	// DESCRIBE belongs to this new session. Its codec list and payload
	// types need not match those of the main session. Match the input
	// against this media before reserving the camera speaker with SETUP.
	codec := transcode.MatchCodec(bcMedia, track.Codec)
	if codec == nil {
		return errors.New("rtsp: backchannel codec not found")
	}

	channel, err := bc.SetupMedia(bcMedia)
	if err != nil {
		return
	}

	// wait for PLAY response, so we know the camera accepts the session
	if _, err = bc.Do(&tcp.Request{Method: MethodPlay, URL: bc.URL}); err != nil {
		return
	}

	bc.playOK.Store(true)
	bc.state.Store(StatePlay)

	// Use the negotiated media and codec of the separate session. The
	// same writer as in AddTrack handles conversion and packetization.
	sender := core.NewSender(bcMedia, codec)
	sender.Handler = bc.backchannelWriter(codec, track.Codec, channel)
	if sender.Handler == nil {
		return errors.New("rtsp: unsupported backchannel codec")
	}

	sender.HandleRTP(track)

	// keep sender in the backchannel session, so a reconnect of the main session
	// doesn't setup the backchannel media for the second time
	bc.Senders = append(bc.Senders, sender)
	c.backchannel = bc

	// process keepalive and responses from the camera
	go func() {
		_ = bc.Handle()
	}()

	return nil
}

// StopUnusedTracks releases resources no longer used by attached tracks.
// In the main session, unused backchannel senders can be removed locally,
// but their RTSP transport stays configured until the session ends.
func (c *Conn) StopUnusedTracks() {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()

	if c.mode == core.ModeActiveProducer {
		c.pruneSenders()
	}
	c.stopUnusedBackchannel()
}

// Caller holds c.stateMu.
func (c *Conn) stopUnusedBackchannel() {
	if c.backchannel == nil {
		return
	}

	for _, sender := range c.backchannel.Senders {
		if sender.HasParent() {
			return
		}
	}

	c.stopBackchannel()
}

// Caller holds c.stateMu.
func (c *Conn) stopBackchannel() {
	if c.backchannel != nil {
		_ = c.backchannel.Stop()
		c.backchannel = nil
	}
}
