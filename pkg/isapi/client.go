package isapi

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/xnet"
)

// Deprecated: should be rewritten to core.Connection
type Client struct {
	core.Listener

	url     string
	channel string
	conn    net.Conn

	medias []*core.Media
	sender *core.Sender
	send   int
}

func Dial(rawURL string) (*Client, error) {
	// check if url is valid url
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}

	if u.Port() == "443" {
	    u.Scheme = "https"
	} else {
	    u.Scheme = "http"
	}
	u.Path = ""

	client := &Client{url: u.String()}
	if err = client.Dial(); err != nil {
		return nil, err
	}
	return client, err
}

func (c *Client) Dial() (err error) {
	link := c.url + "/ISAPI/System/TwoWayAudio/channels"
	req, err := http.NewRequest("GET", link, nil)
	if err != nil {
		return err
	}

	res, err := xnet.Do(req)
	if err != nil {
		return
	}

	// xnet uses a dedicated connection; reading the body to EOF is not
	// enough to release it.
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return errors.New(res.Status)
	}

	b, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}

	xml := string(b)

	codec := core.Between(xml, `<audioCompressionType>`, `<`)
	switch codec {
	case "G.711ulaw":
		codec = core.CodecPCMU
	case "G.711alaw":
		codec = core.CodecPCMA
	default:
		return nil
	}

	c.channel = core.Between(xml, `<id>`, `<`)

	media := &core.Media{
		Kind:      core.KindAudio,
		Direction: core.DirectionSendonly,
		Codecs: []*core.Codec{
			{Name: codec, ClockRate: 8000},
		},
	}
	c.medias = append(c.medias, media)

	return nil
}

func (c *Client) Open() (err error) {
	// Hikvision ISAPI may not accept a new open request if the previous one was not closed (e.g.
	// using the test button on-camera or via curl command) but a close request can be sent even if
	// the audio is already closed. So, we send a close request first and then open it again. Seems
	// janky but it works.
	if err = c.Close(); err != nil {
		return err
	}

	link := c.url + "/ISAPI/System/TwoWayAudio/channels/" + c.channel
	req, err := http.NewRequest("PUT", link+"/open", nil)
	if err != nil {
		return err
	}

	res, err := xnet.Do(req)
	if err != nil {
		return
	}

	// The open command is a separate HTTP exchange, not the audio stream.
	_ = res.Body.Close()

	req, err = http.NewRequest("PUT", link+"/audioData", nil)
	if err != nil {
		return err
	}

	// Hikvision expects a zero-length HTTP request before raw audio is sent
	// over the same connection. Do not use a chunked HTTP request body.
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Length", "0")

	// Open handles the authentication challenge and returns the final
	// connection, including any bytes buffered beyond the response headers.
	// Use the connection directly instead of HTTP body framing.
	_, conn, err := xnet.Open(req)
	if err != nil {
		return err
	}
	// Keep this dedicated connection alive for the lifetime of the backchannel.
	defer conn.Close()

	// The sender in AddTrack writes raw audio to this connection.
	c.conn = conn

	// Keep Start blocked while the sender writes audio from another goroutine.
	// Preserve the existing behavior: a byte from the camera, EOF or another
	// read error ends the backchannel.
	b := make([]byte, 1)
	_, _ = conn.Read(b)

	return nil
}

func (c *Client) Close() (err error) {
	link := c.url + "/ISAPI/System/TwoWayAudio/channels/" + c.channel
	req, err := http.NewRequest("PUT", link+"/close", nil)
	if err != nil {
		return err
	}

	res, err := xnet.Do(req)
	if err != nil {
		return err
	}

	// Closing the HTTP response releases only this control connection.
	// The separate audio connection is closed by the streaming lifecycle.
	_ = res.Body.Close()

	return nil
}

//type XMLChannels struct {
//	Channels []Channel `xml:"TwoWayAudioChannel"`
//}

//type Channel struct {
//	ID      string `xml:"id"`
//	Enabled string `xml:"enabled"`
//	Codec   string `xml:"audioCompressionType"`
//}
