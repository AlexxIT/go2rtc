package image

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"io"
	"net"
	"net/http"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/xnet"
	"github.com/pion/rtp"
	webp "github.com/skrashevich/go-webp"
)

type Producer struct {
	core.Connection
	rd     *core.TimeoutReader
	req    *http.Request
	cancel context.CancelFunc
}

func Open(res *http.Response) (*Producer, error) {
	rd, err := openBody(res)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(res.Request.Context())

	return &Producer{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "image",
			Protocol:   "http",
			RemoteAddr: res.Request.URL.Host,
			Transport:  rd,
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
		rd:     rd,
		req:    res.Request.WithContext(ctx),
		cancel: cancel,
	}, nil
}

func (c *Producer) Start() error {
	defer c.cancel()

	rd := c.rd

	for {
		payload, err := io.ReadAll(rd)
		_ = rd.Close()
		if err != nil {
			return err
		}

		c.Recv += len(payload)

		if isWebP(payload) {
			if converted, err := webpToJPEG(payload); err == nil {
				payload = converted
			}
		}

		pkt := &rtp.Packet{
			Header:  rtp.Header{Timestamp: core.Now90000()},
			Payload: payload,
		}
		c.Receivers[0].WriteRTP(pkt)

		if c.req.Context().Err() != nil {
			return nil
		}

		res, err := xnet.Do(c.req)
		if err != nil {
			return err
		}

		if rd, err = openBody(res); err != nil {
			return err
		}
	}
}

func (c *Producer) Stop() error {
	c.cancel()

	err := c.Connection.Stop()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func openBody(res *http.Response) (*core.TimeoutReader, error) {
	if res.StatusCode != http.StatusOK {
		_ = res.Body.Close()
		return nil, errors.New(res.Status)
	}

	body := res.Body.(core.DeadlineReader)
	return core.NewTimeoutReader(body, core.ConnDeadline), nil
}

// isWebP returns true if data starts with RIFF....WEBP magic bytes.
func isWebP(data []byte) bool {
	return len(data) >= 12 &&
		data[0] == 'R' && data[1] == 'I' && data[2] == 'F' && data[3] == 'F' &&
		data[8] == 'W' && data[9] == 'E' && data[10] == 'B' && data[11] == 'P'
}

// webpToJPEG decodes WebP bytes and re-encodes as JPEG.
func webpToJPEG(data []byte) ([]byte, error) {
	img, err := webp.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err = jpeg.Encode(&buf, img, nil); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
