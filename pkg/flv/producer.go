package flv

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
	"github.com/AlexxIT/go2rtc/pkg/h265"
	"github.com/pion/rtp"
)

type Producer struct {
	core.Connection
	rd      io.Reader
	packets core.Probe

	video, audio *core.Receiver
}

func Open(rd io.Reader) (*Producer, error) {
	prod := &Producer{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "flv",
			Transport:  rd,
		},
		rd: rd,
	}
	if err := prod.probe(); err != nil {
		return nil, err
	}
	return prod, nil
}

const (
	Signature = "FLV"

	TagAudio = 8
	TagVideo = 9
	TagData  = 18

	CodecAAC = 10

	CodecH264 = 7
	CodecHEVC = 12
)

const (
	PacketTypeAVCHeader = iota
	PacketTypeAVCNALU
	PacketTypeAVCEnd
)

const (
	PacketTypeSequenceStart = iota
	PacketTypeCodedFrames
	PacketTypeSequenceEnd
	PacketTypeCodedFramesX
	PacketTypeMetadata
	PacketTypeMPEG2TSSequenceStart
)

func (c *Producer) GetTrack(media *core.Media, codec *core.Codec) (*core.Receiver, error) {
	receiver, _ := c.Connection.GetTrack(media, codec)
	if media.Kind == core.KindVideo {
		c.video = receiver
	} else {
		c.audio = receiver
	}
	return receiver, nil
}

func (c *Producer) Start() error {
	for {
		pkt := c.packets.Pop()
		if pkt == nil {
			var err error
			if pkt, err = c.readPacket(); err != nil {
				return err
			}
		}

		c.Recv += len(pkt.Payload)

		switch pkt.PayloadType {
		case TagAudio:
			if c.audio == nil || len(pkt.Payload) <= 2 || pkt.Payload[1] == 0 {
				continue
			}

			pkt.Timestamp = TimeToRTP(pkt.Timestamp, c.audio.Codec.ClockRate)
			pkt.Payload = pkt.Payload[2:]
			c.audio.WriteRTP(pkt)

		case TagVideo:
			if c.video == nil {
				continue
			}

			// Standard video tags include a composition time and enhanced tags a FourCC.
			headerSize := 5

			if len(pkt.Payload) < headerSize {
				continue
			}

			if isExHeader(pkt.Payload) {
				switch packetType := pkt.Payload[0] & 0b1111; packetType {
				case PacketTypeCodedFrames:
					// frame type 4b, packet type 4b, fourCC 32b, composition time 24b
					headerSize = 8
				case PacketTypeCodedFramesX:
					// frame type 4b, packet type 4b, fourCC 32b
					//headerSize = 5
				default:
					continue
				}
			} else {
				if pkt.Payload[1] != PacketTypeAVCNALU {
					continue
				}
				//headerSize = 5
			}

			if len(pkt.Payload) <= headerSize {
				continue
			}

			naluHeaderSize := 1
			if c.video.Codec.Name == core.CodecH265 {
				naluHeaderSize = 2
			}

			pkt.Payload = annexb.NormalizeAVCC(pkt.Payload[headerSize:], naluHeaderSize)
			if len(pkt.Payload) == 0 {
				continue
			}

			pkt.Timestamp = TimeToRTP(pkt.Timestamp, c.video.Codec.ClockRate)
			c.video.WriteRTP(pkt)
		}
	}
}

