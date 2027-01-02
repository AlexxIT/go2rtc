package streams

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
)

type state byte

const (
	stateNone state = iota
	stateMedias
	stateTracks
	stateStart
	stateReconnect
	stateExternal
	stateInternal
)

type Producer struct {
	core.Listener

	url      string
	template string

	conn      core.Producer
	receivers []*core.Receiver
	senders   []*core.Receiver

	state      state
	mu         sync.Mutex
	workerID   int
	retryTimer *time.Timer // guarded by mu, canceled when the last consumer leaves

	// infoMu protects url and conn for readers that must not wait for
	// Dial or reconnect. Connection writes also hold mu.
	infoMu sync.Mutex
}

const SourceTemplate = "{input}"

var errReconnecting = errors.New("producer reconnecting")

func (p *Producer) started() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state == stateStart
}

func NewProducer(source string) *Producer {
	if strings.Contains(source, SourceTemplate) {
		return &Producer{template: source}
	}

	return &Producer{url: source}
}

func (p *Producer) source() string {
	p.infoMu.Lock()
	defer p.infoMu.Unlock()
	return p.url
}

func (p *Producer) connection() core.Producer {
	p.infoMu.Lock()
	defer p.infoMu.Unlock()
	return p.conn
}

func (p *Producer) internalConnection() core.Producer {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == stateInternal {
		return p.conn
	}
	return nil
}

// setConnection is called with p.mu held.
func (p *Producer) setConnection(conn core.Producer) {
	p.infoMu.Lock()
	p.conn = conn
	p.infoMu.Unlock()
}

func (p *Producer) SetSource(s string) {
	p.infoMu.Lock()
	defer p.infoMu.Unlock()
	if p.template == "" {
		p.url = s
	} else {
		p.url = strings.Replace(p.template, SourceTemplate, s, 1)
	}
}

func (p *Producer) Dial() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	// Let new consumers try other producers instead of waiting for reconnect.
	if p.state == stateReconnect {
		return errReconnecting
	}

	if p.state == stateNone {
		conn, err := GetProducer(p.source())
		if err != nil {
			return err
		}

		p.setConnection(conn)
		p.state = stateMedias
	}

	return nil
}

func (p *Producer) GetMedias() []*core.Media {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.conn == nil || p.state == stateReconnect {
		return nil
	}

	return p.conn.GetMedias()
}

func (p *Producer) GetTrack(media *core.Media, codec *core.Codec) (*core.Receiver, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.state == stateReconnect {
		return nil, errReconnecting
	}

	if p.state == stateNone {
		return nil, errors.New("get track from none state")
	}

	for _, track := range p.receivers {
		if track.Codec == codec {
			return track, nil
		}
	}

	track, err := p.conn.GetTrack(media, codec)
	if err != nil {
		return nil, err
	}

	p.receivers = append(p.receivers, track)

	if p.state == stateMedias {
		p.state = stateTracks
	}

	return track, nil
}

func (p *Producer) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.state == stateReconnect {
		return errReconnecting
	}

	if p.state == stateNone {
		return errors.New("add track from none state")
	}

	if err := p.conn.(core.Consumer).AddTrack(media, codec, track); err != nil {
		return err
	}

	p.senders = append(p.senders, track)

	if p.state == stateMedias {
		p.state = stateTracks
	}

	return nil
}

func (p *Producer) MarshalJSON() ([]byte, error) {
	p.infoMu.Lock()
	conn, source := p.conn, p.url
	p.infoMu.Unlock()

	// Do not hold the producer lock while calling another marshaler.
	if conn != nil {
		b, err := json.Marshal(conn)
		if err != nil || b[0] != '{' || bytes.Contains(b, []byte(`"url":`)) {
			return b, err
		}

		// go2rtc-client 0.4.0, used by Home Assistant, requires a "url" field
		// for every producer in the /api/streams response. A missing field
		// causes deserialization of the entire streams list to fail, preventing
		// Home Assistant from opening even unrelated camera streams.
		// https://github.com/home-assistant-libs/python-go2rtc-client/blob/0.4.0/go2rtc_client/models.py
		b = b[:len(b)-1]
		if len(b) > 1 {
			b = append(b, ',')
		}
		u, _ := json.Marshal(source)
		b = append(b, `"url":`...)
		b = append(b, u...)
		return append(b, '}'), nil
	}
	info := map[string]string{"url": source}
	return json.Marshal(info)
}

// internals

func (p *Producer) start() {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.state != stateTracks {
		return
	}

	log.Debug().Msgf("[streams] start producer url=%s", p.source())

	p.state = stateStart
	p.workerID++

	go p.worker(p.conn, p.workerID, 0)
}

// A successful dial is not proof of a healthy stream. Preserve the
// retry budget when Start terminates quickly (including a clean EOF).
// A stable session may recover immediately on its next interruption.
const reconnectStableSession = time.Second

func (p *Producer) worker(conn core.Producer, workerID, retry int) {
	// TODO: fix reconnect logic https://github.com/AlexxIT/go2rtc/pull/2728
	started := time.Now()
	err := conn.Start()

	p.mu.Lock()
	if p.workerID != workerID || p.state != stateStart {
		p.mu.Unlock()
		return
	}

	if err != nil {
		log.Warn().Err(err).Str("url", p.source()).Caller().Send()
	}

	// A session that terminated almost immediately has not proven stable:
	// schedule the bounded retry now instead of a busy immediate loop (S2.3).
	// A previously running producer reconnects immediately.
	if time.Since(started) < reconnectStableSession {
		p.state = stateReconnect
		p.scheduleReconnectLocked(workerID, retry)
		p.mu.Unlock()
		return
	}

	p.mu.Unlock()
	p.reconnect(workerID, retry)
}



