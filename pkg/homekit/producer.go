package homekit

import (
	"errors"
	"fmt"
	"math/rand"
	"net"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/hap"
	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
	"github.com/AlexxIT/go2rtc/pkg/srtp"
	"github.com/pion/rtp"
)

// Deprecated: rename to Producer
type Client struct {
	core.Connection

	hap  *hap.Client
	srtp *srtp.Server

	videoConfig camera.SupportedVideoStreamConfiguration
	audioConfig camera.SupportedAudioStreamConfiguration

	mu       sync.Mutex
	done     chan struct{}
	stream   *camera.Stream
	sessions [2]*srtp.Session

	MaxWidth  int `json:"-"`
	MaxHeight int `json:"-"`
	Bitrate   int `json:"-"` // in bits/s
	// SessionStore is shared by producers that use the same config file.
	SessionStore camera.SessionStore `json:"-"`
}

func Dial(rawURL string, server *srtp.Server) (*Client, error) {
	conn, err := hap.Dial(rawURL)
	if err != nil {
		return nil, err
	}

	client := &Client{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "homekit",
			Protocol:   "udp",
			RemoteAddr: conn.Conn.RemoteAddr().String(),
			Source:     rawURL,
			Transport:  conn,
		},
		hap:  conn,
		srtp: server,
	}

	return client, nil
}

func (c *Client) Conn() net.Conn {
	return c.hap.Conn
}

func (c *Client) GetMedias() []*core.Media {
	if c.Medias != nil {
		return c.Medias
	}

	acc, err := c.hap.GetFirstAccessory()
	if err != nil {
		return nil
	}

	// Some cameras (ex. Logitech Circle 2) expose several RTP stream
	// services and the first one is a stub: streaming status "unavailable"
	// and a video config carrying no VideoAttrs. acc.GetCharacter() scans
	// the whole accessory and returns that one. Pick the richest service
	// that actually parses, like GetFreeStream() does on the stream side.
	found := false
	for _, srv := range acc.Services {
		charVideo := srv.GetCharacter(camera.TypeSupportedVideoStreamConfiguration)
		charAudio := srv.GetCharacter(camera.TypeSupportedAudioStreamConfiguration)
		if charVideo == nil || charAudio == nil {
			continue
		}

		var videoConfig camera.SupportedVideoStreamConfiguration
		if charVideo.ReadTLV8(&videoConfig) != nil || len(videoConfig.Codecs) == 0 ||
			len(videoConfig.Codecs[0].CodecParams) == 0 {
			continue
		}

		var audioConfig camera.SupportedAudioStreamConfiguration
		if charAudio.ReadTLV8(&audioConfig) != nil || len(audioConfig.Codecs) == 0 ||
			len(audioConfig.Codecs[0].CodecParams) == 0 {
			continue
		}

		if !found || len(videoConfig.Codecs[0].VideoAttrs) > len(c.videoConfig.Codecs[0].VideoAttrs) {
			c.videoConfig = videoConfig
			c.audioConfig = audioConfig
			found = true
		}
	}
	if !found {
		return nil
	}

	c.SDP = fmt.Sprintf("%+v\n%+v", c.videoConfig, c.audioConfig)

	c.Medias = []*core.Media{
		videoToMedia(c.videoConfig.Codecs),
		audioToMedia(c.audioConfig.Codecs),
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
	}

	return c.Medias
}

func (c *Client) Start() error {
	c.mu.Lock()
	if c.done != nil {
		c.mu.Unlock()
		select {
		case <-c.done:
			return net.ErrClosed
		default:
			return errors.New("homekit: producer already started")
		}
	}
	if len(c.Receivers) == 0 {
		c.mu.Unlock()
		return errors.New("producer without tracks")
	}
	c.done = make(chan struct{})
	c.mu.Unlock()

	if c.Receivers[0].Codec.Name == core.CodecJPEG {
		return c.startMJPEG()
	}

	return c.startRTP()
}