func (c *Producer) probe() error {
	if err := c.readHeader(); err != nil {
		return err
	}

	// Bound input even when readPacket skips empty tags.
	rd := c.rd
	c.rd = &io.LimitedReader{R: rd, N: core.ProbeSize}
	defer func() { c.rd = rd }()

	// Normal software sends:
	// 1. Video/audio flag in header
	// 2. MetaData as first tag (with video/audio codec info)
	// 3. Video/audio headers in 2nd and 3rd tag

	// Reolink camera sends:
	// 1. Empty video/audio flag
	// 2. MedaData without stereo key for AAC
	// 3. Audio header after Video keyframe tag

	// OpenIPC camera (on old firmwares) sends:
	// 1. Empty video/audio flag
	// 2. No MetaData packet
	// 3. Sends a video packet in more than 3 seconds
	waitVideo := true
	waitAudio := true
	timeout := time.Now().Add(core.ProbeTimeout)

	for (waitVideo || waitAudio) && time.Now().Before(timeout) {
		pkt, err := c.readPacket()
		if err != nil {
			return err
		}

		if err = c.packets.Add(pkt); err != nil {
			return err
		}

		//log.Printf("%d %0.20s", pkt.PayloadType, pkt.Payload)

		switch pkt.PayloadType {
		case TagAudio:
			if !waitAudio || len(pkt.Payload) < 2 {
				continue
			}

			codecID := pkt.Payload[0] >> 4 // SoundFormat
			_ = pkt.Payload[0] & 0b1100    // SoundRate
			_ = pkt.Payload[0] & 0b0010    // SoundSize
			_ = pkt.Payload[0] & 0b0001    // SoundType

			if codecID != CodecAAC {
				continue
			}

			if pkt.Payload[1] != 0 { // check if header
				continue
			}

			codec := aac.ConfigToCodec(pkt.Payload[2:])
			media := &core.Media{
				Kind:      core.KindAudio,
				Direction: core.DirectionRecvonly,
				Codecs:    []*core.Codec{codec},
			}
			c.Medias = append(c.Medias, media)
			waitAudio = false

		case TagVideo:
			if !waitVideo || len(pkt.Payload) < 5 {
				continue
			}

			var codec *core.Codec

			if isExHeader(pkt.Payload) {
				if string(pkt.Payload[1:5]) != "hvc1" {
					continue
				}

				if packetType := pkt.Payload[0] & 0b1111; packetType != PacketTypeSequenceStart {
					continue
				}

				codec = h265.ConfigToCodec(pkt.Payload[5:])
			} else {
				_ = pkt.Payload[0] >> 4 // FrameType

				if packetType := pkt.Payload[1]; packetType != PacketTypeAVCHeader { // check if header
					continue
				}

				switch codecID := pkt.Payload[0] & 0b1111; codecID {
				case CodecH264:
					codec = h264.ConfigToCodec(pkt.Payload[5:])
					// Some encoders send an empty AVC header before the real one.
					// Keep probing until SPS/PPS arrive. See https://github.com/AlexxIT/go2rtc/issues/2687
					if !strings.Contains(codec.FmtpLine, "sprop-parameter-sets") {
						continue
					}
				case CodecHEVC:
					codec = h265.ConfigToCodec(pkt.Payload[5:])
				default:
					continue
				}
			}

			media := &core.Media{
				Kind:      core.KindVideo,
				Direction: core.DirectionRecvonly,
				Codecs:    []*core.Codec{codec},
			}
			c.Medias = append(c.Medias, media)
			waitVideo = false

		case TagData:
			if !bytes.Contains(pkt.Payload, []byte("onMetaData")) {
				continue
			}
			// Dahua cameras doesn't send videocodecid
			if !bytes.Contains(pkt.Payload, []byte("videocodecid")) &&
				!bytes.Contains(pkt.Payload, []byte("width")) &&
				!bytes.Contains(pkt.Payload, []byte("framerate")) {
				waitVideo = false
			}
			if !bytes.Contains(pkt.Payload, []byte("audiocodecid")) {
				waitAudio = false
			}
		}
	}

	return nil
}

// maxHeaderSize is much larger than the only size from the FLV spec (9).
const maxHeaderSize = 1024

func (c *Producer) readHeader() error {
	b := make([]byte, 9)
	if _, err := io.ReadFull(c.rd, b); err != nil {
		return err
	}

	if string(b[:3]) != Signature {
		return errors.New("flv: wrong header")
	}

	_ = b[4] // flags (skip because unsupported by Reolink cameras)

	// header size, normally 9
	size := binary.BigEndian.Uint32(b[5:])
	if size < 9 || size > maxHeaderSize {
		return errors.New("flv: wrong header size")
	}

	_, err := io.CopyN(io.Discard, c.rd, int64(size-9))
	return err
}

func (c *Producer) readPacket() (*rtp.Packet, error) {
	// https://rtmp.veriskope.com/pdf/video_file_format_spec_v10.pdf
	b := make([]byte, 4+11)
	var size uint32
	// skip tags with zero data size, some RTMP servers send an empty audio
	// message before the codec headers, and probe and Start read the payload
	for size == 0 {
		if _, err := io.ReadFull(c.rd, b); err != nil {
			return nil, err
		}
		size = uint32(b[4+1])<<16 | uint32(b[4+2])<<8 | uint32(b[4+3])
	}

	b = b[4 : 4+11] // skip previous tag size

	pkt := &rtp.Packet{
		Header: rtp.Header{
			PayloadType: b[0],
			Timestamp:   uint32(b[4])<<16 | uint32(b[5])<<8 | uint32(b[6]) | uint32(b[7])<<24,
		},
		Payload: make([]byte, size),
	}

	if _, err := io.ReadFull(c.rd, pkt.Payload); err != nil {
		return nil, err
	}

	//log.Printf("[FLV] %d %.40x", pkt.PayloadType, pkt.Payload)

	return pkt, nil
}

// TimeToRTP convert time in milliseconds to RTP time
func TimeToRTP(timeMS, clockRate uint32) uint32 {
	// for clockRates 90000, 16000, 8000, etc. - we can use:
	//     return timeMS * (clockRate / 1000)
	// but for clockRates 44100, 22050, 11025 - we should use:
	return uint32(uint64(timeMS) * uint64(clockRate) / 1000)
}

func isExHeader(data []byte) bool {
	return data[0]&0b1000_0000 != 0
}
