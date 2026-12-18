package homekit

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

// talkIdle ends a talk session when Apple stops sending return audio.
var talkIdle = 1500 * time.Millisecond

// talkRelay publishes Talk audio from Apple Home as an Opus producer on a go2rtc stream,
// so any consumer (for example ffmpeg transcoding for a camera speaker) can read it.
// Optionally it POSTs a URL when talking starts, so another go2rtc can pull the stream.
type talkRelay struct {
	id     string // homekit stream id, for logs
	stream string
	url    string

	mu      sync.Mutex
	prod    *talkProducer
	timer   *time.Timer
	packets int
	started time.Time

	post func(url string) // for tests
}

func newTalkRelay(id, stream, url string) *talkRelay {
	return &talkRelay{id: id, stream: stream, url: url, post: postURL}
}

func (t *talkRelay) write(packet *rtp.Packet) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.prod == nil {
		if !t.start() {
			return
		}
	}
	t.timer.Reset(talkIdle)
	t.packets++
	t.prod.write(packet)
}

// start must be called with t.mu held.
func (t *talkRelay) start() bool {
	stream := streams.Get(t.stream)
	if stream == nil {
		log.Warn().Str("stream", t.id).Msgf("[homekit] talk stream not found: %s", t.stream)
		return false
	}

	t.prod = newTalkProducer()
	t.packets = 0
	t.started = time.Now()
	stream.AddProducer(t.prod)

	prod := t.prod
	t.timer = time.AfterFunc(talkIdle, func() { t.stop(prod, stream) })

	log.Info().Str("stream", t.id).Msgf("[homekit] talk start -> %s", t.stream)

	if t.url != "" {
		go t.post(t.url)
	}
	return true
}

func (t *talkRelay) stop(prod *talkProducer, stream *streams.Stream) {
	t.mu.Lock()
	if t.prod != prod {
		t.mu.Unlock()
		return
	}
	t.prod = nil
	packets, dur := t.packets, time.Since(t.started)
	t.mu.Unlock()

	stream.RemoveProducer(prod)
	_ = prod.Stop()

	log.Info().Str("stream", t.id).Msgf("[homekit] talk end packets=%d duration=%.1fs", packets, dur.Seconds())
}

func postURL(url string) {
	client := http.Client{Timeout: 10 * time.Second}
	res, err := client.Post(url, "", nil)
	if err != nil {
		log.Warn().Err(err).Msg("[homekit] talk url")
		return
	}
	_ = res.Body.Close()
	log.Debug().Msgf("[homekit] talk url status=%d", res.StatusCode)
}

// talkProducer is an external producer with one Opus audio track.
type talkProducer struct {
	core.Connection
	mu       sync.Mutex
	receiver *core.Receiver
	done     chan struct{}
	once     sync.Once
}

func newTalkProducer() *talkProducer {
	return &talkProducer{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "homekit",
			Protocol:   "talk",
			Medias: []*core.Media{
				{
					Kind:      core.KindAudio,
					Direction: core.DirectionRecvonly,
					Codecs: []*core.Codec{
						{Name: core.CodecOpus, ClockRate: 48000, Channels: 2},
					},
				},
			},
		},
		done: make(chan struct{}),
	}
}

func (p *talkProducer) GetTrack(media *core.Media, codec *core.Codec) (*core.Receiver, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.receiver == nil {
		p.receiver = core.NewReceiver(media, codec)
		p.Receivers = append(p.Receivers, p.receiver)
	}
	return p.receiver, nil
}

// write converts Apple's Opus timestamps (requested clock, 16 kHz) to the RFC 7587 48 kHz clock.
func (p *talkProducer) write(packet *rtp.Packet) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.receiver == nil {
		return // nobody is reading yet
	}
	clone := *packet
	clone.Timestamp = packet.Timestamp * 3
	p.receiver.WriteRTP(&clone)
	p.Recv += len(packet.Payload)
}

func (p *talkProducer) Start() error {
	<-p.done
	return nil
}

func (p *talkProducer) Stop() error {
	p.once.Do(func() { close(p.done) })
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.Connection.Stop()
}

// configNumber changes when the accessory's services change, so Apple Home reloads them.
// Speaker only gives "2", as in the first Talk build.
func configNumber(speaker, motion, doorbell bool) string {
	n := 1
	if speaker {
		n += 1
	}
	if motion {
		n += 2
	}
	if doorbell {
		n += 4
	}
	return strconv.Itoa(n)
}
