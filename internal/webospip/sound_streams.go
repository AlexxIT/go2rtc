package webospip

// Per-stream sound activity for the multi-camera PiP grid. The legacy
// single-monitor contract is preserved: a request without src targets the
// configured sound stream. A src request is only accepted for an existing,
// non-technical registry stream, so a client can never make go2rtc pull an
// arbitrary source. Monitors are created lazily, each keeps at most one
// on-demand worker, and the total number of monitored streams is capped.
import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api"
)

const maxSoundStreams = 8

type soundStreams struct {
	mu        sync.Mutex
	threshold float64
	hold      time.Duration
	rtspPort  string
	native    bool
	suffixes  []string
	exists    func(string) bool
	defaultS  string
	byStream  map[string]*SoundMonitor
}

func newSoundStreams(c Config, rtspPort string, exists func(string) bool) *soundStreams {
	return &soundStreams{
		threshold: c.ThresholdDBFS,
		hold:      3 * time.Second,
		rtspPort:  rtspPort,
		native:    c.SoundNative,
		suffixes:  c.TechnicalSuffixes,
		exists:    exists,
		defaultS:  c.SoundStream,
		byStream:  map[string]*SoundMonitor{},
	}
}

// monitor returns the monitor for stream, creating it with its own bounded
// on-demand worker on first use. It returns nil when the cap is reached.
func (m *soundStreams) monitor(stream string) *SoundMonitor {
	m.mu.Lock()
	defer m.mu.Unlock()
	mon := m.byStream[stream]
	if mon != nil {
		return mon
	}
	if len(m.byStream) >= maxSoundStreams {
		return nil
	}
	mon = NewSoundMonitor(m.threshold, m.hold, m.rtspPort)
	demand := newSoundDemand(15*time.Second, func(ctx context.Context) {
		defer mon.reset()
		if m.native {
			mon.RunNativeContext(ctx, stream)
		} else {
			mon.RunContext(ctx, stream)
		}
	})
	mon.onDemand = demand.touch
	m.byStream[stream] = mon
	return mon
}

// Handler serves api/webos-pip/activity with an optional src query parameter.
func (m *soundStreams) Handler(w http.ResponseWriter, r *http.Request) {
	clearPTZHeaders(w)
	if origin := r.Header.Get("Origin"); origin != "" {
		if !allowedWebOSPTZOrigin(origin) {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	stream := m.defaultS
	if src := r.URL.Query().Get("src"); src != "" {
		if !validName(src) || isTechnical(src, m.suffixes) || !m.exists(src) {
			http.Error(w, "unknown stream", http.StatusNotFound)
			return
		}
		stream = src
	}
	mon := m.monitor(stream)
	if mon == nil {
		api.ResponseJSON(w, map[string]string{"state": "unavailable"})
		return
	}
	mon.onDemand()
	api.ResponseJSON(w, map[string]string{"state": mon.state()})
}