package aac

import (
	"bufio"
	"errors"
	"io"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

type Producer struct {
	core.Connection
	rd *bufio.Reader
}

func Open(r io.Reader) (*Producer, error) {
	rd := core.NewBufferedReader(r)

	b, err := rd.Peek(ADTSHeaderSize)
	if err != nil {
		return nil, err
	}

	codec := ADTSToCodec(b)
	if codec == nil {
		return nil, errors.New("adts: wrong header")
	}
	codec.PayloadType = core.PayloadTypeRAW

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
			FormatName: "adts",
			Medias:     medias,
			Transport:  r,
		},
		rd: rd,
	}, nil
}

func (c *Producer) Start() error {
	clockRate := c.Medias[0].Codecs[0].ClockRate
	if clockRate == 0 {
		clockRate = 90000
	}
	for {
		// read ADTS header
		adts := make([]byte, ADTSHeaderSize)
		if _, err := io.ReadFull(c.rd, adts); err != nil {
			return err
		}

		auSize := ReadADTSSize(adts) - ADTSHeaderSize

		if HasCRC(adts) {
			// skip CRC after header
			if _, err := c.rd.Discard(2); err != nil {
				return err
			}
			auSize -= 2
		}

		// read AAC payload after header
		payload := make([]byte, auSize)
		if _, err := io.ReadFull(c.rd, payload); err != nil {
			return err
		}

		c.Recv += int(auSize)

		if len(c.Receivers) == 0 {
			continue
		}

		pkt := &rtp.Packet{
			Header:  rtp.Header{Timestamp: uint32(uint64(time.Now().UnixNano()) * uint64(clockRate) / uint64(time.Second))},
			Payload: payload,
		}
		c.Receivers[0].WriteRTP(pkt)
	}
}
