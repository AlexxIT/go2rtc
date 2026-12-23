package wyze

import (
	"encoding/binary"
	"fmt"
	"net/url"
	"os"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
	"github.com/AlexxIT/go2rtc/pkg/h265"
	"github.com/AlexxIT/go2rtc/pkg/tutk"
	"github.com/pion/rtp"
)

type Producer struct {
	core.Connection
	client *Client
	model  string
}

func NewProducer(rawURL string) (*Producer, error) {
	client, err := Dial(rawURL)
	if err != nil {
		return nil, err
	}

	u, _ := url.Parse(rawURL)
	query := u.Query()

	// 0 = HD (default), 1 = SD/360P, 2 = 720P, 3 = 2K, 4 = Floodlight
	var quality byte
	switch s := query.Get("subtype"); s {
	case "", "hd":
		quality = 0
	case "sd":
		quality = FrameSize360P
	default:
		quality = core.ParseByte(s)
	}

	medias, err := probe(client, quality)
	if err != nil {
		_ = client.Close()
		return nil, err
	}

	prod := &Producer{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "wyze",
			Protocol:   client.Protocol(),
			RemoteAddr: client.RemoteAddr().String(),
			Source:     rawURL,
			Medias:     medias,
			Transport:  client,
		},
		client: client,
		model:  query.Get("model"),
	}

	return prod, nil
}

// DialControl dials the camera for commands only. It does not probe or
// add media, so it also works on a camera whose TUTK video does not.
func DialControl(rawURL string) (*Producer, error) {
	client, err := Dial(rawURL)
	if err != nil {
		return nil, err
	}
	u, _ := url.Parse(rawURL)
	return &Producer{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "wyze",
			Protocol:   client.Protocol(),
			RemoteAddr: client.RemoteAddr().String(),
			Source:     rawURL,
			Transport:  client,
		},
		client: client,
		model:  u.Query().Get("model"),
	}, nil
}

type frameDropser interface{ FrameDrops() uint64 }

func (p *Producer) Start() error {
	ds, _ := p.client.conn.(frameDropser)
	var frames uint64

	for {
		_ = p.client.SetDeadline(time.Now().Add(core.ConnDeadline))
		pkt, err := p.client.ReadPacket()
		if err != nil {
			return err
		}

		if p.client.verbose && ds != nil {
			if frames++; frames%300 == 0 {
				fmt.Fprintf(os.Stderr, "[Wyze] frames=%d drops=%d\n", frames, ds.FrameDrops())
			}
		}
		if pkt == nil {
			continue
		}

		var name string
		var pkt2 *core.Packet

		switch codecID := pkt.Codec; codecID {
		case tutk.CodecH264:
			name = core.CodecH264
			pkt2 = &core.Packet{
				Header:  rtp.Header{SequenceNumber: uint16(pkt.FrameNo), Timestamp: pkt.Timestamp},
				Payload: annexb.EncodeToAVCC(pkt.Payload),
			}

		case tutk.CodecH265:
			name = core.CodecH265
			pkt2 = &core.Packet{
				Header:  rtp.Header{SequenceNumber: uint16(pkt.FrameNo), Timestamp: pkt.Timestamp},
				Payload: annexb.EncodeToAVCC(pkt.Payload),
			}

		case tutk.CodecPCMU:
			name = core.CodecPCMU
			pkt2 = &core.Packet{
				Header:  rtp.Header{Version: 2, Marker: true, SequenceNumber: uint16(pkt.FrameNo), Timestamp: pkt.Timestamp},
				Payload: pkt.Payload,
			}

		case tutk.CodecPCMA:
			name = core.CodecPCMA
			pkt2 = &core.Packet{
				Header:  rtp.Header{Version: 2, Marker: true, SequenceNumber: uint16(pkt.FrameNo), Timestamp: pkt.Timestamp},
				Payload: pkt.Payload,
			}

		case tutk.CodecAACADTS, tutk.CodecAACAlt, tutk.CodecAACRaw, tutk.CodecAACLATM:
			name = core.CodecAAC
			payload := pkt.Payload
			if aac.IsADTS(payload) {
				payload = payload[aac.ADTSHeaderLen(payload):]
			}
			pkt2 = &core.Packet{
				Header:  rtp.Header{Version: aac.RTPPacketVersionAAC, Marker: true, SequenceNumber: uint16(pkt.FrameNo), Timestamp: pkt.Timestamp},
				Payload: payload,
			}

		case tutk.CodecOpus:
			name = core.CodecOpus
			pkt2 = &core.Packet{
				Header:  rtp.Header{Version: 2, Marker: true, SequenceNumber: uint16(pkt.FrameNo), Timestamp: pkt.Timestamp},
				Payload: pkt.Payload,
			}

		case tutk.CodecPCML:
			name = core.CodecPCML
			pkt2 = &core.Packet{
				Header:  rtp.Header{Version: 2, Marker: true, SequenceNumber: uint16(pkt.FrameNo), Timestamp: pkt.Timestamp},
				Payload: pkt.Payload,
			}

		case tutk.CodecMP3:
			name = core.CodecMP3
			pkt2 = &core.Packet{
				Header:  rtp.Header{Version: 2, Marker: true, SequenceNumber: uint16(pkt.FrameNo), Timestamp: pkt.Timestamp},
				Payload: pkt.Payload,
			}

		case tutk.CodecMJPEG:
			name = core.CodecJPEG
			pkt2 = &core.Packet{
				Header:  rtp.Header{SequenceNumber: uint16(pkt.FrameNo), Timestamp: pkt.Timestamp},
				Payload: pkt.Payload,
			}

		default:
			continue
		}

		for _, recv := range p.Receivers {
			if recv.Codec.Name == name {
				recv.WriteRTP(pkt2)
				break
			}
		}
	}
}

