package alsa

import (
	"fmt"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/alsa/device"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
)

type Capture struct {
	core.Connection
	dev    *device.Device
	closed core.Waiter
}

func newCapture(dev *device.Device) (*Capture, error) {
	medias := []*core.Media{
		{
			Kind:      core.KindAudio,
			Direction: core.DirectionRecvonly,
			Codecs: []*core.Codec{
				{Name: core.CodecPCML, ClockRate: 16000},
			},
		},
	}
	return &Capture{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "alsa",
			Medias:     medias,
			Transport:  dev,
		},
		dev: dev,
	}, nil
}

func (c *Capture) Start() error {
	dst := c.Medias[0].Codecs[0]
	src := &core.Codec{
		Name:      dst.Name,
		ClockRate: c.dev.GetRateNear(dst.ClockRate),
		Channels:  c.dev.GetChannelsNear(dst.Channels),
	}

	convert := transcodeFunc(dst, src)
	if convert == nil {
		return fmt.Errorf("alsa: can't convert %s to %s", src, dst)
	}

	if err := c.dev.SetHWParams(device.SNDRV_PCM_FORMAT_S16_LE, src.ClockRate, src.Channels); err != nil {
		return err
	}

	frameBytes := pcm.BytesPerFrame(dst)

	var seq uint16
	var ts uint32

	// readBufferSize for 20ms interval
	readBufferSize := pcm.BytesPerDuration(src, 20*time.Millisecond)
	b := make([]byte, readBufferSize)
	for {
		n, err := c.dev.Read(b)
		if err != nil {
			return err
		}

		c.Recv += n

		if len(c.Receivers) == 0 {
			continue
		}

		payload := convert(b[:n])
		if len(payload) == 0 {
			continue
		}

		pkt := &rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				Marker:         true,
				SequenceNumber: seq,
				Timestamp:      ts,
			},
			Payload: payload,
		}
		c.Receivers[0].WriteRTP(pkt)

		seq++
		ts += uint32(len(payload) / frameBytes)
	}
}

func transcodeFunc(dst, src *core.Codec) func([]byte) []byte {
	if dst.ClockRate == src.ClockRate && dst.Channels == src.Channels {
		return func(b []byte) []byte {
			return b
		}
	}
	return transcode.Bytes(dst, src)
}