func (c *Client) startRTP() error {
	videoTrack := c.trackByKind(core.KindVideo)
	audioTrack := c.trackByKind(core.KindAudio)
	videoCodec := trackToVideo(videoTrack, &c.videoConfig.Codecs[0], c.MaxWidth, c.MaxHeight)
	audioCodec := trackToAudio(audioTrack, &c.audioConfig.Codecs[0])
	video := &srtp.Session{Local: c.srtpEndpoint()}
	audio := &srtp.Session{Local: c.srtpEndpoint()}

	_ = c.hap.Conn.SetDeadline(time.Now().Add(hap.ConnDeadline))
	stream, err := camera.NewStreamWithState(c.hap, videoCodec, audioCodec, video, audio, c.Bitrate, c.SessionStore)
	_ = c.hap.Conn.SetDeadline(time.Time{})
	if err != nil {
		return err
	}

	deadline := time.NewTimer(core.ConnDeadline)
	defer deadline.Stop()
	if videoTrack != nil {
		video.OnReadRTP = func(packet *rtp.Packet) {
			deadline.Reset(core.ConnDeadline)
			videoTrack.WriteRTP(packet)
			c.Recv += len(packet.Payload)
		}
	}
	if audioTrack != nil {
		audio.OnReadRTP = timekeeper(func(packet *rtp.Packet) {
			if videoTrack == nil {
				deadline.Reset(core.ConnDeadline)
			}
			audioTrack.WriteRTP(packet)
			c.Recv += len(packet.Payload)
		})
	}

	c.mu.Lock()
	select {
	case <-c.done:
		c.mu.Unlock()
		_ = stream.Close()
		return net.ErrClosed
	default:
	}

	// Install the callbacks before making the sessions visible to SRTP.
	c.stream = stream
	c.sessions = [2]*srtp.Session{video, audio}
	c.srtp.AddSession(video)
	c.srtp.AddSession(audio)
	c.mu.Unlock()

	select {
	case <-c.done:
	case <-deadline.C:
	}
	return nil
}

func (c *Client) Stop() error {
	c.mu.Lock()
	if c.done == nil {
		c.done = make(chan struct{})
	}
	select {
	case <-c.done:
		c.mu.Unlock()
		return nil
	default:
		close(c.done)
	}
	stream, sessions := c.stream, c.sessions
	c.mu.Unlock()

	// An unfinished HAP setup or an MJPEG request is interrupted if the
	// transport closes. An established stream gets a chance to end first.
	if stream == nil {
		return c.Connection.Stop()
	}
	for _, session := range sessions {
		c.srtp.DelSession(session)
	}
	return errors.Join(stream.Close(), c.Connection.Stop())
}

func (c *Client) trackByKind(kind string) *core.Receiver {
	for _, receiver := range c.Receivers {
		if receiver.Codec.Kind() == kind {
			return receiver
		}
	}
	return nil
}

func (c *Client) startMJPEG() error {
	receiver := c.Receivers[0]

	for {
		select {
		case <-c.done:
			return nil
		default:
		}
		b, err := c.hap.GetImage(1920, 1080)
		if err != nil {
			select {
			case <-c.done:
				return nil
			default:
				return err
			}
		}

		c.Recv += len(b)

		packet := &rtp.Packet{
			Header:  rtp.Header{Timestamp: core.Now90000()},
			Payload: b,
		}
		receiver.WriteRTP(packet)
	}
}

func (c *Client) srtpEndpoint() *srtp.Endpoint {
	return &srtp.Endpoint{
		Addr:       c.hap.LocalIP(),
		Port:       uint16(c.srtp.Port()),
		MasterKey:  []byte(core.RandString(16, 0)),
		MasterSalt: []byte(core.RandString(14, 0)),
		SSRC:       rand.Uint32(),
	}
}

func timekeeper(handler core.HandlerFunc) core.HandlerFunc {
	const sampleRate = 16000
	const sampleSize = 480

	var send time.Duration
	var firstTime time.Time

	return func(packet *rtp.Packet) {
		now := time.Now()

		if send != 0 {
			elapsed := now.Sub(firstTime) * sampleRate / time.Second
			if send+sampleSize > elapsed {
				return // drop overflow frame
			}
		} else {
			firstTime = now
		}

		send += sampleSize

		packet.Timestamp = uint32(send)

		handler(packet)
	}
}
