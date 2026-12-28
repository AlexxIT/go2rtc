package homekit

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/AlexxIT/go2rtc/pkg/tapo"
	"github.com/pion/opus"
)

type speakerOutput interface {
	WritePCMA([]byte) error
	Close() error
}

// One speaker per accessory, one talker at a time. No network I/O on the
// shared SRTP reader. Never forward audio to a URL supplied by the viewer.
type speaker struct {
	muteIID uint64
	gate    atomic.Uint64 // odd while muted; invalidate queued audio on transitions
	busy    sync.Mutex
	open    func() (speakerOutput, error)
}

func (s *server) enableSpeaker(sources []string) bool {
	if len(sources) == 0 {
		return false
	}
	source, flags, _ := strings.Cut(sources[0], "#")
	if !strings.HasPrefix(source, "tapo://") || flags != "backchannel=1" {
		return false
	}
	s.speaker = &speaker{
		muteIID: camera.AddSpeaker(s.accessory),
		open:    func() (speakerOutput, error) { return tapo.OpenSpeaker(source) },
	}
	return true
}

func (s *speaker) setMuted(muted bool) { setGate(&s.gate, muted) }

func setGate(gate *atomic.Uint64, muted bool) {
	for {
		n := gate.Load()
		if (n&1 != 0) == muted || gate.CompareAndSwap(n, n+1) {
			return
		}
	}
}

type voicePacket struct {
	opus     []byte
	received time.Time
	gate     uint64
	view     uint64
}

type talkSession struct {
	*speaker
	queue  chan voicePacket
	done   chan struct{}
	once   sync.Once
	paused atomic.Uint64
}

func (s *speaker) start() *talkSession {
	t := &talkSession{speaker: s, queue: make(chan voicePacket, 12), done: make(chan struct{})}
	go t.run()
	return t
}

func (t *talkSession) Close() { t.once.Do(func() { close(t.done) }) }

func (t *talkSession) Pause(paused bool) { setGate(&t.paused, paused) }

func (t *talkSession) WriteOpus(data []byte) {
	view := t.paused.Load()
	gate := t.gate.Load()
	if (gate|view)&1 != 0 || len(data) < 2 {
		return
	}
	select {
	case <-t.done:
		return
	default:
	}
	select {
	case t.queue <- voicePacket{opus: append([]byte(nil), data...), received: time.Now(), gate: gate, view: view}:
	default: // drop on overload rather than blocking other cameras
	}
}

func (t *talkSession) valid(pkt voicePacket) bool {
	select {
	case <-t.done:
		return false
	default:
		return t.gate.Load() == pkt.gate && t.paused.Load() == pkt.view && time.Since(pkt.received) < 300*time.Millisecond
	}
}

func (t *talkSession) run() {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	var out speakerOutput
	var last, retry time.Time
	var epoch, view uint64
	var decoder opus.Decoder
	release := func() {
		if out != nil {
			_ = out.Close()
			out = nil
			t.busy.Unlock()
		}
	}
	defer release()
	var samples [960]int16 // max Opus packet duration 120 ms at 8 kHz
	var alaw [960]byte
	for {
		select {
		case <-t.done:
			return
		case <-ticker.C:
			if t.gate.Load() != epoch || t.paused.Load() != view || time.Since(last) > time.Second {
				release()
			}
		case pkt := <-t.queue:
			if !t.valid(pkt) || time.Now().Before(retry) {
				continue
			}
			if epoch != pkt.gate || view != pkt.view || time.Since(last) > time.Second {
				release()
			}
			if out == nil {
				if !t.busy.TryLock() {
					continue
				}
				var err error
				decoder, err = opus.NewDecoderWithOutput(8000, 1)
				if err != nil {
					t.busy.Unlock()
					return
				}
			}
			n, err := decoder.DecodeToInt16(pkt.opus, samples[:])
			if err != nil || n == 0 {
				if out == nil {
					t.busy.Unlock()
				}
				continue
			}
			if out == nil {
				dst, err := t.open()
				if err != nil {
					t.busy.Unlock()
					retry = time.Now().Add(3 * time.Second)
					log.Warn().Msg("[homekit] speaker unavailable")
					continue
				}
				out = dst
				epoch = pkt.gate
				view = pkt.view
			}
			last = time.Now()
			if !t.valid(pkt) {
				continue
			}
			for i, sample := range samples[:n] {
				alaw[i] = pcm.PCMtoPCMA(sample)
			}
			if err = out.WritePCMA(alaw[:n]); err != nil {
				release()
				retry = time.Now().Add(3 * time.Second)
				log.Warn().Msg("[homekit] speaker write failed")
			}
		}
	}
}
