package streams

import (
	"errors"
	"maps"
	"net/url"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/rs/zerolog"
)

func Init() {
	var cfg struct {
		Streams map[string]any    `yaml:"streams"`
		Publish map[string]any    `yaml:"publish"`
		Preload map[string]string `yaml:"preload"`
	}

	app.LoadConfig(&cfg)

	log = app.GetLogger("streams")

	for name, item := range cfg.Streams {
		streams[name] = NewStream(item)
	}

	api.HandleFunc("api/streams", apiStreams)
	api.HandleFunc("api/streams.dot", apiStreamsDOT)
	api.HandleFunc("api/preload", apiPreload)
	api.HandleFunc("api/schemes", apiSchemes)

	if cfg.Publish == nil && cfg.Preload == nil {
		return
	}

	time.AfterFunc(time.Second, func() {
		// range for nil map is OK
		for name, dst := range cfg.Publish {
			if stream := Get(name); stream != nil {
				Publish(stream, dst)
			}
		}
		for name, rawQuery := range cfg.Preload {
			if err := AddPreload(name, rawQuery); err != nil {
				log.Error().Err(err).Caller().Send()
			}
		}
	})
}

func New(name string, sources ...string) (*Stream, error) {
	for _, source := range sources {
		if !HasProducer(source) {
			return nil, errors.New("streams: source not supported")
		}

		if err := Validate(source); err != nil {
			return nil, err
		}
	}

	stream := NewStream(sources)

	streamsMu.Lock()
	replaceLocked(name, stream)
	streamsMu.Unlock()

	return stream, nil
}

func Patch(name string, source string) (*Stream, error) {
	stream, update, err := patchStream(name, source)
	if update {
		// Do not hold streamsMu while acquiring stream or producer locks.
		stream.SetSource(source)
	}
	return stream, err
}

// patchStream resolves aliases or creates a stream under the registry lock.
// update is true when the source of an existing stream needs to change.
func patchStream(name, source string) (*Stream, bool, error) {
	streamsMu.Lock()
	defer streamsMu.Unlock()

	// check if source links to some stream name from go2rtc
	if u, err := url.Parse(source); err == nil && u.Scheme == "rtsp" && len(u.Path) > 1 {
		rtspName := u.Path[1:]
		if stream, ok := streams[rtspName]; ok {
			if streams[name] != stream {
				// link (alias) streams[name] to streams[rtspName]
				replaceLocked(name, stream)
			}
			return stream, false, nil
		}
	}

	if stream, ok := streams[source]; ok {
		if name != source {
			// link (alias) streams[name] to streams[source]
			replaceLocked(name, stream)
		}
		return stream, false, nil
	}

	// check if src has supported scheme
	if !HasProducer(source) {
		return nil, false, errors.New("streams: source not supported")
	}

	if err := Validate(source); err != nil {
		return nil, false, err
	}

	// check an existing stream with this name
	if stream, ok := streams[name]; ok {
		return stream, true, nil
	}

	// create new stream with this name
	stream := NewStream(source)
	streams[name] = stream
	return stream, false, nil
}

func GetOrPatch(query url.Values) (*Stream, error) {
	// check if src param exists
	source := query.Get("src")
	if source == "" {
		return nil, errors.New("streams: source empty")
	}

	// check if src is stream name
	if stream := Get(source); stream != nil {
		return stream, nil
	}

	// check if name param provided
	if name := query.Get("name"); name != "" {
		return Patch(name, source)
	}

	// return new stream with src as name
	return Patch(source, source)
}

var log zerolog.Logger

// streams map

var streams = map[string]*Stream{}
var streamsMu sync.Mutex

// snapshot copies the registry so callers can inspect streams without holding streamsMu.
func snapshot() map[string]*Stream {
	streamsMu.Lock()
	defer streamsMu.Unlock()
	return maps.Clone(streams)
}

func Get(name string) *Stream {
	streamsMu.Lock()
	defer streamsMu.Unlock()
	return streams[name]
}

func Delete(name string) {
	streamsMu.Lock()
	defer streamsMu.Unlock()
	replaceLocked(name, nil)
}

// replaceLocked puts stream under name, or removes the name when stream is
// nil. A stream that has no name left stops lingering. Caller holds streamsMu.
func replaceLocked(name string, stream *Stream) {
	old := streams[name]

	if stream != nil {
		streams[name] = stream
	} else {
		delete(streams, name)
	}

	if old == nil || old == stream {
		return
	}
	for _, s := range streams {
		if s == old {
			return // an alias
		}
	}
	// A producer lock can be held for as long as a dial.
	go old.retire()
}

func GetAllNames() []string {
	streamsMu.Lock()
	names := make([]string, 0, len(streams))
	for name := range streams {
		names = append(names, name)
	}
	streamsMu.Unlock()
	return names
}

func GetAllSources() map[string][]string {
	all := snapshot()
	sources := make(map[string][]string, len(all))
	for name, stream := range all {
		sources[name] = stream.Sources()
	}
	return sources
}
