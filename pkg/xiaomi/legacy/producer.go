package legacy

import (
	"net/url"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
	"github.com/AlexxIT/go2rtc/pkg/h265"
	"github.com/AlexxIT/go2rtc/pkg/tutk"
	"github.com/pion/rtp"
)

func Dial(rawURL string) (*Producer, error) {
	client, err := NewClient(rawURL)
	if err != nil {
		return nil, err
	}

	u, _ := url.Parse(rawURL)
	query := u.Query()

	err = client.StartMedia(query.Get("subtype"), "")
	if err != nil {
		_ = client.Close()
		return nil, err
	}

	medias, err := probe(client)
	if err != nil {
		_ = client.Close()
		return nil, err
	}

	c := &Producer{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "xiaomi/legacy",
			Protocol:   "tutk+udp",
			RemoteAddr: client.RemoteAddr().String(),
			UserAgent:  client.Version(),
			Medias:     medias,
			Transport:  client,
		},
		client: client,
	}
	return c, nil
}

type Producer struct {
	core.Connection
	client *Client
}

const codecXiaobaiPCMA = 1 // chuangmi.camera.xiaobai

// packetReader is the part of Client that probe needs (so it can be tested).
type packetReader interface {
	SetDeadline(t time.Time) error
	ReadPacket() (hdr, payload []byte, err error)
}

// probeAudioWait bounds how long we wait for audio after finding video.
// Some cameras have no audio, while others start sending it a little later.
const probeAudioWait = 2 * time.Second

func probe(client packetReader) ([]*core.Media, error) {
	_ = client.SetDeadline(time.Now().Add(15 * time.Second))

	var vcodec, acodec *core.Codec
	var audioDeadlineSet bool

	for {
		// 0   5000      codec
		// 2   0000      codec params
		// 4   01        active clients
		// 5   34        unknown const
		// 6   0600      unknown seq(s)
		// 8   80026801  unknown fixed
		// 12  ed8d5c69  time in sec
		// 16  4c03      time in 1/1000
		// 18  0000
		hdr, payload, err := client.ReadPacket()
		if err != nil {
			// Video is enough to start a video-only stream. This also lets
			// cameras without audio finish probing at the shorter deadline.
			if vcodec != nil {
				break
			}
			return nil, err
		}

		switch codec := hdr[0]; codec {
		case tutk.CodecH264, tutk.CodecH265:
			if vcodec == nil {
				vcodec = videoCodec(codec, payload)
			}
		case tutk.CodecPCMA:
			if acodec == nil {
				acodec = &core.Codec{Name: core.CodecPCMA, ClockRate: tutkClockRate(hdr)}
			}
		case codecXiaobaiPCMA:
			if acodec == nil {
				acodec = &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}
			}
		case tutk.CodecPCML:
			if acodec == nil {
				acodec = &core.Codec{Name: core.CodecPCML, ClockRate: tutkClockRate(hdr)}
			}
		case tutk.CodecAACLATM:
			if acodec == nil {
				acodec = aac.ADTSToCodec(payload)
				if acodec != nil {
					acodec.PayloadType = core.PayloadTypeRAW
				}
			}
		}

		if vcodec != nil && acodec != nil {
			break
		}

		// Give audio a bounded grace period after discovering video. Reset the
		// socket deadline once so packet rate does not affect the probe window.
		if vcodec != nil && acodec == nil && !audioDeadlineSet {
			_ = client.SetDeadline(time.Now().Add(probeAudioWait))
			audioDeadlineSet = true
		}
	}

	medias := []*core.Media{
		{
			Kind:      core.KindVideo,
			Direction: core.DirectionRecvonly,
			Codecs:    []*core.Codec{vcodec},
		},
	}
	if acodec != nil {
		medias = append(medias, &core.Media{
			Kind:      core.KindAudio,
			Direction: core.DirectionRecvonly,
			Codecs:    []*core.Codec{acodec},
		})
	}
	return medias, nil
}

// videoCodec returns the codec if the frame starts with SPS (H264) or VPS (H265).
// A frame that is not valid Annex B (some cameras send those at the start of a
// session) gives an empty AVCC, so it is skipped instead of read out of range.
func videoCodec(codec byte, payload []byte) *core.Codec {
	avcc := annexb.EncodeToAVCC(payload)
	if len(avcc) < 5 {
		return nil
	}
	if codec == tutk.CodecH264 {
		if h264.NALUType(avcc) == h264.NALUTypeSPS {
			return h264.AVCCToCodec(avcc)
		}
	} else if h265.NALUType(avcc) == h265.NALUTypeVPS {
		return h265.AVCCToCodec(avcc)
	}
	return nil
}

func tutkClockRate(hdr []byte) uint32 {
	if len(hdr) > 2 {
		if sr := tutk.GetSampleRate(hdr[2]); sr != 0 {
			return sr
		}
	}
	return 8000
}

func (c *Producer) Protocol() string {
	return "tutk+udp"
}

func (c *Producer) Start() error {
	var audioTS uint32
	var videoSeq, audioSeq uint16

	for {
		_ = c.client.SetDeadline(time.Now().Add(5 * time.Second))
		hdr, payload, err := c.client.ReadPacket()
		if err != nil {
			return err
		}

		n := len(payload)
		c.Recv += n

		// TODO: rewrite this
		var name string
		var pkt *core.Packet

		switch codec := hdr[0]; codec {
		case tutk.CodecH264, tutk.CodecH265:
			avcc := annexb.EncodeToAVCC(payload)
			if len(avcc) == 0 {
				continue // not valid Annex B, skip the frame
			}

			pkt = &core.Packet{
				Header: rtp.Header{
					SequenceNumber: videoSeq,
					Timestamp:      core.Now90000(),
				},
				Payload: avcc,
			}
			videoSeq++

			if codec == tutk.CodecH264 {
				name = core.CodecH264
			} else {
				name = core.CodecH265
			}

		case tutk.CodecPCMA, tutk.CodecPCML, codecXiaobaiPCMA:
			pkt = &core.Packet{
				Header: rtp.Header{
					Version:        2,
					Marker:         true,
					SequenceNumber: audioSeq,
					Timestamp:      audioTS,
				},
				Payload: payload,
			}
			audioSeq++

			switch codec {
			case tutk.CodecPCMA, codecXiaobaiPCMA:
				name = core.CodecPCMA
				audioTS += uint32(n)
			case tutk.CodecPCML:
				name = core.CodecPCML
				audioTS += uint32(n / 2) // because 16bit
			}

		case tutk.CodecAACLATM:
			pkt = &core.Packet{
				Header: rtp.Header{
					SequenceNumber: audioSeq,
					Timestamp:      audioTS,
				},
				Payload: payload,
			}
			audioSeq++

			name = core.CodecAAC
			audioTS += 1024
		}

		for _, recv := range c.Receivers {
			if recv.Codec.Name == name {
				recv.WriteRTP(pkt)
				break
			}
		}
	}
}

func (c *Producer) Stop() error {
	_ = c.client.StopMedia()
	return c.Connection.Stop()
}
