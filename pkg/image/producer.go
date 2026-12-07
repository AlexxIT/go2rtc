package image

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/xnet"
	"github.com/pion/rtp"
)

type Producer struct {
	core.Connection

	res    *http.Response
	req    *http.Request
	cancel context.CancelFunc
}

func Open(res *http.Response) (*Producer, error) {
	ctx, cancel := context.WithCancel(res.Request.Context())
	return &Producer{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "image",
			Protocol:   "http",
			RemoteAddr: res.Request.URL.Host,
			Medias: []*core.Media{
				{
					Kind:      core.KindVideo,
					Direction: core.DirectionRecvonly,
					Codecs: []*core.Codec{
						{
							Name:        core.CodecJPEG,
							ClockRate:   90000,
							PayloadType: core.PayloadTypeRAW,
						},
					},
				},
			},
		},
		res:    res,
		req:    res.Request.WithContext(ctx),
		cancel: cancel,
	}, nil
}

func (c *Producer) Start() error {
	defer c.cancel()

	// Reuse the initial response as the first frame.
	res := c.res
	for {
		if res.StatusCode != http.StatusOK {
			_ = res.Body.Close()
			return errors.New("wrong status: " + res.Status)
		}

		body, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil {
			return err
		}

		c.Recv += len(body)
		pkt := &rtp.Packet{
			Header:  rtp.Header{Timestamp: core.Now90000()},
			Payload: body,
		}
		c.Receivers[0].WriteRTP(pkt)

		if c.req.Context().Err() != nil {
			return nil
		}

		if res, err = xnet.Do(c.req); err != nil {
			return err
		}
	}
}

func (c *Producer) Stop() error {
	// Cancel subsequent requests and close the initial response, whose
	// request was sent before the producer's context was created.
	c.cancel()
	_ = c.res.Body.Close()
	return c.Connection.Stop()
}