// Frames already on their way when SetResolution is sent still have the old (SD) frame size.
// Their SPS is skipped for this long, so the advertised codec (RTSP sprop-parameter-sets, MP4
// avcC) is the one the stream actually uses. Hardware decoders configured with the SD SPS
// decode nothing (Safari, Android MediaCodec).
const staleSPSTimeout = 3 * time.Second

// audioWaitTimeout is how long probe waits for audio after it finds video.
// Some cameras advertise audio and never send it (WYZEC1 fw 3.9.4.35).
const audioWaitTimeout = 2 * time.Second

func probe(client *Client, quality byte) ([]*core.Media, error) {
	client.SetResolution(quality)
	deadline := time.Now().Add(core.ProbeTimeout)
	client.SetDeadline(deadline)
	audioWait := false

	skipSDUntil := time.Now().Add(staleSPSTimeout)
	if quality == FrameSize360P {
		skipSDUntil = time.Time{}
	}

	var vcodec, acodec *core.Codec
	var tutkAudioCodec byte
	var unsupportedAudio bool

	for {
		if client.verbose {
			fmt.Fprintln(os.Stderr, "[Wyze] Probing for codecs...")
		}

		pkt, err := client.ReadPacket()
		if err != nil {
			// Audio was advertised but none arrived before the deadline: don't
			// sink the whole stream, fall back to video-only.
			if vcodec != nil {
				if client.verbose {
					fmt.Fprintln(os.Stderr, "[Wyze] probe: no audio before deadline, continuing video-only")
				}
				break
			}
			return nil, fmt.Errorf("wyze: probe: %w", err)
		}
		if pkt == nil || len(pkt.Payload) < 5 {
			continue
		}

		switch pkt.Codec {
		case tutk.CodecH264:
			if vcodec == nil {
				buf := annexb.EncodeToAVCC(pkt.Payload)
				if len(buf) >= 5 && h264.NALUType(buf) == h264.NALUTypeSPS {
					if sps := firstNALU(buf); time.Now().Before(skipSDUntil) && isSD(h264.DecodeSPS(sps)) {
						if client.verbose {
							fmt.Fprintln(os.Stderr, "[Wyze] Skipping SPS from before the resolution change")
						}
						continue
					}
					vcodec = h264.AVCCToCodec(buf)
				}
			}
		case tutk.CodecH265:
			if vcodec == nil {
				buf := annexb.EncodeToAVCC(pkt.Payload)
				if len(buf) >= 5 && h265.NALUType(buf) == h265.NALUTypeVPS {
					vcodec = h265.AVCCToCodec(buf)
				}
			}
		case tutk.CodecPCMU:
			if acodec == nil {
				acodec = &core.Codec{Name: core.CodecPCMU, ClockRate: pkt.SampleRate, Channels: pkt.Channels}
				tutkAudioCodec = pkt.Codec
			}
		case tutk.CodecPCMA:
			if acodec == nil {
				acodec = &core.Codec{Name: core.CodecPCMA, ClockRate: pkt.SampleRate, Channels: pkt.Channels}
				tutkAudioCodec = pkt.Codec
			}
		case tutk.CodecAACAlt, tutk.CodecAACADTS, tutk.CodecAACRaw, tutk.CodecAACLATM:
			if acodec == nil {
				config := aac.EncodeConfig(aac.TypeAACLC, pkt.SampleRate, pkt.Channels, false)
				acodec = aac.ConfigToCodec(config)
				tutkAudioCodec = pkt.Codec
			}
		case tutk.CodecOpus:
			if acodec == nil {
				acodec = &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}
				tutkAudioCodec = pkt.Codec
			}
		case tutk.CodecPCML:
			if acodec == nil {
				acodec = &core.Codec{Name: core.CodecPCML, ClockRate: pkt.SampleRate, Channels: pkt.Channels}
				tutkAudioCodec = pkt.Codec
			}
		case tutk.CodecMP3:
			if acodec == nil {
				acodec = &core.Codec{Name: core.CodecMP3, ClockRate: pkt.SampleRate, Channels: pkt.Channels}
				tutkAudioCodec = pkt.Codec
			}
		case tutk.CodecMJPEG:
			if vcodec == nil {
				vcodec = &core.Codec{Name: core.CodecJPEG, ClockRate: 90000, PayloadType: core.PayloadTypeRAW}
			}
		default:
			if tutk.IsAudioCodec(pkt.Codec) && acodec == nil {
				unsupportedAudio = true // e.g. G.726 on Wyze Cam Outdoor: continue with video only
			}
		}

		if vcodec != nil && (acodec != nil || unsupportedAudio || !client.SupportsAudio()) {
			break
		}
		if vcodec != nil && !audioWait {
			audioWait = true
			if d := time.Now().Add(audioWaitTimeout); d.Before(deadline) {
				client.SetDeadline(d)
			}
		}
	}

	_ = client.SetDeadline(time.Time{})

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

		if client.SupportsIntercom() {
			bc := acodec.Clone()
			bc.ClockRate = backchannelRate(tutkAudioCodec, acodec.ClockRate)
			client.SetBackchannelCodec(tutkAudioCodec, bc.ClockRate, uint8(bc.Channels))
			medias = append(medias, &core.Media{
				Kind:      core.KindAudio,
				Direction: core.DirectionSendonly,
				Codecs:    []*core.Codec{bc},
			})
		}
	}

	if client.verbose {
		audio := "none"
		if acodec != nil {
			audio = acodec.Name
		}
		fmt.Fprintf(os.Stderr, "[Wyze] Probed codecs: video=%s audio=%s\n", vcodec.Name, audio)
		if acodec != nil && client.SupportsIntercom() {
			fmt.Fprintf(os.Stderr, "[Wyze] Intercom supported, audio send codec=%s\n", acodec.Name)
		}
	}

	return medias, nil
}

// backchannelRate is the sample rate the camera's speaker actually plays.
// Wyze cameras that capture 8 kHz PCM play the speaker channel at 16 kHz
// regardless of the rate flag in the frame header: 8 kHz audio plays back
// at 2x speed ("chipmunk"). Verified on HL_PAN3 fw 4.50.17.25. Send 16 kHz
// PCM in that case; every other codec/rate is passed through unchanged.
func backchannelRate(codec byte, captureRate uint32) uint32 {
	if codec == tutk.CodecPCML && captureRate == 8000 {
		return 16000
	}
	return captureRate
}

func firstNALU(avcc []byte) []byte {
	if len(avcc) < 4 {
		return nil
	}
	size := int(binary.BigEndian.Uint32(avcc))
	if size > len(avcc)-4 {
		return nil
	}
	return avcc[4 : 4+size]
}

func isSD(sps *h264.SPS) bool {
	if sps == nil {
		return false
	}
	// 360p, or 640x480 on WYZEDB3.
	_, height := sps.Size()
	return height <= 480
}