// reconnectDelay bounds retry backoff: 1s (<5), 5s (<10), 10s (<20), 1m after.
func reconnectDelay(retry int) time.Duration {
	switch {
	case retry < 5:
		return time.Second
	case retry < 10:
		return 5 * time.Second
	case retry < 20:
		return 10 * time.Second
	default:
		return time.Minute
	}
}

// scheduleReconnectLocked arms the bounded retry timer. Caller holds p.mu.
func (p *Producer) scheduleReconnectLocked(workerID, retry int) {
	next := retry
	if next < 20 {
		next++
	}
	p.retryTimer = time.AfterFunc(reconnectDelay(retry), func() {
		p.reconnect(workerID, next)
	})
}

// stop cancels any pending reconnect and releases the connection.
// Mirrors the legacy PiP-fork Producer.stop contract used by tests.
func (p *Producer) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()

	switch p.state {
	case stateExternal, stateNone:
		return
	}

	if p.retryTimer != nil {
		p.retryTimer.Stop()
		p.retryTimer = nil
	}
	log.Debug().Msgf("[streams] stop producer url=%s", p.source())

	if p.conn != nil {
		_ = p.conn.Stop()
		p.setConnection(nil)
	}

	p.state = stateNone
	p.receivers = nil
	p.senders = nil
}

func (p *Producer) reconnect(workerID, retry int) {
	p.mu.Lock()

	source := p.source()
	if p.workerID != workerID || (p.state != stateStart && p.state != stateReconnect) {
		p.mu.Unlock()
		log.Trace().Msgf("[streams] stop reconnect url=%s", source)
		return
	}

	// Only the current worker may clear its pending timer.
	p.retryTimer = nil

	// Keep the old tracks, but allow negotiation and cleanup to proceed
	// while opening the replacement (which may itself consume this stream).
	p.state = stateReconnect
	p.mu.Unlock()

	log.Debug().Msgf("[streams] retry=%d to url=%s", retry, source)
	conn, err := GetProducer(source)

	// The last consumer may have left while the producer lock was released.
	p.mu.Lock()
	if p.workerID != workerID || (p.state != stateStart && p.state != stateReconnect) {
		p.mu.Unlock()
		if conn != nil {
			_ = conn.Stop()
		}
		return
	}
	defer p.mu.Unlock()

	if err != nil {
		log.Debug().Msgf("[streams] producer=%s", err)

		p.scheduleReconnectLocked(workerID, retry)
		return
	}

	// Do not restore backchannel tracks from disconnected consumers.
	// Otherwise a reconnect may reserve the camera speaker again.
	p.pruneSenders()

	for _, media := range conn.GetMedias() {
		switch media.Direction {
		case core.DirectionRecvonly:
			for i, receiver := range p.receivers {
				codec := media.MatchCodec(receiver.Codec)
				if codec == nil {
					continue
				}

				track, err := conn.GetTrack(media, codec)
				if err != nil {
					continue
				}

				receiver.Replace(track)
				p.receivers[i] = track
				break
			}

		case core.DirectionSendonly:
			for _, sender := range p.senders {
				// The saved receiver still describes the input format. Select
				// an output codec again using the new connection's media.
				codec := transcode.MatchCodec(media, sender.Codec)
				if codec == nil {
					continue
				}

				_ = conn.(core.Consumer).AddTrack(media, codec, sender)
			}
		}
	}

	// stop previous connection after moving tracks (fix ghost exec/ffmpeg)
	if p.conn != nil {
		_ = p.conn.Stop()
	}

	// Publish the replacement only after restoring the old tracks.
	p.setConnection(conn)
	p.state = stateStart

	go p.worker(conn, workerID, retry)
}

// pruneSenders forgets backchannel tracks that no longer have downstream senders.
// The producer may outlive the consumer, for example during continuous recording.
// Caller holds p.mu.
func (p *Producer) pruneSenders() {
	p.senders = slices.DeleteFunc(p.senders, func(track *core.Receiver) bool {
		return len(track.Senders()) == 0
	})
}

// stopUnused checks and stops the producer under the same lock as reconnect,
// which can replace receivers and restore backchannel tracks.
func (p *Producer) stopUnused() {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.stopUnusedLocked()
}

// Caller holds p.mu.
func (p *Producer) stopUnusedLocked() {
	// Clean up disconnected microphones even if the stream still has viewers.
	p.pruneSenders()

	// TODO: Replace this workaround with proper track lifecycle management.
	// Currently used to release unused RTSP backchannel sessions.
	if conn, ok := p.conn.(interface{ StopUnusedTracks() }); ok {
		conn.StopUnusedTracks()
	}

	// An active backchannel alone is enough to keep the producer running.
	if len(p.senders) > 0 {
		return
	}

	for _, track := range p.receivers {
		if len(track.Senders()) > 0 {
			return
		}
	}

	switch p.state {
	case stateExternal:
		log.Trace().Msgf("[streams] skip stop external producer")
		return
	case stateNone:
		log.Trace().Msgf("[streams] skip stop none producer")
		return
	case stateStart, stateReconnect:
		// Invalidate both the running worker and any pending reconnect.
		p.workerID++
	}

	log.Debug().Msgf("[streams] stop producer url=%s", p.source())

	if p.conn != nil {
		_ = p.conn.Stop()
		p.setConnection(nil)
	}

	p.state = stateNone
	p.receivers = nil
	p.senders = nil
}
