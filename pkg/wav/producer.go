package wav

import (
	"bufio"
	"errors"
	"io"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/pion/rtp"
)

const FourCC = "RIFF"

func Open(r io.Reader) (*Producer, error) {
	// https://en.wikipedia.org/wiki/WAV
	// https://www.mmsp.ece.mcgill.ca/Documents/AudioFormats/WAVE/WAVE.html
	rd := core.NewBufferedReaderSize(r, core.BufferSize)

	codec, err := ReadHeader(rd)
	if err != nil {
		return nil, err
	}

	if codec.Name == "" {
		return nil, errors.New("waw: unsupported codec")
	}

	medias := []*core.Media{
		{
			Kind:      core.KindAudio,
			Direction: core.DirectionRecvonly,
			Codecs:    []*core.Codec{codec},
		},
	}
	return &Producer{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "wav",
			Medias:     medias,
			Transport:  r,
		},
		rd: rd,
	}, nil
}

type Producer struct {
	core.Connection
	rd *bufio.Reader
}

func (c *Producer) Start() error {
	var seq uint16
	var ts uint32

	// Up to 20 ms of whole sample frames, but no more than 320 bytes,
	// so a live pipe never waits longer for a packet than before.
	codec := c.Medias[0].Codecs[0]
	step := pcm.BytesPerFrame(codec)
	size := max(1, min(int(codec.ClockRate)/50, 320/step)) * step

	for {
		payload := make([]byte, size)
		n, err := io.ReadFull(c.rd, payload)
		if err != nil {
			// keep a short final read when it holds whole frames,
			// the next read returns io.EOF
			if err != io.ErrUnexpectedEOF || n%step != 0 {
				return err
			}
			payload = payload[:n]
		}

		c.Recv += n

		if len(c.Receivers) == 0 {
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
		ts += uint32(n / step)
	}
}
