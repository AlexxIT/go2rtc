package rtsp

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
)

func (c *Conn) GetTrack(media *core.Media, codec *core.Codec) (*core.Receiver, error) {
	core.Assert(media.Direction == core.DirectionRecvonly)

	for _, track := range c.Receivers {
		if track.Codec == codec {
			return track, nil
		}
	}

	c.stateMu.Lock()
	defer c.stateMu.Unlock()

	var channel byte

	switch c.mode {
	case core.ModeActiveProducer:
		if c.state.Load() == StatePlay {
			if err := c.Reconnect(); err != nil {
				return nil, err
			}
		}

		var err error
		channel, err = c.SetupMedia(media)
		if err != nil {
			return nil, err
		}

		c.state.Store(StateSetup)
	case core.ModePassiveConsumer:
		// Backchannel
		channel = byte(len(c.Senders)) * 2
	default:
		return nil, errors.New("rtsp: wrong mode for GetTrack")
	}

	track := core.NewReceiver(media, codec)
	track.ID = channel
	if c.Keyframe != "" && media.Kind == core.KindVideo {
		c.keyframeChan.Store(uint32(channel))
		track.OnKeyframe(c.RequestKeyframe)
	}
	c.Receivers = append(c.Receivers, track)

	return track, nil
}

func (c *Conn) Start() (err error) {
	core.Assert(c.mode == core.ModeActiveProducer || c.mode == core.ModePassiveProducer)

	for {
		ok := false

		c.stateMu.Lock()
		switch c.state.Load() {
		case StateNone:
			err = nil
		case StateConn:
			err = errors.New("start from CONN state")
		case StateSetup:
			switch c.mode {
			case core.ModeActiveProducer:
				err = c.Play()
			case core.ModePassiveProducer:
				err = nil
			default:
				err = errors.New("start from wrong mode: " + c.mode.String())
			}

			if err == nil {
				c.state.Store(StatePlay)
				ok = true
			}
		}
		c.stateMu.Unlock()

		if !ok {
			return
		}

		// Handler can return different states:
		// 1. None after PLAY should exit without error
		// 2. Play after PLAY should exit from Start with error
		// 3. Setup after PLAY should Play once again
		err = c.Handle()
	}
}

func (c *Conn) Stop() (err error) {
	for _, receiver := range c.Receivers {
		receiver.Close()
	}
	for _, sender := range c.Senders {
		sender.Close()
	}

	c.stateMu.Lock()
	if c.state.Load() != StateNone {
		c.state.Store(StateNone)
		err = c.Close()
	}
	c.stopBackchannel()
	c.stateMu.Unlock()

	return
}

func (c *Conn) MarshalJSON() ([]byte, error) {
	return json.Marshal(c.Connection)
}

// pruneSenders closes and forgets detached senders in the main session.
// Closing a receiver detaches its children but does not close their queues.
// Keep the negotiated transport: it can be reused until the session ends.
// Caller must serialize track changes, as for AddTrack and Reconnect.
func (c *Conn) pruneSenders() {
	c.Senders = slices.DeleteFunc(c.Senders, func(sender *core.Sender) bool {
		if sender.HasParent() {
			return false
		}
		sender.Close()
		return true
	})
}

func (c *Conn) Reconnect() error {
	c.Fire("RTSP reconnect")

	// Restore only tracks that are still attached. In particular, do not
	// reserve the camera speaker again for a disconnected microphone.
	c.pruneSenders()

	// Close the connection only after the camera answers TEARDOWN, but not
	// longer than responseTimeout. A camera that is still releasing the session
	// may refuse the new one. For example, a Dahua doorbell answers 404 to the
	// backchannel DESCRIBE after a refused separate session.
	_, _ = c.roundTrip(&tcp.Request{Method: MethodTeardown, URL: c.URL})
	_ = c.closeConn()

	// start new session
	if err := c.Dial(); err != nil {
		return err
	}
	if err := c.Describe(); err != nil {
		return err
	}

	// restore previous medias
	for _, receiver := range c.Receivers {
		if _, err := c.SetupMedia(receiver.Media); err != nil {
			return err
		}
	}
	for _, sender := range c.Senders {
		// Multiple microphones may share the same backchannel media.
		// Restore its transport only once in the new session.
		if _, ok := c.setupChannels[sender.Media]; ok {
			continue
		}
		if _, err := c.SetupMedia(sender.Media); err != nil {
			return err
		}
	}

	return nil
}
