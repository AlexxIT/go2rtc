package kasa

import (
	"bufio"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httputil"
	"strconv"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
	"github.com/AlexxIT/go2rtc/pkg/mpjpeg"
	"github.com/AlexxIT/go2rtc/pkg/xnet"
	"github.com/pion/rtp"
)

type Producer struct {
	core.Connection
	reader  *bufio.Reader
	packets core.Probe
}

func Dial(url string) (*Producer, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}

	req.URL.Scheme = "httpx"

	res, err := xnet.Do(req)
	if err != nil {
		return nil, err
	}

	// KC200
	//   HTTP/1.0 200 OK
	//   Content-Type: multipart/x-mixed-replace;boundary=data-boundary--
	// KD110, KC401, KC420WS:
	//   HTTP/1.0 200 OK
	//   Content-Type: multipart/x-mixed-replace;boundary=data-boundary--
	//   Transfer-Encoding: chunked
	// HTTP/1.0 + chunked = out of standard, so golang remove this header
	// and we need to check first two bytes
	body := res.Body.(core.DeadlineReader)
	limited := &io.LimitedReader{R: core.NewTimeoutReader(body, core.ConnDeadline), N: core.ProbeSize}
	rd := bufio.NewReader(limited)

	b, err := rd.Peek(2)
	if err != nil {
		_ = res.Body.Close()
		return nil, err
	}

	if string(b) != "--" {
		rd = bufio.NewReader(httputil.NewChunkedReader(rd))
	}

	prod := &Producer{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "kasa",
			Protocol:   "http",
			Transport:  res.Body,
		},
		reader: rd,
	}
	if err = prod.probe(); err != nil {
		_ = res.Body.Close()
		return nil, err
	}
	// Lift the probe limit without discarding buffered data.
	limited.N = math.MaxInt64
	return prod, nil
}

func (c *Producer) Start() error {
	if len(c.Receivers) == 0 {
		return errors.New("multipart: no receivers")
	}

	var video, audio *core.Receiver

	for _, receiver := range c.Receivers {
		switch receiver.Codec.Name {
		case core.CodecH264:
			video = receiver
		case core.CodecPCMU:
			audio = receiver
		}
	}

	for {
		pkt := c.packets.Pop()
		if pkt == nil {
			var err error
			if pkt, _, err = c.readPacket(); err != nil {
				return err
			}
		}

		c.Recv += len(pkt.Payload)

		switch pkt.PayloadType {
		case TagVideo:
			if video != nil {
				pkt.PayloadType = 0
				pkt.Payload = annexb.EncodeToAVCC(pkt.Payload)
				video.WriteRTP(pkt)
			}

		case TagAudio:
			if audio != nil {
				pkt.PayloadType = 0
				pkt.Version = 2
				pkt.Marker = true
				audio.WriteRTP(pkt)
			}
		}
	}
}

const (
	MimeVideo = "video/x-h264"
	MimeG711U = "audio/g711u"
)

const (
	TagVideo = 1
	TagAudio = 2
)

func (c *Producer) probe() error {
	waitVideo, waitAudio := true, true
	timeout := time.Now().Add(core.ProbeTimeout)

	for (waitVideo || waitAudio) && time.Now().Before(timeout) {
		pkt, ct, err := c.readPacket()
		if err != nil {
			return err
		}

		if err = c.packets.Add(pkt); err != nil {
			return err
		}

		var media *core.Media

		switch pkt.PayloadType {
		case TagVideo:
			if !waitVideo {
				continue
			}
			waitVideo = false

			body := annexb.EncodeToAVCC(pkt.Payload)
			codec := h264.AVCCToCodec(body)
			media = &core.Media{
				Kind:      core.KindVideo,
				Direction: core.DirectionRecvonly,
				Codecs:    []*core.Codec{codec},
			}

		case TagAudio:
			if !waitAudio {
				continue
			}
			waitAudio = false

			media = &core.Media{
				Kind:      core.KindAudio,
				Direction: core.DirectionRecvonly,
				Codecs: []*core.Codec{
					{
						Name:      core.CodecPCMU,
						ClockRate: 8000,
					},
				},
			}

		default:
			return errors.New("kasa: unsupported type: " + ct)
		}

		c.Medias = append(c.Medias, media)
	}

	return nil
}

func (c *Producer) readPacket() (*rtp.Packet, string, error) {
	header, body, err := mpjpeg.Next(c.reader)
	if err != nil {
		return nil, "", err
	}

	pkt := &rtp.Packet{Payload: body}

	ct := header.Get("Content-Type")
	switch ct {
	case MimeVideo:
		pkt.PayloadType = TagVideo
		pkt.Timestamp = uint32(GetTimestamp(header) * 90000)

	case MimeG711U:
		pkt.PayloadType = TagAudio
		pkt.Timestamp = uint32(GetTimestamp(header) * 8000)
	}

	return pkt, ct, nil
}

// GetTimestamp - return timestamp in seconds
func GetTimestamp(header http.Header) float64 {
	if s := header.Get("X-Timestamp"); s != "" {
		if f, _ := strconv.ParseFloat(s, 64); f != 0 {
			return f
		}
	}

	return float64(time.Now().UnixNano()) / float64(time.Second)
}
