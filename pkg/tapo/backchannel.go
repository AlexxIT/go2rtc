package tapo

import (
	"bytes"
	"io"
	"net"
	"strconv"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/mpegts"
	"github.com/pion/rtp"
)

// The camera has a single talk channel, so an idle session must be released
// or a long-living stream would hold it forever.
var talkIdleTimeout = 5 * time.Second

const (
	talkRetryTimeout = 2 * time.Second
	talkReplyTimeout = 5 * time.Second
)

func (c *Client) AddTrack(media *core.Media, _ *core.Codec, track *core.Receiver) error {
	c.talkMu.Lock()
	defer c.talkMu.Unlock()

	if c.session2 == "" {
		if err := c.openTalk(track.Codec.ClockRate); err != nil {
			return err
		}
	}

	if c.sender == nil {
		c.sender = core.NewSender(media, track.Codec)
		c.sender.Handler = c.writeTalk
	}

	c.sender.HandleRTP(track)
	return nil
}

func (c *Client) SetupBackchannel() (err error) {
	// if conn1 is not used - we will use it for backchannel
	// or we need to start another conn for session2
	if c.session1 != "" {
		if c.conn2, err = c.newConn(); err != nil {
			return
		}
	} else {
		c.conn2 = c.conn1
	}

	if c.conn2 != c.conn1 {
		_ = c.conn2.SetReadDeadline(time.Now().Add(talkReplyTimeout))
		defer c.conn2.SetReadDeadline(time.Time{})
	}

	c.session2, err = c.Request(c.conn2, []byte(`{"params":{"talk":{"mode":"aec"},"method":"get"},"seq":3,"type":"request"}`))
	return
}

func (c *Client) WriteBackchannel(body []byte) (err error) {
	// TODO: fixme (size)
	buf := bytes.NewBuffer(nil)
	buf.WriteString("----client-stream-boundary--\r\n")
	buf.WriteString("Content-Type: audio/mp2t\r\n")
	buf.WriteString("X-If-Encrypt: 0\r\n")
	buf.WriteString("X-Session-Id: " + c.session2 + "\r\n")
	buf.WriteString("Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n")
	buf.Write(body)

	_, err = buf.WriteTo(c.conn2)
	return
}

// openTalk and closeTalk must be called with talkMu held
func (c *Client) openTalk(clockRate uint32) error {
	if err := c.SetupBackchannel(); err != nil {
		c.closeTalk()
		return err
	}

	c.talkMuxer = mpegts.NewMuxer()
	c.talkPID = c.talkMuxer.AddTrack(mpegts.StreamTypePCMATapo, clockRate)
	if err := c.WriteBackchannel(c.talkMuxer.GetHeader()); err != nil {
		c.closeTalk()
		return err
	}

	// talk on conn1 lives and dies with the stream connection
	if conn := c.conn2; conn != c.conn1 {
		go c.watchTalk(conn)
		c.talkIdle = time.AfterFunc(talkIdleTimeout, func() {
			c.releaseTalk(conn)
		})
	}

	return nil
}

func (c *Client) closeTalk() {
	if c.talkIdle != nil {
		c.talkIdle.Stop()
		c.talkIdle = nil
	}
	if c.conn2 != nil && c.conn2 != c.conn1 {
		_ = c.conn2.Close()
	}
	c.conn2 = nil
	c.session2 = ""
}

func (c *Client) releaseTalk(conn net.Conn) {
	c.talkMu.Lock()
	if c.conn2 == conn {
		c.closeTalk()
	}
	c.talkMu.Unlock()
}

// watchTalk drains camera replies and notices when the camera drops the session
func (c *Client) watchTalk(conn net.Conn) {
	_, _ = io.Copy(io.Discard, conn)
	c.releaseTalk(conn)
}

func (c *Client) writeTalk(packet *rtp.Packet) {
	c.talkMu.Lock()
	defer c.talkMu.Unlock()

	if c.session2 == "" {
		// reopening talk on conn1 would race with the stream reader
		if c.talkClosed || c.session1 == "" || time.Since(c.talkFailed) < talkRetryTimeout {
			return
		}
		if err := c.openTalk(c.sender.Codec.ClockRate); err != nil {
			c.talkFailed = time.Now()
			return
		}
	}

	b := c.talkMuxer.GetPayload(c.talkPID, packet.Timestamp, packet.Payload)
	if err := c.WriteBackchannel(b); err != nil {
		c.closeTalk()
		return
	}

	if c.talkIdle != nil {
		c.talkIdle.Reset(talkIdleTimeout)
	}
}
